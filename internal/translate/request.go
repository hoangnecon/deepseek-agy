package translate

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
)

const (
	maxImagesPerRequest     = 600
	maxStopSequences        = 16
	maxStopSequenceBytes    = 512
	defaultNonThinkMaxToken = 8192
	defaultThinkMaxToken    = 65536
	defaultMaxEffortToken   = 131072
)

// ValidationError signals invalid client input that should map to HTTP 400 INVALID_ARGUMENT.
type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string {
	return e.Message
}

// WireTarget identifies the canonical DeepSeek destination model and capabilities.
type WireTarget struct {
	WireModel      string
	DefaultEffort  string
	SupportsVision bool
}

// EffortResolution describes the effective DeepSeek thinking toggle and effort level.
type EffortResolution struct {
	WireModel       string
	ThinkingEnabled bool
	Effort          string
}

// RequestPlan bundles the translated DeepSeek request alongside correlation metadata needed for response translation.
type RequestPlan struct {
	Request         deepseek.ChatCompletionRequest
	Names           *ToolNameMap
	Resolved        EffortResolution
	IncludeThoughts bool
	ModelVersion    string
	Stream          bool
}

// ResolveEffort applies Gemini -> DeepSeek precedence:
// urlEffort > ThinkingConfig.ThinkingLevel > ThinkingConfig.ThinkingBudget > defaultEffort.
func ResolveEffort(wireModel, urlEffort string, cfg *gemini.ThinkingConfig, defaultEffort string) EffortResolution {
	if enabled, eff, ok := parseEffortToken(urlEffort); ok {
		return EffortResolution{WireModel: wireModel, ThinkingEnabled: enabled, Effort: eff}
	}
	if cfg != nil {
		if strings.TrimSpace(cfg.ThinkingLevel) != "" {
			if enabled, eff, ok := parseEffortToken(cfg.ThinkingLevel); ok {
				return EffortResolution{WireModel: wireModel, ThinkingEnabled: enabled, Effort: eff}
			}
		}
		if cfg.ThinkingBudget != nil && *cfg.ThinkingBudget >= 0 {
			budget := *cfg.ThinkingBudget
			switch {
			case budget == 0:
				return EffortResolution{WireModel: wireModel, ThinkingEnabled: false, Effort: "none"}
			case budget <= 4096:
				return EffortResolution{WireModel: wireModel, ThinkingEnabled: true, Effort: "low"}
			case budget <= 24576:
				return EffortResolution{WireModel: wireModel, ThinkingEnabled: true, Effort: "high"}
			default:
				return EffortResolution{WireModel: wireModel, ThinkingEnabled: true, Effort: "max"}
			}
		}
	}
	if enabled, eff, ok := parseEffortToken(defaultEffort); ok {
		return EffortResolution{WireModel: wireModel, ThinkingEnabled: enabled, Effort: eff}
	}
	return EffortResolution{WireModel: wireModel, ThinkingEnabled: true, Effort: "high"}
}

func parseEffortToken(raw string) (thinkingEnabled bool, effort string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off":
		return false, "none", true
	case "minimal", "low":
		return true, "low", true
	case "medium", "high":
		return true, "high", true
	case "xhigh", "max", "ultra":
		return true, "max", true
	default:
		return false, "", false
	}
}

