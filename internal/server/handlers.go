package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/catalog"
	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/translate"
)

// ResolveModelTarget maps an inbound Gemini/Antigravity model ID (case-insensitive,
// ignoring optional "models/" prefix and "@effort" suffix) onto its canonical DeepSeek
// WireTarget and reports whether the alias is disabled by flags or unknown.
func ResolveModelTarget(rawModel string, enablePro, noFast bool) (target translate.WireTarget, disabled bool, known bool) {
	cleaned := strings.ToLower(strings.TrimSpace(rawModel))
	cleaned = strings.TrimPrefix(cleaned, "models/")
	cleaned = strings.Trim(cleaned, "/")
	if at := strings.LastIndex(cleaned, "@"); at > 0 {
		cleaned = strings.TrimSpace(cleaned[:at])
	}

	switch cleaned {
	case "deepseek-flash", "byom/deepseek-flash":
		return translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}, false, true
	case "byom/deepseek-flash-low":
		return translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "low", SupportsVision: true}, false, true
	case "byom/deepseek-flash-high":
		return translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}, false, true
	case "byom/deepseek-flash-xhigh":
		return translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "max", SupportsVision: true}, false, true
	case "byom/deepseek-flash-fast":
		return translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "none", SupportsVision: true}, noFast, true
	case "deepseek-v4-pro", "byom/deepseek-v4-pro":
		return translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "high", SupportsVision: false}, !enablePro, true
	case "byom/deepseek-v4-pro-low":
		return translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "low", SupportsVision: false}, !enablePro, true
	case "byom/deepseek-v4-pro-high":
		return translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "high", SupportsVision: false}, !enablePro, true
	case "byom/deepseek-v4-pro-xhigh":
		return translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "max", SupportsVision: false}, !enablePro, true
	case "byom/deepseek-v4-pro-fast":
		return translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "none", SupportsVision: false}, !enablePro || noFast, true
	default:
		return translate.WireTarget{}, false, false
	}
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if isGRPCRequest(r) {
		s.handleGRPC(w, r)
		return
	}
	if isCloudCodePath(path) {
		s.handleCloudCode(w, r)
		return
	}
	if isAICodePath(path) {
		s.handleAICode(w, r)
		return
	}
	if isGeminiRESTPath(path) {
		s.handleGemini(w, r)
		return
	}
	if path == "/" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"service":  "deepseek-agy",
			"caBundle": s.certs.CABundle,
		})
		return
	}
	gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", "unsupported endpoint")
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		gemini.WriteError(w, http.StatusMethodNotAllowed, "INVALID_ARGUMENT", "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"service":  "deepseek-agy",
		"caBundle": s.certs.CABundle,
	})
}

func (s *Server) handleGRPC(w http.ResponseWriter, r *http.Request) {
	var upstream string
	if strings.HasPrefix(r.URL.Path, "/google.gca.aicode.") {
		upstream = s.cfg.AICodeBaseURL
	} else if len(s.cfg.CloudCodeURLs) > 0 {
		upstream = s.cfg.CloudCodeURLs[0]
	}
	s.proxy.ProxyGRPC(w, r, upstream)
}

func (s *Server) handleCloudCode(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/v1internal:fetchAvailableModels":
			s.proxy.ProxyAugmented(w, r, s.cfg.CloudCodeURLs, func(raw []byte) ([]byte, bool, error) {
				return catalog.InjectAvailableModels(raw, s.catalogOpts())
			})
			return
		case "/v1internal:listExperiments":
			s.proxy.ProxyAugmented(w, r, s.cfg.CloudCodeURLs, func(raw []byte) ([]byte, bool, error) {
				return catalog.InjectExperiments(raw, s.catalogOpts())
			})
			return
		}
	}
	s.proxy.ProxyCloudCodeHTTP(w, r, s.cfg.CloudCodeURLs)
}

func (s *Server) handleAICode(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, ":fetchConfig") {
		s.proxy.ProxyAugmented(w, r, []string{s.cfg.AICodeBaseURL}, func(raw []byte) ([]byte, bool, error) {
			return catalog.InjectAICodeConfig(raw, s.catalogOpts())
		})
		return
	}
	s.proxy.ProxyDirect(w, r, s.cfg.AICodeBaseURL)
}

