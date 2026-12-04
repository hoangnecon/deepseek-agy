package gemini

import (
	"net/http"
	"net/url"
	"strings"
)

type Action string

const (
	ActionListModels            Action = "listModels"
	ActionGetModel              Action = "getModel"
	ActionGenerateContent       Action = "generateContent"
	ActionStreamGenerateContent Action = "streamGenerateContent"
	ActionCountTokens           Action = "countTokens"
)

type ParsedRoute struct {
	Action   Action
	Model    string
	Effort   string
	RawModel string
}

// ParsePath extracts the Gemini REST operation, normalized model name, and optional
// @effort suffix from v1beta/v1/bare /models paths.
func ParsePath(method, urlPath string) (ParsedRoute, bool) {
	rest, ok := extractModelsRemainder(urlPath)
	if !ok {
		return ParsedRoute{}, false
	}

	if rest == "" {
		if method == http.MethodGet {
			return ParsedRoute{Action: ActionListModels}, true
		}
		return ParsedRoute{}, false
	}

	if method == http.MethodGet {
		if strings.Contains(rest, ":") {
			return ParsedRoute{}, false
		}
		unescaped, err := url.PathUnescape(rest)
		if err != nil {
			return ParsedRoute{}, false
		}
		model, effort, rawModel, ok := splitModelEffort(unescaped)
		if !ok {
			return ParsedRoute{}, false
		}
		return ParsedRoute{
			Action:   ActionGetModel,
			Model:    model,
			Effort:   effort,
			RawModel: rawModel,
		}, true
	}

	if method != http.MethodPost {
		return ParsedRoute{}, false
	}

	colonIdx := strings.LastIndex(rest, ":")
	if colonIdx <= 0 || colonIdx >= len(rest)-1 {
		return ParsedRoute{}, false
	}

	action := Action(rest[colonIdx+1:])
	switch action {
	case ActionGenerateContent, ActionStreamGenerateContent, ActionCountTokens:
	default:
		return ParsedRoute{}, false
	}

	unescaped, err := url.PathUnescape(rest[:colonIdx])
	if err != nil {
		return ParsedRoute{}, false
	}
	model, effort, rawModel, ok := splitModelEffort(unescaped)
	if !ok {
		return ParsedRoute{}, false
	}
	return ParsedRoute{
		Action:   action,
		Model:    model,
		Effort:   effort,
		RawModel: rawModel,
	}, true
}

func extractModelsRemainder(p string) (string, bool) {
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	for _, marker := range []string{"/v1beta/models", "/v1/models"} {
		if idx := strings.Index(p, marker); idx >= 0 {
			prefix := p[:idx]
			if prefix == "" || strings.HasPrefix(prefix, "/models/") {
				rem := p[idx+len(marker):]
				if rem == "" || strings.HasPrefix(rem, "/") {
					return strings.Trim(rem, "/"), true
				}
			}
		}
	}
	if p == "/models" || strings.HasPrefix(p, "/models/") {
		rem := p[len("/models"):]
		return strings.Trim(rem, "/"), true
	}
	return "", false
}

func splitModelEffort(raw string) (model, effort, rawModel string, ok bool) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "models/")
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" {
		return "", "", "", false
	}

	rawModel = cleaned
	if atIdx := strings.LastIndex(cleaned, "@"); atIdx >= 0 {
		model = strings.TrimSpace(cleaned[:atIdx])
		effort = strings.ToLower(strings.TrimSpace(cleaned[atIdx+1:]))
	} else {
		model = cleaned
	}
	model = strings.ToLower(strings.Trim(model, "/"))
	if model == "" {
		return "", "", "", false
	}
	return model, effort, rawModel, true
}