// BuildChatRequest translates a Gemini GenerateContentRequest into a DeepSeek V4.1 ChatCompletionRequest
// enforcing tool-name sanitization, schema normalization, 3-tier reasoning_content replay,
// tool_choice thinking conflict guards, prompt-aware max_tokens clamping, and vision rules.
func BuildChatRequest(
	req gemini.GenerateContentRequest,
	target WireTarget,
	urlEffort string,
	stream bool,
	cache *replay.Cache,
	fallbackReasoning string,
) (RequestPlan, error) {
	var gc *gemini.GenerationConfig
	if req.GenerationConfig != nil {
		gc = req.GenerationConfig
	}
	var tcCfg *gemini.ThinkingConfig
	if gc != nil {
		tcCfg = gc.ThinkingConfig
	}

	resolved := ResolveEffort(target.WireModel, urlEffort, tcCfg, target.DefaultEffort)
	includeThoughts := true
	if tcCfg != nil && tcCfg.IncludeThoughts != nil {
		includeThoughts = *tcCfg.IncludeThoughts
	}

	names := NewToolNameMap(collectToolNames(req))
	hasToolHistory := contentsHaveToolHistory(req.Contents)
	dsTools, toolChoice := buildToolsAndChoice(req, names, hasToolHistory)

	// DeepSeek rejects "required" and named tool_choice with HTTP 400 when thinking is enabled.
	if resolved.ThinkingEnabled && isForcedToolChoice(toolChoice) {
		resolved.ThinkingEnabled = false
		resolved.Effort = "none"
	}

	dsMsgs := make([]deepseek.ChatMessage, 0, len(req.Contents)+1)

	sysText, respFormat := buildSystemAndFormat(req.SystemInstruction, gc)
	if sysText != "" {
		dsMsgs = append(dsMsgs, deepseek.ChatMessage{Role: "system", Content: sysText})
	}

	convMsgs, err := convertContents(req.Contents, req.SessionID, target, names, len(dsTools) > 0, cache, fallbackReasoning)
	if err != nil {
		return RequestPlan{}, err
	}
	dsMsgs = append(dsMsgs, convMsgs...)
	dsMsgs = SanitizeMessages(dsMsgs)

	hasNonSystem := false
	for _, m := range dsMsgs {
		if m.Role != "system" {
			hasNonSystem = true
			break
		}
	}
	if !hasNonSystem {
		return RequestPlan{}, ValidationError{Message: "request must contain at least one non-system message"}
	}

	maxTokens := resolveMaxTokens(gc, resolved, dsMsgs, dsTools)
	temperature, topP := resolveSampling(gc, target.WireModel, resolved.ThinkingEnabled)
	stops := normalizeStopSequences(gc)

	thinkingType := "enabled"
	if !resolved.ThinkingEnabled {
		thinkingType = "disabled"
	}

	var streamOpts *deepseek.StreamOptions
	if stream {
		streamOpts = &deepseek.StreamOptions{IncludeUsage: true}
	}

	modelVersion := target.WireModel
	if modelVersion == "" {
		modelVersion = req.Model
	}

	dsReq := deepseek.ChatCompletionRequest{
		Model:           target.WireModel,
		Messages:        dsMsgs,
		Tools:           dsTools,
		ToolChoice:      toolChoice,
		Thinking:        &deepseek.ThinkingConfig{Type: thinkingType},
		ReasoningEffort: resolved.Effort,
		MaxTokens:       maxTokens,
		Temperature:     temperature,
		TopP:            topP,
		Stop:            stops,
		ResponseFormat:  respFormat,
		Stream:          stream,
		StreamOptions:   streamOpts,
	}

	return RequestPlan{
		Request:         dsReq,
		Names:           names,
		Resolved:        resolved,
		IncludeThoughts: includeThoughts,
		ModelVersion:    modelVersion,
		Stream:          stream,
	}, nil
}

func collectToolNames(req gemini.GenerateContentRequest) []string {
	var out []string
	for _, t := range req.Tools {
		for _, fd := range t.FunctionDeclarations {
			if fd.Name != "" {
				out = append(out, fd.Name)
			}
		}
	}
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil {
		for _, n := range req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames {
			if n != "" {
				out = append(out, n)
			}
		}
	}
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil && p.FunctionCall.Name != "" {
				out = append(out, p.FunctionCall.Name)
			}
			if p.FunctionResponse != nil && p.FunctionResponse.Name != "" {
				out = append(out, p.FunctionResponse.Name)
			}
		}
	}
	return out
}

func contentsHaveToolHistory(contents []gemini.Content) bool {
	for _, c := range contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil || p.FunctionResponse != nil {
				return true
			}
		}
	}
	return false
}

