package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
)

const maxDeepSeekToolNameLen = 128

// ToolNameMap provides deterministic, collision-free bidirectional mapping between
// Gemini/MCP tool names (which may contain '.', ':', or >128 chars) and DeepSeek
// wire names matching ^[a-zA-Z0-9_-]{1,128}$.
type ToolNameMap struct {
	mu      sync.RWMutex
	forward map[string]string
	reverse map[string]string
	used    map[string]struct{}
}

// NewToolNameMap constructs a deterministic bidirectional mapping for all supplied names.
func NewToolNameMap(names []string) *ToolNameMap {
	m := &ToolNameMap{
		forward: make(map[string]string, len(names)),
		reverse: make(map[string]string, len(names)),
		used:    make(map[string]struct{}, len(names)),
	}
	for _, name := range names {
		if name != "" {
			m.addLocked(name)
		}
	}
	return m
}

// Forward returns the DeepSeek-safe wire name for orig, registering a deterministic mapping if unseen.
func (m *ToolNameMap) Forward(orig string) string {
	if m == nil || orig == "" {
		return orig
	}
	m.mu.RLock()
	if wire, ok := m.forward[orig]; ok {
		m.mu.RUnlock()
		return wire
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addLocked(orig)
}

// Reverse maps a DeepSeek wire tool name back to the original Gemini tool name.
func (m *ToolNameMap) Reverse(wire string) string {
	if m == nil || wire == "" {
		return wire
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if orig, ok := m.reverse[wire]; ok {
		return orig
	}
	return wire
}

func (m *ToolNameMap) addLocked(orig string) string {
	if wire, ok := m.forward[orig]; ok {
		return wire
	}

	if isValidDeepSeekToolName(orig) {
		if _, taken := m.used[orig]; !taken {
			m.forward[orig] = orig
			m.reverse[orig] = orig
			m.used[orig] = struct{}{}
			return orig
		}
	}

	prefix := sanitizeToolPrefix(orig)
	sum := sha256.Sum256([]byte(orig))
	h8 := hex.EncodeToString(sum[:])[:8]

	candidate := boundedToolAlias(prefix, h8, "")
	for counter := 1; ; counter++ {
		if _, taken := m.used[candidate]; !taken {
			break
		}
		candidate = boundedToolAlias(prefix, h8, fmt.Sprintf("_%d", counter))
	}

	m.forward[orig] = candidate
	m.reverse[candidate] = orig
	m.used[candidate] = struct{}{}
	return candidate
}

func boundedToolAlias(prefix, h8, extra string) string {
	suffix := "_" + h8 + extra
	maxPrefix := maxDeepSeekToolNameLen - len(suffix)
	if maxPrefix < 1 {
		trimmed := strings.TrimPrefix(suffix, "_")
		if len(trimmed) > maxDeepSeekToolNameLen {
			return trimmed[:maxDeepSeekToolNameLen]
		}
		return trimmed
	}
	if len(prefix) > maxPrefix {
		prefix = prefix[:maxPrefix]
	}
	if prefix == "" {
		prefix = "t"
	}
	return prefix + suffix
}

func sanitizeToolPrefix(orig string) string {
	var b strings.Builder
	b.Grow(len(orig))
	for i := 0; i < len(orig); i++ {
		if isToolNameByte(orig[i]) {
			b.WriteByte(orig[i])
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "tool"
	}
	return out
}

func isValidDeepSeekToolName(name string) bool {
	if len(name) == 0 || len(name) > maxDeepSeekToolNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isToolNameByte(name[i]) {
			return false
		}
	}
	return true
}

func isToolNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' ||
		b == '-'
}