func (s *Server) handleGemini(w http.ResponseWriter, r *http.Request) {
	route, ok := gemini.ParsePath(r.Method, r.URL.Path)
	if !ok {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			gemini.WriteError(w, http.StatusMethodNotAllowed, "INVALID_ARGUMENT", "method not allowed")
			return
		}
		gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", "unsupported Gemini endpoint")
		return
	}

	switch route.Action {
	case gemini.ActionListModels:
		s.handleListModels(w, r)
	case gemini.ActionGetModel:
		s.handleGetModel(w, r, route)
	case gemini.ActionCountTokens, gemini.ActionGenerateContent, gemini.ActionStreamGenerateContent:
		s.handleModelAction(w, r, route)
	default:
		gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", "unsupported Gemini action")
	}
}

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	if hasRealGoogleCredential(r) {
		s.proxy.ProxyDirect(w, r, s.cfg.GeminiBaseURL)
		return
	}
	models := []gemini.Model{
		syntheticGeminiModel("models/deepseek-flash", deepseek.ModelFlash, "DeepSeek V4.1 Flash", true),
	}
	if s.cfg.EnablePro {
		models = append(models, syntheticGeminiModel("models/deepseek-v4-pro", deepseek.ModelV4Pro, "DeepSeek V4 Pro", true))
	}
	writeJSON(w, http.StatusOK, gemini.ListModelsResponse{Models: models})
}

func (s *Server) handleGetModel(w http.ResponseWriter, r *http.Request, route gemini.ParsedRoute) {
	target, disabled, known := ResolveModelTarget(route.Model, s.cfg.EnablePro, s.cfg.NoFast)
	if known {
		if disabled {
			gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("model %q is disabled or unavailable", route.Model))
			return
		}
		display := "DeepSeek V4.1 Flash"
		if target.WireModel == deepseek.ModelV4Pro {
			display = "DeepSeek V4 Pro"
		}
		writeJSON(w, http.StatusOK, syntheticGeminiModel("models/"+route.Model, target.WireModel, display, target.DefaultEffort != "none"))
		return
	}
	if hasRealGoogleCredential(r) {
		s.proxy.ProxyDirect(w, r, s.cfg.GeminiBaseURL)
		return
	}
	gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("model %q not found", route.Model))
}

func (s *Server) handleModelAction(w http.ResponseWriter, r *http.Request, route gemini.ParsedRoute) {
	target, disabled, known := ResolveModelTarget(route.Model, s.cfg.EnablePro, s.cfg.NoFast)
	if known && disabled {
		gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("model %q is disabled or unavailable", route.Model))
		return
	}
	if !known {
		if hasRealGoogleCredential(r) {
			s.proxy.ProxyDirect(w, r, s.cfg.GeminiBaseURL)
			return
		}
		gemini.WriteError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("model %q not found", route.Model))
		return
	}

	if r.ContentLength > config.MaxDeepSeekBodyBytes {
		gemini.WriteError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request body exceeds 48 MiB limit")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, config.MaxDeepSeekBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			gemini.WriteError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request body exceeds 48 MiB limit")
			return
		}
		gemini.WriteError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "failed to read request body")
		return
	}

	var gReq gemini.GenerateContentRequest
	if err := json.Unmarshal(rawBody, &gReq); err != nil {
		gemini.WriteError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid Gemini JSON request: "+err.Error())
		return
	}

	if route.Action == gemini.ActionCountTokens {
		ctReq := extractCountTokensRequest(rawBody, gReq)
		writeJSON(w, http.StatusOK, gemini.CountTokensResponse{
			TotalTokens: translate.EstimateCountTokens(ctReq),
		})
		return
	}

	if s.cfg.AllowPassthroughOnly || s.dsClient == nil {
		gemini.WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "DeepSeek client is not configured")
		return
	}

	isStream := route.Action == gemini.ActionStreamGenerateContent
	plan, err := translate.BuildChatRequest(gReq, target, route.Effort, isStream, s.cache, "")
	if err != nil {
		gemini.WriteError(w, http.StatusBadRequest, "INVALID_ARGUMENT", config.RedactSecrets(err.Error(), s.cfg.DeepSeekAPIKey))
		return
	}

	if !isStream {
		dsResp, err := s.dsClient.CreateChatCompletion(r.Context(), plan.Request)
		if err != nil {
			s.writeDeepSeekError(w, r.Context(), err)
			return
		}
		outResp, err := translate.TranslateUnaryResponse(dsResp, plan, s.cache, gReq.SessionID)
		if err != nil {
			gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", config.RedactSecrets(err.Error(), s.cfg.DeepSeekAPIKey))
			return
		}
		writeJSON(w, http.StatusOK, outResp)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	sw := gemini.NewStreamWriter(w, gemini.IsSSE(r))
	if err := translate.StreamDeepSeekToGemini(r.Context(), s.dsClient, plan, sw, s.cache, gReq.SessionID); err != nil && !sw.HeadersCommitted() {
		if !errors.Is(err, context.Canceled) && r.Context().Err() == nil {
			s.writeDeepSeekError(w, r.Context(), err)
		}
	}
}