func buildToolsAndChoice(req gemini.GenerateContentRequest, names *ToolNameMap, hasToolHistory bool) ([]deepseek.ToolDefinition, any) {
	seen := make(map[string]struct{})
	var allTools []deepseek.ToolDefinition
	origToWire := make(map[string]string)

	for _, t := range req.Tools {
		for _, fd := range t.FunctionDeclarations {
			if fd.Name == "" {
				continue
			}
			if _, dup := seen[fd.Name]; dup {
				continue
			}
			seen[fd.Name] = struct{}{}
			wireName := names.Forward(fd.Name)
			origToWire[fd.Name] = wireName
			allTools = append(allTools, deepseek.ToolDefinition{
				Type: "function",
				Function: deepseek.FunctionSpec{
					Name:        wireName,
					Description: fd.Description,
					Parameters:  NormalizeToolSchema(fd),
				},
			})
		}
	}

	if len(allTools) == 0 {
		return nil, nil
	}

	mode := "AUTO"
	var allowed []string
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil {
		if m := strings.ToUpper(strings.TrimSpace(req.ToolConfig.FunctionCallingConfig.Mode)); m != "" {
			mode = m
		}
		allowed = req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames
	}

	switch mode {
	case "NONE":
		if !hasToolHistory {
			return nil, nil
		}
		return allTools, "none"
	case "VALIDATED":
		if len(allowed) > 0 {
			allTools = filterToolsByAllowed(allTools, allowed, names)
		}
		if len(allTools) == 0 {
			return nil, nil
		}
		return allTools, "auto"
	case "ANY":
		if len(allowed) == 1 {
			return allTools, deepseek.ToolChoiceObject{
				Type:     "function",
				Function: deepseek.ToolChoiceFunc{Name: names.Forward(allowed[0])},
			}
		}
		if len(allowed) > 1 {
			allTools = filterToolsByAllowed(allTools, allowed, names)
			if len(allTools) == 0 {
				return nil, nil
			}
		}
		return allTools, "required"
	default: // "AUTO" or unrecognized -> safe auto
		return allTools, "auto"
	}
}

func filterToolsByAllowed(tools []deepseek.ToolDefinition, allowed []string, names *ToolNameMap) []deepseek.ToolDefinition {
	allowSet := make(map[string]struct{}, len(allowed))
	for _, orig := range allowed {
		allowSet[names.Forward(orig)] = struct{}{}
	}
	filtered := make([]deepseek.ToolDefinition, 0, len(allowed))
	for _, td := range tools {
		if _, ok := allowSet[td.Function.Name]; ok {
			filtered = append(filtered, td)
		}
	}
	return filtered
}

func isForcedToolChoice(choice any) bool {
	if s, ok := choice.(string); ok {
		return s == "required"
	}
	_, isNamed := choice.(deepseek.ToolChoiceObject)
	return isNamed
}

func buildSystemAndFormat(sys *gemini.Content, gc *gemini.GenerationConfig) (string, *deepseek.ResponseFormat) {
	var parts []string
	if sys != nil {
		var sysParts []string
		for _, p := range sys.Parts {
			if p.Thought {
				continue
			}
			if p.Text != "" {
				sysParts = append(sysParts, p.Text)
			} else if p.InlineData != nil || p.FileData != nil {
				sysParts = append(sysParts, "[System media omitted]")
			}
		}
		if len(sysParts) > 0 {
			parts = append(parts, strings.Join(sysParts, "\n"))
		}
	}

	var respFmt *deepseek.ResponseFormat
	if gc != nil && strings.EqualFold(strings.TrimSpace(gc.ResponseMimeType), "application/json") {
		respFmt = &deepseek.ResponseFormat{Type: "json_object"}
		schema := gc.ResponseJsonSchema
		if len(schema) == 0 {
			schema = gc.ResponseSchema
		}
		if instr := CompactSchemaInstruction(schema); instr != "" {
			parts = append(parts, instr)
		} else {
			parts = append(parts, "Respond with valid JSON (do not wrap in markdown code fences).")
		}
	}
	return strings.Join(parts, "\n\n"), respFmt
}

type pendingToolCall struct {
	id       string
	origName string
}

