package replay

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

const (
	DefaultMaxEntries       = 4096
	DefaultMaxBytes   int64 = 32 << 20
	DefaultTTL              = 24 * time.Hour
)

// ToolCallRef identifies one model tool call for replay-cache storage and lookup.
type ToolCallRef struct {
	ID                string
	Name              string
	CanonicalArgsJSON string
}

type cacheEntry struct {
	key       string
	reasoning string
	size      int64
	expiresAt time.Time
}

// Cache is a bounded in-memory LRU+TTL store mapping turn fingerprints back to DeepSeek reasoning_content.
type Cache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time
	list       *list.List
	items      map[string]*list.Element
	totalBytes int64
}

// NewCache creates a thread-safe replay cache using defaults for any non-positive limit.
func NewCache(maxEntries int, maxBytes int64, ttl time.Duration) *Cache {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Cache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        time.Now,
		list:       list.New(),
		items:      make(map[string]*list.Element),
	}
}

// Set inserts or updates a cached reasoning_content entry unless key, reasoning, or size constraints reject it.
func (c *Cache) Set(key, reasoning string) {
	if key == "" || reasoning == "" {
		return
	}
	entrySize := int64(len(key) + len(reasoning))
	if entrySize > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	exp := now.Add(c.ttl)

	if el, ok := c.items[key]; ok {
		ent := el.Value.(*cacheEntry)
		c.totalBytes -= ent.size
		ent.reasoning = reasoning
		ent.size = entrySize
		ent.expiresAt = exp
		c.totalBytes += entrySize
		c.list.MoveToFront(el)
	} else {
		ent := &cacheEntry{
			key:       key,
			reasoning: reasoning,
			size:      entrySize,
			expiresAt: exp,
		}
		el := c.list.PushFront(ent)
		c.items[key] = el
		c.totalBytes += entrySize
	}

	c.evictLocked(now)
}

// Get returns a non-expired reasoning_content entry and promotes it to the MRU position.
func (c *Cache) Get(key string) (string, bool) {
	if key == "" {
		return "", false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[key]
	if !ok {
		return "", false
	}
	ent := el.Value.(*cacheEntry)
	if !c.now().Before(ent.expiresAt) {
		c.removeElementLocked(el)
		return "", false
	}
	c.list.MoveToFront(el)
	return ent.reasoning, true
}

// StoreTurn caches reasoning under tool-call IDs, function+args hashes, and non-empty text hashes.
func (c *Cache) StoreTurn(sessionID string, toolCalls []ToolCallRef, visibleText, reasoning string) {
	if reasoning == "" {
		return
	}
	for _, tc := range toolCalls {
		if tc.ID != "" {
			c.Set(KeyToolCallID(tc.ID), reasoning)
		}
		if tc.Name != "" {
			c.Set(KeyFuncArgs(tc.Name, tc.CanonicalArgsJSON), reasoning)
		}
	}
	if visibleText != "" {
		if sessionID != "" {
			c.Set(KeySessionText(sessionID, visibleText), reasoning)
		}
		c.Set(KeyText(visibleText), reasoning)
	}
}

// LookupTurn queries cached reasoning in priority order: tcid -> func+args -> session+text -> text.
func (c *Cache) LookupTurn(sessionID string, toolCalls []ToolCallRef, visibleText string) (string, bool) {
	for _, tc := range toolCalls {
		if tc.ID != "" {
			if r, ok := c.Get(KeyToolCallID(tc.ID)); ok {
				return r, true
			}
		}
	}
	for _, tc := range toolCalls {
		if tc.Name != "" {
			if r, ok := c.Get(KeyFuncArgs(tc.Name, tc.CanonicalArgsJSON)); ok {
				return r, true
			}
		}
	}
	if visibleText != "" {
		if sessionID != "" {
			if r, ok := c.Get(KeySessionText(sessionID, visibleText)); ok {
				return r, true
			}
		}
		if r, ok := c.Get(KeyText(visibleText)); ok {
			return r, true
		}
	}
	return "", false
}

// KeyToolCallID returns the cache key for an upstream tool_call ID.
func KeyToolCallID(id string) string {
	return "rc:tcid:" + id
}

// KeyFuncArgs returns the cache key for a function name and canonical JSON argument payload.
func KeyFuncArgs(name, canonicalArgsJSON string) string {
	return "rc:fc:" + sha256Hex(name+"\x00"+canonicalArgsJSON)
}

// KeySessionText returns the cache key scoped to a session ID and non-empty assistant text.
func KeySessionText(sessionID, visibleText string) string {
	return "rc:sess:" + sha256Hex(sessionID+"\x00"+visibleText)
}

// KeyText returns the fallback cache key for non-empty assistant text.
func KeyText(visibleText string) string {
	return "rc:text:" + sha256Hex(visibleText)
}

// CanonicalJSON deterministically serializes v (normalizing nil or "null" maps to "{}").
func CanonicalJSON(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	if string(b) == "null" {
		return "{}"
	}
	return string(b)
}

func (c *Cache) evictLocked(now time.Time) {
	for c.list.Len() > 0 {
		back := c.list.Back()
		ent := back.Value.(*cacheEntry)
		if !now.Before(ent.expiresAt) || c.list.Len() > c.maxEntries || c.totalBytes > c.maxBytes {
			c.removeElementLocked(back)
			continue
		}
		break
	}
}

func (c *Cache) removeElementLocked(el *list.Element) {
	ent := el.Value.(*cacheEntry)
	c.list.Remove(el)
	delete(c.items, ent.key)
	c.totalBytes -= ent.size
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