func (s *Server) writeDeepSeekError(w http.ResponseWriter, ctx context.Context, err error) {
	var ue *deepseek.UpstreamError
	if errors.As(err, &ue) {
		gemini.WriteError(w, ue.StatusCode, gemini.HTTPStatusToGeminiStatus(ue.StatusCode), config.RedactSecrets(ue.Error(), s.cfg.DeepSeekAPIKey))
		return
	}
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		gemini.WriteError(w, 499, "CANCELLED", "request cancelled")
		return
	}
	gemini.WriteError(w, http.StatusBadGateway, "UNAVAILABLE", config.RedactSecrets(err.Error(), s.cfg.DeepSeekAPIKey))
}

func extractCountTokensRequest(rawBody []byte, base gemini.GenerateContentRequest) gemini.GenerateContentRequest {
	if len(base.Contents) > 0 || base.SystemInstruction != nil || len(base.Tools) > 0 {
		return base
	}
	var env struct {
		GenerateContentRequest    *gemini.GenerateContentRequest `json:"generateContentRequest"`
		GenerateContentRequestAlt *gemini.GenerateContentRequest `json:"generate_content_request"`
	}
	if err := json.Unmarshal(rawBody, &env); err == nil {
		if env.GenerateContentRequest != nil {
			return *env.GenerateContentRequest
		}
		if env.GenerateContentRequestAlt != nil {
			return *env.GenerateContentRequestAlt
		}
	}
	return base
}

func syntheticGeminiModel(name, baseModelID, displayName string, thinking bool) gemini.Model {
	return gemini.Model{
		Name:                       name,
		BaseModelID:                baseModelID,
		DisplayName:                displayName,
		InputTokenLimit:            config.ContextWindowTokens,
		OutputTokenLimit:           config.MaxOutputTokensLimit,
		SupportedGenerationMethods: []string{"generateContent", "streamGenerateContent", "countTokens"},
		Thinking:                   thinking,
	}
}

func hasRealGoogleCredential(r *http.Request) bool {
	if key := strings.TrimSpace(r.Header.Get("x-goog-api-key")); key != "" && key != config.PlaceholderGeminiAPIKey {
		return true
	}
	if qk := strings.TrimSpace(r.URL.Query().Get("key")); qk != "" && qk != config.PlaceholderGeminiAPIKey {
		return true
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) > len("bearer ") && strings.EqualFold(authHdr[:len("bearer ")], "bearer ") {
		tok := strings.TrimSpace(authHdr[len("bearer "):])
		if tok != "" && tok != config.PlaceholderGeminiAPIKey {
			return true
		}
	}
	return false
}

func isGRPCRequest(r *http.Request) bool {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/grpc")
}

func isCloudCodePath(path string) bool {
	return strings.HasPrefix(path, "/v1internal:") || strings.HasPrefix(path, "/v1internal/")
}

func isAICodePath(path string) bool {
	return strings.HasPrefix(path, "/v1alpha:") ||
		strings.HasPrefix(path, "/v1alpha/") ||
		strings.HasPrefix(path, "/v1beta:") ||
		strings.HasPrefix(path, "/v1main:") ||
		strings.HasPrefix(path, "/v1main/")
}

func isGeminiRESTPath(path string) bool {
	return strings.HasPrefix(path, "/v1beta/") ||
		strings.HasPrefix(path, "/v1/") ||
		path == "/models" ||
		strings.HasPrefix(path, "/models/")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
