package translate

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/gemini"
)

var int64SchemaKeywords = map[string]struct{}{
	"minItems":      {},
	"maxItems":      {},
	"minLength":     {},
	"maxLength":     {},
	"minProperties": {},
	"maxProperties": {},
}

// NormalizeToolSchema produces a DeepSeek-compatible JSON Schema from a Gemini
// FunctionDeclaration, preferring ParametersJsonSchema when non-empty.
func NormalizeToolSchema(decl gemini.FunctionDeclaration) map[string]any {
	raw := decl.ParametersJsonSchema
	if len(raw) == 0 {
		raw = decl.Parameters
	}
	if len(raw) == 0 {
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}
	}
	norm := normalizeSchemaMap(raw)
	if _, ok := norm["type"]; !ok {
		norm["type"] = "object"
	}
	if norm["type"] == "object" {
		if props, ok := norm["properties"].(map[string]any); !ok || props == nil {
			norm["properties"] = map[string]any{}
		}
	}
	return norm
}

// CompactSchemaInstruction renders a normalized JSON Schema into a concise system
// instruction for DeepSeek's json_object output mode.
func CompactSchemaInstruction(schema map[string]any) string {
	if len(schema) == 0 {
		return ""
	}
	norm := normalizeSchemaMap(schema)
	b, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	return "Respond with valid JSON matching this JSON Schema (do not wrap in markdown code fences):\n" + string(b)
}

func normalizeSchemaMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		if k == "$schema" {
			continue
		}
		if k == "type" {
			if s, ok := v.(string); ok {
				lower := strings.ToLower(strings.TrimSpace(s))
				if lower != "" && lower != "type_unspecified" {
					dst[k] = lower
				}
				continue
			}
		}
		if _, isInt64Key := int64SchemaKeywords[k]; isInt64Key {
			if n, ok := parseInt64Value(v); ok {
				dst[k] = n
				continue
			}
		}
		dst[k] = normalizeSchemaValue(k, v)
	}
	if dst["type"] == "object" {
		if props, ok := dst["properties"].(map[string]any); !ok || props == nil {
			dst["properties"] = map[string]any{}
		}
	}
	return dst
}

func normalizeSchemaValue(key string, val any) any {
	switch typed := val.(type) {
	case map[string]any:
		if key == "properties" || key == "$defs" || key == "$def" || key == "definitions" {
			out := make(map[string]any, len(typed))
			for pk, pv := range typed {
				if sub, ok := pv.(map[string]any); ok {
					out[pk] = normalizeSchemaMap(sub)
				} else {
					out[pk] = normalizeSchemaValue(pk, pv)
				}
			}
			return out
		}
		return normalizeSchemaMap(typed)
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, normalizeSchemaMap(item))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if sub, ok := item.(map[string]any); ok {
				out = append(out, normalizeSchemaMap(sub))
			} else {
				out = append(out, normalizeSchemaValue("", item))
			}
		}
		return out
	case []string:
		out := make([]string, len(typed))
		copy(out, typed)
		return out
	default:
		return val
	}
}

func parseInt64Value(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		if float64(int64(x)) == x {
			return int64(x), true
		}
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}
