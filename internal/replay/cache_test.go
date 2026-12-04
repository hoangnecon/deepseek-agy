package replay

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCacheStoreAndLookupPrecedenceToolAndNonToolTurns(t *testing.T) {
	c := NewCache(0, 0, 0)
	if c.maxEntries != DefaultMaxEntries || c.maxBytes != DefaultMaxBytes || c.ttl != DefaultTTL {
		t.Fatalf("unexpected defaults: entries=%d bytes=%d ttl=%v", c.maxEntries, c.maxBytes, c.ttl)
	}

	calls := []ToolCallRef{
		{ID: "call_1", Name: "mcp.fs:read", CanonicalArgsJSON: CanonicalJSON(map[string]any{"b": 2, "a": 1})},
	}
	if calls[0].CanonicalArgsJSON != `{"a":1,"b":2}` {
		t.Fatalf("CanonicalJSON did not sort map keys: %s", calls[0].CanonicalArgsJSON)
	}

	c.StoreTurn("sess-1", calls, "checking file", "thought-from-turn")

	// 1) Tier: tool_call_id match beats even different visible text / args.
	if got, ok := c.LookupTurn("other-sess", []ToolCallRef{{ID: "call_1", Name: "other", CanonicalArgsJSON: "{}"}}, "other text"); !ok || got != "thought-from-turn" {
		t.Fatalf("expected tcid lookup hit, got (%q, %v)", got, ok)
	}

	// 2) Tier: missing tcid falls back to func+canonicalArgs hash.
	if got, ok := c.LookupTurn("", []ToolCallRef{{ID: "", Name: "mcp.fs:read", CanonicalArgsJSON: `{"a":1,"b":2}`}}, ""); !ok || got != "thought-from-turn" {
		t.Fatalf("expected fc lookup hit, got (%q, %v)", got, ok)
	}

	// 3) Non-tool turn: session+text beats bare text fallback across sessions.
	c.StoreTurn("sess-A", nil, "shared answer", "reasoning-A")
	c.StoreTurn("sess-B", nil, "shared answer", "reasoning-B")
	if got, ok := c.LookupTurn("sess-A", nil, "shared answer"); !ok || got != "reasoning-A" {
		t.Fatalf("expected session A reasoning, got (%q, %v)", got, ok)
	}
	if got, ok := c.LookupTurn("sess-B", nil, "shared answer"); !ok || got != "reasoning-B" {
		t.Fatalf("expected session B reasoning, got (%q, %v)", got, ok)
	}
	// 4) Unrecognized session still falls back to bare text key.
	if got, ok := c.LookupTurn("", nil, "shared answer"); !ok || got == "" {
		t.Fatalf("expected bare text fallback hit, got (%q, %v)", got, ok)
	}
}

func TestCacheSkipsTextKeysWhenVisibleTextEmpty(t *testing.T) {
	c := NewCache(64, 1<<20, time.Hour)

	c.StoreTurn("sess-shared", []ToolCallRef{{ID: "call_A", Name: "read", CanonicalArgsJSON: `{"p":"1"}`}}, "", "reasoning-A")
	c.StoreTurn("sess-shared", []ToolCallRef{{ID: "call_B", Name: "write", CanonicalArgsJSON: `{"p":"2"}`}}, "", "reasoning-B")

	// Empty visibleText with an unseen tool call must NEVER cross-hit sha256("") from earlier turns.
	if got, ok := c.LookupTurn("sess-shared", []ToolCallRef{{ID: "call_unseen", Name: "edit", CanonicalArgsJSON: `{"p":"3"}`}}, ""); ok {
		t.Fatalf("expected cache miss for unseen tool call with empty visibleText, got %q", got)
	}
	if _, ok := c.Get(KeySessionText("sess-shared", "")); ok {
		t.Fatal("KeySessionText with empty visibleText should not have been stored")
	}
	if _, ok := c.Get(KeyText("")); ok {
		t.Fatal("KeyText with empty visibleText should not have been stored")
	}
}

func TestCacheEvictsByEntriesBytesAndTTLExpiry(t *testing.T) {
	now := time.Unix(1700000000, 0)
	c := NewCache(2, 1024, 10*time.Minute)
	c.now = func() time.Time { return now }

	c.Set("k1", "v1")
	c.Set("k2", "v2")
	// Touch k1 so k2 becomes least-recently-used.
	if got, ok := c.Get("k1"); !ok || got != "v1" {
		t.Fatalf("Get(k1) = (%q, %v)", got, ok)
	}
	c.Set("k3", "v3")
	if _, ok := c.Get("k2"); ok {
		t.Fatal("expected k2 to be LRU-evicted when maxEntries=2")
	}
	if got, ok := c.Get("k1"); !ok || got != "v1" {
		t.Fatalf("expected k1 retained after LRU touch, got (%q, %v)", got, ok)
	}

	// Byte-cap eviction: maxBytes=20 forces eviction when second ~14B entry arrives.
	cb := NewCache(100, 20, time.Hour)
	cb.now = func() time.Time { return now }
	cb.Set("a1", "1234567890") // 12 bytes
	cb.Set("a2", "abcdefghij") // 12 bytes -> evicts a1 so total <= 20
	if _, ok := cb.Get("a1"); ok {
		t.Fatal("expected a1 evicted due to maxBytes=20")
	}
	if got, ok := cb.Get("a2"); !ok || got != "abcdefghij" {
		t.Fatalf("expected a2 retained, got (%q, %v)", got, ok)
	}

	// TTL expiry via injected clock.
	now = now.Add(11 * time.Minute)
	if _, ok := c.Get("k1"); ok {
		t.Fatal("expected k1 to expire after 11m when TTL is 10m")
	}
	if _, ok := c.Get("k3"); ok {
		t.Fatal("expected k3 to expire after 11m when TTL is 10m")
	}
}

func TestCacheConcurrentAccessRace(t *testing.T) {
	c := NewCache(256, 1<<20, time.Hour)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				tc := []ToolCallRef{{
					ID:                fmt.Sprintf("call_%d_%d", id, i),
					Name:              "read_file",
					CanonicalArgsJSON: CanonicalJSON(map[string]any{"i": i}),
				}}
				c.StoreTurn("sess", tc, fmt.Sprintf("text-%d", i), fmt.Sprintf("reason-%d-%d", id, i))
				_, _ = c.LookupTurn("sess", tc, fmt.Sprintf("text-%d", i))
			}
		}(g)
	}
	wg.Wait()
}
