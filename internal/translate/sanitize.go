package translate

import (
	"fmt"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
)

// SanitizeMessages enforces DeepSeek tool-call/result pairing invariants after
// conversation compaction or mixed-role history normalization, preserving
// multimodal role:"tool" content arrays and assistant ReasoningContent.
func SanitizeMessages(msgs []deepseek.ChatMessage) []deepseek.ChatMessage {
	if len(msgs) == 0 {
		return nil
	}

	out := make([]deepseek.ChatMessage, 0, len(msgs))
	for i := 0; i < len(msgs); {
		m := msgs[i]
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			callByID := make(map[string]deepseek.ToolCall, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					callByID[tc.ID] = tc
				}
			}

			var toolReplies []deepseek.ChatMessage
			var deferredSystems []deepseek.ChatMessage
			j := i + 1
			for j < len(msgs) && (msgs[j].Role == "tool" || msgs[j].Role == "system") {
				if msgs[j].Role == "system" {
					deferredSystems = append(deferredSystems, msgs[j])
				} else {
					toolReplies = append(toolReplies, msgs[j])
				}
				j++
			}

			matched := make(map[string]bool, len(callByID))
			var validTools []deepseek.ChatMessage
			var orphanUsers []deepseek.ChatMessage
			for _, tm := range toolReplies {
				if _, exists := callByID[tm.ToolCallID]; exists && !matched[tm.ToolCallID] {
					matched[tm.ToolCallID] = true
					validTools = append(validTools, tm)
				} else {
					orphanUsers = append(orphanUsers, convertToolToUser(tm))
				}
			}

			keptCalls := make([]deepseek.ToolCall, 0, len(m.ToolCalls))
			var lostCallNotes []string
			for _, tc := range m.ToolCalls {
				if tc.ID != "" && matched[tc.ID] {
					keptCalls = append(keptCalls, tc)
				} else {
					lostCallNotes = append(lostCallNotes, fmt.Sprintf("[Earlier tool call %s(%s)]", tc.Function.Name, tc.Function.Arguments))
				}
			}
			if len(keptCalls) == 0 {
				m.ToolCalls = nil
			} else {
				m.ToolCalls = keptCalls
			}
			if len(lostCallNotes) > 0 {
				m.Content = appendTextToMessageContent(m.Content, strings.Join(lostCallNotes, "\n"))
			}

			out = append(out, m)
			out = append(out, validTools...)
			out = append(out, orphanUsers...)
			out = append(out, deferredSystems...)
			i = j
			continue
		}

		if m.Role == "tool" {
			out = append(out, convertToolToUser(m))
			i++
			continue
		}

		out = append(out, m)
		i++
	}
	return out
}

func convertToolToUser(m deepseek.ChatMessage) deepseek.ChatMessage {
	const prefix = "[Earlier tool result]"
	var content any
	switch c := m.Content.(type) {
	case string:
		if strings.TrimSpace(c) == "" {
			content = prefix
		} else {
			content = prefix + "\n" + c
		}
	case []deepseek.ContentPart:
		if len(c) > 0 && c[0].Type == "text" {
			parts := make([]deepseek.ContentPart, len(c))
			copy(parts, c)
			if strings.TrimSpace(c[0].Text) == "" {
				parts[0].Text = prefix
			} else {
				parts[0].Text = prefix + "\n" + c[0].Text
			}
			content = parts
		} else {
			parts := make([]deepseek.ContentPart, 0, len(c)+1)
			parts = append(parts, deepseek.ContentPart{Type: "text", Text: prefix})
			parts = append(parts, c...)
			content = parts
		}
	default:
		content = prefix
	}
	return deepseek.ChatMessage{
		Role:    "user",
		Content: content,
	}
}

func appendTextToMessageContent(content any, note string) any {
	if note == "" {
		return content
	}
	switch c := content.(type) {
	case nil:
		return note
	case string:
		if c == "" {
			return note
		}
		return c + "\n" + note
	case []deepseek.ContentPart:
		out := make([]deepseek.ContentPart, len(c)+1)
		copy(out, c)
		out[len(c)] = deepseek.ContentPart{Type: "text", Text: note}
		return out
	default:
		return note
	}
}