func convertContents(
	contents []gemini.Content,
	sessionID string,
	target WireTarget,
	names *ToolNameMap,
	hasTools bool,
	cache *replay.Cache,
	fallbackReasoning string,
) ([]deepseek.ChatMessage, error) {
	var out []deepseek.ChatMessage
	var pending []pendingToolCall
	usedIDs := make(map[string]struct{})
	imageCount := 0
	seq := 0

	nextUniqueID := func(prefix string) string {
		for {
			seq++
			cand := fmt.Sprintf("%s_%d", prefix, seq)
			if _, exists := usedIDs[cand]; !exists {
				usedIDs[cand] = struct{}{}
				return cand
			}
		}
	}

	for _, c := range contents {
		var thoughtParts []string
		var textParts []string
		var mediaParts []gemini.FunctionResponsePart
		var funcCalls []*gemini.FunctionCall
		var funcResponses []*gemini.FunctionResponse

		for _, p := range c.Parts {
			if p.Thought {
				if p.Text != "" {
					thoughtParts = append(thoughtParts, p.Text)
				}
				continue
			}
			if p.Text != "" {
				textParts = append(textParts, p.Text)
			}
			if p.InlineData != nil || p.FileData != nil {
				mediaParts = append(mediaParts, gemini.FunctionResponsePart{
					InlineData: p.InlineData,
					FileData:   p.FileData,
				})
			}
			if p.FunctionCall != nil {
				funcCalls = append(funcCalls, p.FunctionCall)
			}
			if p.FunctionResponse != nil {
				funcResponses = append(funcResponses, p.FunctionResponse)
			}
		}

		// Tool-response turns (even if tagged role:"model" after compaction) route to role:"tool".
		if len(funcResponses) > 0 {
			hasUserProse := len(textParts) > 0
			for idx, fr := range funcResponses {
				callID := fr.ID
				if callID != "" {
					usedIDs[callID] = struct{}{}
					pending = removePendingByID(pending, callID)
				} else if matchedID, rest, found := popPendingByName(pending, fr.Name); found {
					callID = matchedID
					pending = rest
				} else {
					callID = nextUniqueID("call_orphan")
				}

				respText := formatFunctionResponseText(fr.Response, len(fr.Parts) > 0 || (!hasUserProse && idx == len(funcResponses)-1 && len(mediaParts) > 0))
				allMedia := append([]gemini.FunctionResponsePart{}, fr.Parts...)
				if !hasUserProse && idx == len(funcResponses)-1 && len(mediaParts) > 0 {
					allMedia = append(allMedia, mediaParts...)
				}

				content, err := buildMultimodalOrTextContent(respText, allMedia, target, &imageCount)
				if err != nil {
					return nil, err
				}
				out = append(out, deepseek.ChatMessage{
					Role:       "tool",
					ToolCallID: callID,
					Content:    content,
				})
			}

			if hasUserProse {
				content, err := buildMultimodalOrTextContent(strings.Join(textParts, "\n"), mediaParts, target, &imageCount)
				if err != nil {
					return nil, err
				}
				out = append(out, deepseek.ChatMessage{
					Role:    "user",
					Content: content,
				})
			}
			continue
		}

		if strings.EqualFold(c.Role, "model") || len(funcCalls) > 0 {
			pending = nil
			visibleText := strings.Join(textParts, "\n")
			if len(mediaParts) > 0 {
				var notes []string
				for range mediaParts {
					notes = append(notes, "[Earlier model image omitted]")
				}
				if visibleText == "" {
					visibleText = strings.Join(notes, "\n")
				} else {
					visibleText = visibleText + "\n" + strings.Join(notes, "\n")
				}
			}

			var dsCalls []deepseek.ToolCall
			var refs []replay.ToolCallRef
			for _, fc := range funcCalls {
				callID := fc.ID
				if callID == "" {
					callID = nextUniqueID("call")
				} else {
					usedIDs[callID] = struct{}{}
				}
				argsJSON := replay.CanonicalJSON(fc.Args)
				dsCalls = append(dsCalls, deepseek.ToolCall{
					ID:   callID,
					Type: "function",
					Function: deepseek.ToolCallFunction{
						Name:      names.Forward(fc.Name),
						Arguments: argsJSON,
					},
				})
				refs = append(refs, replay.ToolCallRef{
					ID:                callID,
					Name:              fc.Name,
					CanonicalArgsJSON: argsJSON,
				})
				pending = append(pending, pendingToolCall{id: callID, origName: fc.Name})
			}

			var rc *string
			if hasTools {
				thought := strings.Join(thoughtParts, "")
				if thought != "" {
					rc = &thought
				} else if cache != nil {
					if cached, ok := cache.LookupTurn(sessionID, refs, visibleText); ok {
						rc = &cached
					}
				}
				if rc == nil {
					fb := fallbackReasoning
					rc = &fb
				}
			}

			out = append(out, deepseek.ChatMessage{
				Role:             "assistant",
				Content:          visibleText,
				ReasoningContent: rc,
				ToolCalls:        dsCalls,
			})
			continue
		}

		// User / generic turn
		pending = nil
		content, err := buildMultimodalOrTextContent(strings.Join(textParts, "\n"), mediaParts, target, &imageCount)
		if err != nil {
			return nil, err
		}
		out = append(out, deepseek.ChatMessage{
			Role:    "user",
			Content: content,
		})
	}

	return out, nil
}

func removePendingByID(pending []pendingToolCall, id string) []pendingToolCall {
	for i, p := range pending {
		if p.id == id {
			return append(pending[:i], pending[i+1:]...)
		}
	}
	return pending
}

func popPendingByName(pending []pendingToolCall, name string) (string, []pendingToolCall, bool) {
	for i, p := range pending {
		if p.origName == name {
			id := p.id
			rest := append(pending[:i], pending[i+1:]...)
			return id, rest, true
		}
	}
	return "", pending, false
}

func formatFunctionResponseText(resp map[string]any, hasMedia bool) string {
	if len(resp) == 0 {
		if hasMedia {
			return ""
		}
		return "{}"
	}
	if len(resp) == 1 {
		for _, k := range []string{"output", "result"} {
			if s, ok := resp[k].(string); ok {
				return s
			}
		}
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func buildMultimodalOrTextContent(text string, media []gemini.FunctionResponsePart, target WireTarget, imageCount *int) (any, error) {
	if len(media) == 0 {
		return text, nil
	}

	var imageParts []deepseek.ContentPart
	var notes []string

	for _, item := range media {
		if item.InlineData != nil {
			mime := normalizeMIME(item.InlineData.MimeType)
			rawB64 := stripWhitespace(item.InlineData.Data)
			if rawB64 == "" {
				return nil, ValidationError{Message: "inlineData image payload cannot be empty"}
			}
			decodedLen, err := validateBase64Size(rawB64, config.MaxSingleImageBytes)
			if err != nil {
				return nil, err
			}

			if target.SupportsVision && isSupportedImageMIME(mime) {
				*imageCount++
				if *imageCount > maxImagesPerRequest {
					return nil, ValidationError{Message: fmt.Sprintf("request exceeds maximum of %d images", maxImagesPerRequest)}
				}
				imageParts = append(imageParts, deepseek.ContentPart{
					Type: "image_url",
					ImageURL: &deepseek.ImageURL{
						URL:    "data:" + mime + ";base64," + rawB64,
						Detail: "auto",
					},
				})
			} else {
				notes = append(notes, fmt.Sprintf("[Attached media (%s, %d bytes) is not supported by %s]", mime, decodedLen, target.WireModel))
			}
			continue
		}

		if item.FileData != nil {
			uri := strings.TrimSpace(item.FileData.FileURI)
			mime := normalizeMIME(item.FileData.MimeType)
			if target.SupportsVision && isHTTPURL(uri) && (mime == "" || isSupportedImageMIME(mime)) {
				*imageCount++
				if *imageCount > maxImagesPerRequest {
					return nil, ValidationError{Message: fmt.Sprintf("request exceeds maximum of %d images", maxImagesPerRequest)}
				}
				imageParts = append(imageParts, deepseek.ContentPart{
					Type:     "image_url",
					ImageURL: &deepseek.ImageURL{URL: uri, Detail: "auto"},
				})
			} else {
				notes = append(notes, fmt.Sprintf("[Referenced file (%s): %s]", mime, uri))
			}
		}
	}

	combinedText := text
	if len(notes) > 0 {
		if combinedText == "" {
			combinedText = strings.Join(notes, "\n")
		} else {
			combinedText = combinedText + "\n" + strings.Join(notes, "\n")
		}
	}

	if len(imageParts) == 0 {
		return combinedText, nil
	}

	parts := make([]deepseek.ContentPart, 0, len(imageParts)+1)
	if combinedText != "" {
		parts = append(parts, deepseek.ContentPart{Type: "text", Text: combinedText})
	}
	parts = append(parts, imageParts...)
	return parts, nil
}

func validateBase64Size(cleanB64 string, maxBytes int) (int, error) {
	// Quick upper-bound check before allocating full decode buffer.
	if est := base64.StdEncoding.DecodedLen(len(cleanB64)); est > maxBytes+4 {
		return 0, ValidationError{Message: fmt.Sprintf("image exceeds %d bytes single-image limit", maxBytes)}
	}
	decoded, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cleanB64)
		if err != nil {
			return 0, ValidationError{Message: "invalid base64 image encoding"}
		}
	}
	if len(decoded) > maxBytes {
		return 0, ValidationError{Message: fmt.Sprintf("image (%d bytes) exceeds %d bytes single-image limit", len(decoded), maxBytes)}
	}
	return len(decoded), nil
}

func stripWhitespace(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, s)
}

func normalizeMIME(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	if semi := strings.IndexByte(m, ';'); semi >= 0 {
		m = strings.TrimSpace(m[:semi])
	}
	return m
}

func isSupportedImageMIME(mime string) bool {
	switch normalizeMIME(mime) {
	case "image/jpeg", "image/jpg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func isHTTPURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}

func resolveMaxTokens(gc *gemini.GenerationConfig, resolved EffortResolution, msgs []deepseek.ChatMessage, tools []deepseek.ToolDefinition) int {
	maxTokens := defaultThinkMaxToken
	if !resolved.ThinkingEnabled {
		maxTokens = defaultNonThinkMaxToken
	} else if resolved.Effort == "max" {
		maxTokens = defaultMaxEffortToken
	}

	if gc != nil && gc.MaxOutputTokens > 0 {
		maxTokens = min(gc.MaxOutputTokens, config.MaxOutputTokensLimit)
	}

	estimatedPrompt := estimateChatRequestPromptTokens(msgs, tools)
	budgetCap := max(config.MinClampedOutputTokens, config.ContextWindowTokens-estimatedPrompt)
	if maxTokens > budgetCap {
		maxTokens = budgetCap
	}
	return maxTokens
}

func resolveSampling(gc *gemini.GenerationConfig, wireModel string, thinkingEnabled bool) (temperature *float64, topP *float64) {
	if gc == nil {
		return nil, nil
	}
	if thinkingEnabled {
		// DeepSeek ignores temperature in thinking mode and clamps deepseek-flash top_p to [0.95, 1.0].
		if gc.TopP != nil && wireModel == deepseek.ModelFlash {
			v := *gc.TopP
			if v < 0.95 {
				v = 0.95
			} else if v > 1.0 {
				v = 1.0
			}
			topP = &v
		}
		return nil, topP
	}

	if gc.Temperature != nil {
		t := *gc.Temperature
		if t < 0 {
			t = 0
		} else if t > 2.0 {
			t = 2.0
		}
		temperature = &t
	}
	if gc.TopP != nil && wireModel == deepseek.ModelV4Pro {
		p := *gc.TopP
		if p > 0 {
			if p > 1.0 {
				p = 1.0
			}
			topP = &p
		}
	}
	return temperature, topP
}

func normalizeStopSequences(gc *gemini.GenerationConfig) []string {
	if gc == nil || len(gc.StopSequences) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(gc.StopSequences), maxStopSequences))
	for _, s := range gc.StopSequences {
		if s == "" {
			continue
		}
		if len(s) > maxStopSequenceBytes {
			s = truncateUTF8(s, maxStopSequenceBytes)
		}
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) == maxStopSequences {
			break
		}
	}
	return out
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	for n > 0 && !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n]
}
