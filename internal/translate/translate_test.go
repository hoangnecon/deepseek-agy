package translate_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
	"github.com/hoangnecon/deepseek-agy/internal/translate"
)

func TestToolNameMapDisambiguatesPrefixCollisionsRoundTrip(t *testing.T) {
	longA := strings.Repeat("a", 125) + ".one"
	longB := strings.Repeat("a", 125) + ":two"
	originals := []string{
		"plain_tool-1",
		"mcp.fs:read.file",
		"mcp/fs:read-file",
		"mcp_fs_read_file", // valid literal that looks like sanitized prefix
		longA,
		longB,
	}

	m := translate.NewToolNameMap(originals)
	seenWire := make(map[string]string)

	for _, orig := range originals {
		wire := m.Forward(orig)
		if wire == "" || len(wire) > 128 {
			t.Fatalf("Forward(%q) = %q (len=%d), want non-empty <=128", orig, wire, len(wire))
		}
		for i := 0; i < len(wire); i++ {
			b := wire[i]
			valid := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
			if !valid {
				t.Fatalf("Forward(%q) = %q contains invalid byte %q", orig, wire, b)
			}
		}
		if prev, dup := seenWire[wire]; dup {
			t.Fatalf("wire collision: %q and %q both mapped to %q", prev, orig, wire)
		}
		seenWire[wire] = orig

		if gotOrig := m.Reverse(wire); gotOrig != orig {
			t.Fatalf("Reverse(%q) = %q, want %q", wire, gotOrig, orig)
		}
	}

	if got := m.Forward("plain_tool-1"); got != "plain_tool-1" {
		t.Fatalf("already-valid tool name altered: got %q", got)
	}
	if got := m.Reverse("unknown_wire_name"); got != "unknown_wire_name" {
		t.Fatalf("unknown reverse name = %q, want passthrough", got)
	}
}

func TestNormalizeSchemaPrefersJsonSchemaAndParsesInt64Strings(t *testing.T) {
	decl := gemini.FunctionDeclaration{
		Name: "search_files",
		Parameters: map[string]any{
			"type": "OBJECT",
			"properties": map[string]any{
				"legacy": map[string]any{"type": "STRING"},
			},
		},
		ParametersJsonSchema: map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "OBJECT",
			"properties": map[string]any{
				"tags": map[string]any{
					"type":     "ARRAY",
					"minItems": "2",
					"maxItems": "10",
					"items": map[string]any{
						"type":      "STRING",
						"minLength": "1",
						"maxLength": "64",
					},
				},
				"meta": map[string]any{
					"type":          "OBJECT",
					"minProperties": "1",
					"maxProperties": "5",
				},
			},
			"required": []string{"tags"},
		},
	}

	norm := translate.NormalizeToolSchema(decl)
	if _, hasSchema := norm["$schema"]; hasSchema {
		t.Fatalf("expected $schema to be stripped: %#v", norm)
	}
	if norm["type"] != "object" {
		t.Fatalf("norm[type] = %#v, want object", norm["type"])
	}
	props := norm["properties"].(map[string]any)
	if _, hasLegacy := props["legacy"]; hasLegacy {
		t.Fatal("expected ParametersJsonSchema to take precedence over Parameters")
	}

	tags := props["tags"].(map[string]any)
	if tags["type"] != "array" {
		t.Fatalf("tags.type = %#v, want array", tags["type"])
	}
	if tags["minItems"] != int64(2) || tags["maxItems"] != int64(10) {
		t.Fatalf("tags min/maxItems = %#v / %#v, want int64(2)/int64(10)", tags["minItems"], tags["maxItems"])
	}
	items := tags["items"].(map[string]any)
	if items["type"] != "string" || items["minLength"] != int64(1) || items["maxLength"] != int64(64) {
		t.Fatalf("items normalized unexpectedly: %#v", items)
	}

	meta := props["meta"].(map[string]any)
	if meta["type"] != "object" || meta["minProperties"] != int64(1) || meta["maxProperties"] != int64(5) {
		t.Fatalf("meta normalized unexpectedly: %#v", meta)
	}
	if metaProps, ok := meta["properties"].(map[string]any); !ok || metaProps == nil {
		t.Fatalf("expected empty properties:{} on nested object without properties, got %#v", meta["properties"])
	}

	// Verify CompactSchemaInstruction strips $schema and produces compact JSON instruction.
	instr := translate.CompactSchemaInstruction(decl.ParametersJsonSchema)
	if !strings.Contains(instr, `"minItems":2`) || strings.Contains(instr, "$schema") {
		t.Fatalf("CompactSchemaInstruction = %q", instr)
	}
}

func TestReasoningContentReplayAndToolConfigModeNONEAndANY(t *testing.T) {
	cache := replay.NewCache(64, 1<<20, time.Hour)
	cache.StoreTurn("sess-1", []replay.ToolCallRef{
		{ID: "call_old", Name: "mcp.fs:read", CanonicalArgsJSON: `{"path":"a.go"}`},
	}, "", "cached-tool-reasoning")
	cache.StoreTurn("sess-1", nil, "First turn final answer.", "cached-nontool-reasoning")

	targetFlash := translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}

	// 1. NONE without tool history -> omits tools & tool_choice completely, omits reasoning_content.
	noHistReq := gemini.GenerateContentRequest{
		SessionID: "sess-1",
		Contents: []gemini.Content{
			{Role: "user", Parts: []gemini.Part{{Text: "hi"}}},
			{Role: "model", Parts: []gemini.Part{{Text: "wire-thought", Thought: true}, {Text: "First turn final answer."}}},
			{Role: "user", Parts: []gemini.Part{{Text: "follow-up"}}},
		},
		Tools:      []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{{Name: "mcp.fs:read"}}}},
		ToolConfig: &gemini.ToolConfig{FunctionCallingConfig: &gemini.FunctionCallingConfig{Mode: "NONE"}},
	}
	planNoTools, err := translate.BuildChatRequest(noHistReq, targetFlash, "", false, cache, "")
	if err != nil {
		t.Fatalf("BuildChatRequest NONE no-history: %v", err)
	}
	if len(planNoTools.Request.Tools) != 0 || planNoTools.Request.ToolChoice != nil {
		t.Fatalf("NONE without history must omit tools & tool_choice, got tools=%d choice=%#v", len(planNoTools.Request.Tools), planNoTools.Request.ToolChoice)
	}
	if planNoTools.Request.Messages[1].ReasoningContent != nil {
		t.Fatalf("without tools, reasoning_content must be nil/omitted, got %#v", planNoTools.Request.Messages[1].ReasoningContent)
	}

	// 2. NONE WITH tool history -> keeps tools & sets tool_choice:"none" AND replays 3-tier reasoning_content.
	withHistReq := gemini.GenerateContentRequest{
		SessionID: "sess-1",
		Contents: []gemini.Content{
			{Role: "user", Parts: []gemini.Part{{Text: "read a.go"}}},
			{Role: "model", Parts: []gemini.Part{{FunctionCall: &gemini.FunctionCall{ID: "call_old", Name: "mcp.fs:read", Args: map[string]any{"path": "a.go"}}}}},
			{Role: "user", Parts: []gemini.Part{{FunctionResponse: &gemini.FunctionResponse{ID: "call_old", Name: "mcp.fs:read", Response: map[string]any{"output": "package a"}}}}},
			{Role: "model", Parts: []gemini.Part{{Text: "First turn final answer."}}}, // non-tool completed turn -> Tier 2 sess+text lookup
			{Role: "user", Parts: []gemini.Part{{Text: "earlier native turn?"}}},
			{Role: "model", Parts: []gemini.Part{{Text: "Earlier uncached native answer"}}}, // Tier 3 fallback -> ""
			{Role: "user", Parts: []gemini.Part{{Text: "now explain"}}},
		},
		Tools:      []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{{Name: "mcp.fs:read"}}}},
		ToolConfig: &gemini.ToolConfig{FunctionCallingConfig: &gemini.FunctionCallingConfig{Mode: "NONE"}},
	}
	planNoneWithHist, err := translate.BuildChatRequest(withHistReq, targetFlash, "", false, cache, "")
	if err != nil {
		t.Fatalf("BuildChatRequest NONE with-history: %v", err)
	}
	if len(planNoneWithHist.Request.Tools) != 1 || planNoneWithHist.Request.ToolChoice != "none" {
		t.Fatalf("NONE with history must keep tools + tool_choice=\"none\", got tools=%d choice=%#v", len(planNoneWithHist.Request.Tools), planNoneWithHist.Request.ToolChoice)
	}
	// Check all 3 assistant messages have non-nil ReasoningContent:
	mTool := planNoneWithHist.Request.Messages[1]
	mNonTool := planNoneWithHist.Request.Messages[3]
	mMixedFallback := planNoneWithHist.Request.Messages[5]
	if mTool.ReasoningContent == nil || *mTool.ReasoningContent != "cached-tool-reasoning" {
		t.Fatalf("assistant tool turn reasoning_content = %#v, want cached-tool-reasoning", mTool.ReasoningContent)
	}
	if mNonTool.ReasoningContent == nil || *mNonTool.ReasoningContent != "cached-nontool-reasoning" {
		t.Fatalf("assistant non-tool turn reasoning_content = %#v, want cached-nontool-reasoning", mNonTool.ReasoningContent)
	}
	if mMixedFallback.ReasoningContent == nil || *mMixedFallback.ReasoningContent != "" {
		t.Fatalf("mixed/miss assistant turn must get non-nil empty fallback ptr(\"\"), got %#v", mMixedFallback.ReasoningContent)
	}
	// Also verify tool call name in history was sanitized cleanly via ToolNameMap.
	if len(mTool.ToolCalls) != 1 || mTool.ToolCalls[0].Function.Name == "mcp.fs:read" {
		t.Fatalf("expected sanitized historical tool name, got %+v", mTool.ToolCalls)
	}

	// 3. ANY with single allowed function + thinking requested -> forces thinking:disabled + reasoning_effort:none + named ToolChoice.
	anyReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "go"}}}},
		Tools: []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{
			{Name: "mcp.fs:read"},
			{Name: "other_tool"},
		}}},
		ToolConfig: &gemini.ToolConfig{
			FunctionCallingConfig: &gemini.FunctionCallingConfig{
				Mode:                 "ANY",
				AllowedFunctionNames: []string{"mcp.fs:read"},
			},
		},
		GenerationConfig: &gemini.GenerationConfig{
			ThinkingConfig: &gemini.ThinkingConfig{ThinkingLevel: "HIGH"},
		},
	}
	planAny, err := translate.BuildChatRequest(anyReq, targetFlash, "high", false, cache, "")
	if err != nil {
		t.Fatalf("BuildChatRequest ANY: %v", err)
	}
	if planAny.Request.Thinking == nil || planAny.Request.Thinking.Type != "disabled" || planAny.Request.ReasoningEffort != "none" {
		t.Fatalf("ANY must force thinking:disabled + reasoning_effort:none, got thinking=%+v effort=%q", planAny.Request.Thinking, planAny.Request.ReasoningEffort)
	}
	tcObj, ok := planAny.Request.ToolChoice.(deepseek.ToolChoiceObject)
	if !ok || tcObj.Type != "function" || tcObj.Function.Name != planAny.Names.Forward("mcp.fs:read") {
		t.Fatalf("unexpected named ToolChoice: %#v", planAny.Request.ToolChoice)
	}
}

func TestPromptAwareMaxTokensClampRespectsFloorAndSmallUserCap(t *testing.T) {
	targetFlash := translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}

	// 1. Small user maxOutputTokens=256 is preserved (not inflated to 1024), and max_completion_tokens never appears.
	smallReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
		GenerationConfig: &gemini.GenerationConfig{
			MaxOutputTokens: 256,
		},
	}
	planSmall, err := translate.BuildChatRequest(smallReq, targetFlash, "high", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest small cap: %v", err)
	}
	if planSmall.Request.MaxTokens != 256 {
		t.Fatalf("MaxTokens = %d, want 256", planSmall.Request.MaxTokens)
	}
	rawSmall, _ := json.Marshal(planSmall.Request)
	if strings.Contains(string(rawSmall), "max_completion_tokens") {
		t.Fatalf("must never emit max_completion_tokens: %s", rawSmall)
	}

	// 2. Massive prompt near 1,048,576 tokens clamps default 65536 down to floor 1024.
	hugePrompt := strings.Repeat("word ", 630000) // ~3.15M bytes -> ~1,050,000 estimated tokens
	hugeReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: hugePrompt}}}},
	}
	planHuge, err := translate.BuildChatRequest(hugeReq, targetFlash, "high", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest huge prompt: %v", err)
	}
	if planHuge.Request.MaxTokens != config.MinClampedOutputTokens {
		t.Fatalf("MaxTokens = %d, want floor %d", planHuge.Request.MaxTokens, config.MinClampedOutputTokens)
	}

	// 3. Sampling rules: flash thinking strips temperature and clamps top_p to [0.95, 1.0]; pro thinking strips top_p.
	lowTopP := 0.4
	temp := 0.7
	sampReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hi"}}}},
		GenerationConfig: &gemini.GenerationConfig{
			Temperature:      &temp,
			TopP:             &lowTopP,
			ResponseMimeType: "application/json",
			ResponseSchema:   map[string]any{"type": "OBJECT", "properties": map[string]any{"ok": map[string]any{"type": "BOOLEAN"}}},
		},
	}
	planFlashSamp, err := translate.BuildChatRequest(sampReq, targetFlash, "high", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest flash sampling: %v", err)
	}
	if planFlashSamp.Request.Temperature != nil {
		t.Fatalf("thinking mode must omit temperature, got %v", *planFlashSamp.Request.Temperature)
	}
	if planFlashSamp.Request.TopP == nil || *planFlashSamp.Request.TopP != 0.95 {
		t.Fatalf("flash thinking top_p = %v, want 0.95 clamp", planFlashSamp.Request.TopP)
	}
	if planFlashSamp.Request.ResponseFormat == nil || planFlashSamp.Request.ResponseFormat.Type != "json_object" {
		t.Fatalf("expected json_object response_format, got %+v", planFlashSamp.Request.ResponseFormat)
	}
	if sys, _ := planFlashSamp.Request.Messages[0].Content.(string); !strings.Contains(sys, `"type":"object"`) {
		t.Fatalf("expected schema prompt instruction in system message, got %q", sys)
	}

	targetPro := translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "high", SupportsVision: false}
	planProSamp, err := translate.BuildChatRequest(sampReq, targetPro, "high", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest pro sampling: %v", err)
	}
	if planProSamp.Request.TopP != nil {
		t.Fatalf("pro thinking mode must omit top_p, got %v", *planProSamp.Request.TopP)
	}
}

func TestSanitizeMixedToolMediaAndOrphans(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	targetFlash := translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}
	targetPro := translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "high", SupportsVision: false}

	req := gemini.GenerateContentRequest{
		Contents: []gemini.Content{
			// Orphaned tool result at start -> must become user preserving text + image!
			{Role: "user", Parts: []gemini.Part{
				{FunctionResponse: &gemini.FunctionResponse{
					ID:       "orphan_1",
					Name:     "capture",
					Response: map[string]any{"output": "early shot"},
					Parts:    []gemini.FunctionResponsePart{{InlineData: &gemini.Blob{MimeType: "image/png", Data: pngB64}}},
				}},
			}},
			// Assistant with an image in model role (must be text note, never image_url!) + two tool calls (one paired, one unpaired)
			{Role: "model", Parts: []gemini.Part{
				{InlineData: &gemini.Blob{MimeType: "image/png", Data: pngB64}},
				{FunctionCall: &gemini.FunctionCall{ID: "call_ok", Name: "capture", Args: map[string]any{}}},
				{FunctionCall: &gemini.FunctionCall{ID: "call_lost", Name: "missing_fn", Args: map[string]any{"x": 1}}},
			}},
			// Tool result tagged role:"model" (compaction quirk) carrying FunctionResponse.parts + sibling inlineData on pure tool turn!
			{Role: "model", Parts: []gemini.Part{
				{FunctionResponse: &gemini.FunctionResponse{
					ID:       "call_ok",
					Name:     "capture",
					Response: map[string]any{"output": "screen ready"},
					Parts:    []gemini.FunctionResponsePart{{InlineData: &gemini.Blob{MimeType: "image/png", Data: pngB64}}},
				}},
				{InlineData: &gemini.Blob{MimeType: "image/png", Data: pngB64}},
			}},
		},
		Tools: []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{{Name: "capture"}, {Name: "missing_fn"}}}},
	}

	planFlash, err := translate.BuildChatRequest(req, targetFlash, "none", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest flash media: %v", err)
	}
	if len(planFlash.Request.Messages) != 3 {
		t.Fatalf("expected 3 sanitized messages, got %d: %+v", len(planFlash.Request.Messages), planFlash.Request.Messages)
	}

	// Msg 0: orphaned tool converted to user with []ContentPart preserving image_url
	orphanMsg := planFlash.Request.Messages[0]
	if orphanMsg.Role != "user" {
		t.Fatalf("orphan role = %q, want user", orphanMsg.Role)
	}
	orphanParts, ok := orphanMsg.Content.([]deepseek.ContentPart)
	if !ok || len(orphanParts) != 2 || !strings.Contains(orphanParts[0].Text, "[Earlier tool result]") || orphanParts[1].Type != "image_url" {
		t.Fatalf("orphan multimodal content unexpectedly transformed: %#v", orphanMsg.Content)
	}

	// Msg 1: assistant kept matched call_ok, dropped unmatched call_lost into prose, omitted assistant image_url
	asstMsg := planFlash.Request.Messages[1]
	if asstMsg.Role != "assistant" || len(asstMsg.ToolCalls) != 1 || asstMsg.ToolCalls[0].ID != "call_ok" {
		t.Fatalf("assistant calls not sanitized cleanly: %+v", asstMsg)
	}
	asstStr, _ := asstMsg.Content.(string)
	if !strings.Contains(asstStr, "[Earlier model image omitted]") || !strings.Contains(asstStr, "[Earlier tool call missing_fn(") {
		t.Fatalf("assistant prose = %q, expected model image note and lost tool call prose", asstStr)
	}

	// Msg 2: paired role:"tool" with text + 2 image_urls (from FunctionResponse.parts and sibling InlineData)
	toolMsg := planFlash.Request.Messages[2]
	if toolMsg.Role != "tool" || toolMsg.ToolCallID != "call_ok" {
		t.Fatalf("toolMsg header = %+v", toolMsg)
	}
	toolParts, ok := toolMsg.Content.([]deepseek.ContentPart)
	if !ok || len(toolParts) != 3 || toolParts[0].Type != "text" || toolParts[1].Type != "image_url" || toolParts[2].Type != "image_url" {
		t.Fatalf("toolMsg multimodal parts = %#v, want 1 text + 2 image_urls", toolMsg.Content)
	}

	// On text-only deepseek-v4-pro, images degrade to deterministic text notes in plain string content.
	planPro, err := translate.BuildChatRequest(req, targetPro, "none", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest pro media: %v", err)
	}
	proToolStr, ok := planPro.Request.Messages[2].Content.(string)
	if !ok || !strings.Contains(proToolStr, "not supported by deepseek-v4-pro") {
		t.Fatalf("pro tool content = %#v, want plain string unsupported-media note", planPro.Request.Messages[2].Content)
	}
}

func TestResponseBrokenToolArgsNeverNull(t *testing.T) {
	names := translate.NewToolNameMap([]string{"mcp.fs:read"})
	plan := translate.RequestPlan{
		Names:           names,
		IncludeThoughts: true,
		ModelVersion:    "deepseek-flash",
	}
	resp := &deepseek.ChatCompletionResponse{
		ID:    "u1",
		Model: "deepseek-flash",
		Choices: []deepseek.Choice{
			{
				Index:        0,
				FinishReason: "tool_calls",
				Message: deepseek.ResponseMessage{
					Role:             "assistant",
					ReasoningContent: "checking",
					ToolCalls: []deepseek.ToolCall{
						{ID: "c1", Type: "function", Function: deepseek.ToolCallFunction{Name: names.Forward("mcp.fs:read"), Arguments: "{broken json"}},
						{ID: "c2", Type: "function", Function: deepseek.ToolCallFunction{Name: names.Forward("mcp.fs:read"), Arguments: ""}},
					},
				},
			},
		},
	}

	gemResp, err := translate.TranslateUnaryResponse(resp, plan, nil, "")
	if err != nil {
		t.Fatalf("TranslateUnaryResponse: %v", err)
	}
	b, err := json.Marshal(gemResp)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(b), `"args":null`) {
		t.Fatalf("serialized response contains args:null: %s", b)
	}
	if strings.Count(string(b), `"args":{}`) != 2 {
		t.Fatalf("expected 2 empty args objects in %s", b)
	}
	parts := gemResp.Candidates[0].Content.Parts
	if parts[1].FunctionCall.Name != "mcp.fs:read" || parts[1].ThoughtSignature != gemini.PlaceholderThoughtSignature {
		t.Fatalf("first functionCall = %+v", parts[1])
	}
	if parts[2].ThoughtSignature != "" {
		t.Fatalf("second parallel functionCall must NOT carry thoughtSignature, got %q", parts[2].ThoughtSignature)
	}
}

func TestTranslateResponseParallelCallsAndErrorAndEOFEdgeCases(t *testing.T) {
	names := translate.NewToolNameMap([]string{"mcp.a:one", "mcp.b:two"})
	cache := replay.NewCache(32, 1<<20, time.Hour)
	plan := translate.RequestPlan{
		Names:           names,
		IncludeThoughts: false, // must omit Thought parts from Gemini SSE while still populating ReplayCache!
		ModelVersion:    "deepseek-flash",
		Stream:          true,
		Request: deepseek.ChatCompletionRequest{
			Model:    deepseek.ModelFlash,
			Messages: []deepseek.ChatMessage{{Role: "user", Content: "go"}},
		},
	}

	// 1. Unary HTTP 200 Error / empty choices -> returns error (never empty STOP).
	if _, err := translate.TranslateUnaryResponse(&deepseek.ChatCompletionResponse{
		Error: &deepseek.ErrorDetail{Message: "backend overloaded"},
	}, plan, cache, "s1"); err == nil {
		t.Fatal("expected error for unary HTTP 200 error payload")
	}

	// 2. Streaming parallel tool calls (out-of-order Delta indices 1 then 0) + usage -> ONE chunk sorted by Index with PlaceholderThoughtSignature ONLY on index 0.
	srvParallel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, ": keep-alive\n\n")
		_, _ = io.WriteString(w, fmt.Sprintf("data: {\"id\":\"s1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"secret thought\",\"tool_calls\":[{\"index\":1,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":\"{\\\"b\\\":2}\"}}]},\"finish_reason\":null}]}\n\n", names.Forward("mcp.b:two")))
		_, _ = io.WriteString(w, fmt.Sprintf("data: {\"id\":\"s1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c0\",\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":\"{\\\"a\\\":1}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":8,\"total_tokens\":18,\"prompt_cache_hit_tokens\":4,\"completion_tokens_details\":{\"reasoning_tokens\":5}}}\n\n", names.Forward("mcp.a:one")))
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srvParallel.Close()

	dsClient := deepseek.NewClient(srvParallel.URL, config.NewSecretString("sk-1"), time.Second)
	rec := httptest.NewRecorder()
	sw := gemini.NewStreamWriter(rec, true)
	if err := translate.StreamDeepSeekToGemini(context.Background(), dsClient, plan, sw, cache, "sess-p"); err != nil {
		t.Fatalf("StreamDeepSeekToGemini parallel: %v", err)
	}

	sseBody := rec.Body.String()
	if strings.Contains(sseBody, "[DONE]") {
		t.Fatalf("Gemini SSE must NOT contain [DONE]: %s", sseBody)
	}
	if strings.Contains(sseBody, "secret thought") {
		t.Fatalf("IncludeThoughts=false must omit thought text from Gemini output: %s", sseBody)
	}
	// Verify ReplayCache still received the thought keyed by tool call ID!
	if gotRC, ok := cache.Get(replay.KeyToolCallID("c0")); !ok || gotRC != "secret thought" {
		t.Fatalf("ReplayCache did not store thought when IncludeThoughts=false: ok=%v rc=%q", ok, gotRC)
	}

	// Expect exactly 1 data frame containing both parallel calls sorted (c0 then c1), sig ONLY on c0.
	frames := strings.Split(strings.TrimSpace(sseBody), "\n\n")
	if len(frames) != 1 || !strings.HasPrefix(frames[0], "data: ") {
		t.Fatalf("expected 1 SSE data frame, got %d: %q", len(frames), sseBody)
	}
	var outResp gemini.GenerateContentResponse
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[0], "data: ")), &outResp); err != nil {
		t.Fatalf("unmarshal SSE frame: %v", err)
	}
	parts := outResp.Candidates[0].Content.Parts
	if len(parts) != 2 || parts[0].FunctionCall.Name != "mcp.a:one" || parts[1].FunctionCall.Name != "mcp.b:two" {
		t.Fatalf("parallel parts not sorted or reverse-mapped: %+v", parts)
	}
	if parts[0].ThoughtSignature != gemini.PlaceholderThoughtSignature || parts[1].ThoughtSignature != "" {
		t.Fatalf("bad thoughtSignature placement: p0=%q p1=%q", parts[0].ThoughtSignature, parts[1].ThoughtSignature)
	}
	if outResp.UsageMetadata == nil || outResp.UsageMetadata.ThoughtsTokenCount != 5 || outResp.UsageMetadata.CandidatesTokenCount != 3 || outResp.UsageMetadata.CachedContentTokenCount != 4 {
		t.Fatalf("unexpected UsageMetadata: %+v", outResp.UsageMetadata)
	}

	// 3. Premature EOF: `: keep-alive` followed by `data: [DONE]` with zero valid chunks -> Abort 502 (NEVER STOP!).
	srvEmptyDone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keep-alive\n\ndata: [DONE]\n\n")
	}))
	defer srvEmptyDone.Close()

	dsClientEmpty := deepseek.NewClient(srvEmptyDone.URL, config.NewSecretString("sk-1"), time.Second)
	recEmpty := httptest.NewRecorder()
	swEmpty := gemini.NewStreamWriter(recEmpty, true)
	if err := translate.StreamDeepSeekToGemini(context.Background(), dsClientEmpty, plan, swEmpty, nil, ""); err == nil {
		t.Fatal("expected error for keep-alive + [DONE] with no finish_reason")
	}
	if recEmpty.Code != http.StatusBadGateway || strings.Contains(recEmpty.Body.String(), `"STOP"`) {
		t.Fatalf("expected 502 error without STOP, got code=%d body=%s", recEmpty.Code, recEmpty.Body.String())
	}

	// 4. Mid-stream HTTP 200 error after first chunk -> SSE error frame emitted, NO STOP.
	srvMidErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"m1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"upstream crashed\",\"type\":\"server_error\",\"code\":\"server_error\"},\"choices\":[]}\n\n")
	}))
	defer srvMidErr.Close()

	dsClientMid := deepseek.NewClient(srvMidErr.URL, config.NewSecretString("sk-1"), time.Second)
	recMid := httptest.NewRecorder()
	swMid := gemini.NewStreamWriter(recMid, true)
	if err := translate.StreamDeepSeekToGemini(context.Background(), dsClientMid, plan, swMid, nil, ""); err == nil {
		t.Fatal("expected error on mid-stream error frame")
	}
	if !strings.Contains(recMid.Body.String(), "upstream crashed") || strings.Contains(recMid.Body.String(), `"STOP"`) {
		t.Fatalf("expected mid-stream SSE error without STOP, got: %s", recMid.Body.String())
	}
}

func TestStreamClientDisconnectCancelsUpstreamCleanly(t *testing.T) {
	upstreamCanceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"d1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
			close(upstreamCanceled)
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	dsClient := deepseek.NewClient(srv.URL, config.NewSecretString("sk-1"), time.Second)
	plan := translate.RequestPlan{
		ModelVersion: "deepseek-flash",
		Stream:       true,
		Request:      deepseek.ChatCompletionRequest{Model: deepseek.ModelFlash, Messages: []deepseek.ChatMessage{{Role: "user", Content: "hi"}}},
	}

	rec := httptest.NewRecorder()
	sw := gemini.NewStreamWriter(rec, true)

	done := make(chan error, 1)
	go func() {
		done <- translate.StreamDeepSeekToGemini(ctx, dsClient, plan, sw, nil, "")
	}()

	time.Sleep(40 * time.Millisecond)
	cancel()

	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if strings.Contains(rec.Body.String(), `"STOP"`) {
		t.Fatalf("client cancel must not emit fake STOP: %s", rec.Body.String())
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream request was not canceled cleanly")
	}
}

func TestEstimateCountTokensCoversTextImagesAndTools(t *testing.T) {
	if got := translate.EstimateCountTokens(gemini.GenerateContentRequest{}); got != 1 {
		t.Fatalf("empty EstimateCountTokens = %d, want 1", got)
	}

	baseReq := gemini.GenerateContentRequest{
		SystemInstruction: &gemini.Content{Parts: []gemini.Part{{Text: "Be concise."}}},
		Contents: []gemini.Content{
			{Role: "user", Parts: []gemini.Part{{Text: "Inspect diagram and run tool."}}},
		},
	}
	baseCount := translate.EstimateCountTokens(baseReq)

	richReq := baseReq
	richReq.Contents = append(richReq.Contents,
		gemini.Content{Role: "user", Parts: []gemini.Part{
			{InlineData: &gemini.Blob{MimeType: "image/png", Data: "iVBORw0KGgo="}},
			{FileData: &gemini.FileData{MimeType: "application/pdf", FileURI: "https://example.com/a.pdf"}},
		}},
		gemini.Content{Role: "model", Parts: []gemini.Part{
			{FunctionCall: &gemini.FunctionCall{ID: "c1", Name: "lookup", Args: map[string]any{"q": "go"}}},
		}},
		gemini.Content{Role: "user", Parts: []gemini.Part{
			{FunctionResponse: &gemini.FunctionResponse{
				ID:       "c1",
				Name:     "lookup",
				Response: map[string]any{"ok": true},
				Parts: []gemini.FunctionResponsePart{
					{InlineData: &gemini.Blob{MimeType: "image/jpeg", Data: "/9j/"}},
				},
			}},
		}},
	)
	richReq.Tools = []gemini.Tool{{FunctionDeclarations: []gemini.FunctionDeclaration{
		{Name: "lookup", Description: "Look up docs", ParametersJsonSchema: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}},
	}}}

	richCount := translate.EstimateCountTokens(richReq)
	// Two images alone add 2 * 1024 = 2048 tokens on top of text/tools overhead.
	if richCount-baseCount < 2048 {
		t.Fatalf("expected rich request count (%d) to exceed base (%d) by >=2048 image tokens", richCount, baseCount)
	}
}

func TestResolveEffortPrecedenceAndFallbacks(t *testing.T) {
	lowBudget := 1024
	midBudget := 16000
	bigBudget := 32000
	zeroBudget := 0
	dynBudget := -1

	cases := []struct {
		name          string
		urlEffort     string
		cfg           *gemini.ThinkingConfig
		defaultEffort string
		wantEnabled   bool
		wantEffort    string
	}{
		{
			name:          "url overrides thinking level and budget",
			urlEffort:     "none",
			cfg:           &gemini.ThinkingConfig{ThinkingLevel: "HIGH", ThinkingBudget: &bigBudget},
			defaultEffort: "high",
			wantEnabled:   false,
			wantEffort:    "none",
		},
		{
			name:          "thinking level overrides budget",
			cfg:           &gemini.ThinkingConfig{ThinkingLevel: "xhigh", ThinkingBudget: &zeroBudget},
			defaultEffort: "low",
			wantEnabled:   true,
			wantEffort:    "max",
		},
		{
			name:          "zero budget disables thinking",
			cfg:           &gemini.ThinkingConfig{ThinkingBudget: &zeroBudget},
			defaultEffort: "high",
			wantEnabled:   false,
			wantEffort:    "none",
		},
		{
			name:          "small budget maps to low",
			cfg:           &gemini.ThinkingConfig{ThinkingBudget: &lowBudget},
			defaultEffort: "high",
			wantEnabled:   true,
			wantEffort:    "low",
		},
		{
			name:          "medium budget maps to high",
			cfg:           &gemini.ThinkingConfig{ThinkingBudget: &midBudget},
			defaultEffort: "low",
			wantEnabled:   true,
			wantEffort:    "high",
		},
		{
			name:          "large budget maps to max",
			cfg:           &gemini.ThinkingConfig{ThinkingBudget: &bigBudget},
			defaultEffort: "low",
			wantEnabled:   true,
			wantEffort:    "max",
		},
		{
			name:          "negative dynamic budget uses default effort",
			cfg:           &gemini.ThinkingConfig{ThinkingBudget: &dynBudget},
			defaultEffort: "minimal",
			wantEnabled:   true,
			wantEffort:    "low",
		},
		{
			name:        "empty everywhere defaults to high enabled",
			wantEnabled: true,
			wantEffort:  "high",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := translate.ResolveEffort(deepseek.ModelFlash, tc.urlEffort, tc.cfg, tc.defaultEffort)
			if got.ThinkingEnabled != tc.wantEnabled || got.Effort != tc.wantEffort {
				t.Fatalf("ResolveEffort = %+v, want enabled=%v effort=%q", got, tc.wantEnabled, tc.wantEffort)
			}
		})
	}
}

func TestValidationErrorsSamplingStopsAndJSONMode(t *testing.T) {
	targetFlash := translate.WireTarget{WireModel: deepseek.ModelFlash, DefaultEffort: "high", SupportsVision: true}
	targetPro := translate.WireTarget{WireModel: deepseek.ModelV4Pro, DefaultEffort: "high", SupportsVision: false}

	// Empty contents (even with systemInstruction) -> ValidationError.
	_, err := translate.BuildChatRequest(gemini.GenerateContentRequest{
		SystemInstruction: &gemini.Content{Parts: []gemini.Part{{Text: "sys"}}},
	}, targetFlash, "", false, nil, "")
	var verr translate.ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("expected ValidationError for empty contents, got %v", err)
	}

	// Empty base64 inlineData -> ValidationError.
	_, err = translate.BuildChatRequest(gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{InlineData: &gemini.Blob{MimeType: "image/png", Data: "   "}}}}},
	}, targetFlash, "", false, nil, "")
	if !errors.As(err, &verr) {
		t.Fatalf("expected ValidationError for empty inlineData, got %v", err)
	}

	// Oversized >32 MiB inline image -> ValidationError.
	oversizeB64 := base64.StdEncoding.EncodeToString(make([]byte, config.MaxSingleImageBytes+1))
	_, err = translate.BuildChatRequest(gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{InlineData: &gemini.Blob{MimeType: "image/png", Data: oversizeB64}}}}},
	}, targetFlash, "", false, nil, "")
	if !errors.As(err, &verr) {
		t.Fatalf("expected ValidationError for oversized image, got %v", err)
	}

	// Non-thinking mode on v4-pro clamps temp/top_p and drops unsupported image to text note; also checks JSON mode & stops.
	temp := 2.7
	topP := 0.85
	var stops []string
	stops = append(stops, "", strings.Repeat("á", 300)) // 600 bytes UTF-8 -> must truncate <=512 valid UTF-8
	for i := 0; i < 20; i++ {
		stops = append(stops, fmt.Sprintf("STOP_%d", i))
	}
	proReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{
			Role: "user",
			Parts: []gemini.Part{
				{Text: "analyze"},
				{InlineData: &gemini.Blob{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("png"))}},
			},
		}},
		GenerationConfig: &gemini.GenerationConfig{
			Temperature:      &temp,
			TopP:             &topP,
			StopSequences:    stops,
			ResponseMimeType: "application/json",
			ResponseSchema:   map[string]any{"type": "OBJECT", "properties": map[string]any{"ok": map[string]any{"type": "BOOLEAN"}}},
		},
	}
	planPro, err := translate.BuildChatRequest(proReq, targetPro, "none", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest pro non-thinking: %v", err)
	}
	if planPro.Request.Temperature == nil || *planPro.Request.Temperature != 2.0 {
		t.Fatalf("Temperature = %v, want clamped 2.0", planPro.Request.Temperature)
	}
	if planPro.Request.TopP == nil || *planPro.Request.TopP != 0.85 {
		t.Fatalf("TopP = %v, want 0.85", planPro.Request.TopP)
	}
	if planPro.Request.ResponseFormat == nil || planPro.Request.ResponseFormat.Type != "json_object" {
		t.Fatalf("ResponseFormat = %+v, want json_object", planPro.Request.ResponseFormat)
	}
	if sysStr, _ := planPro.Request.Messages[0].Content.(string); !strings.Contains(sysStr, `"type":"boolean"`) {
		t.Fatalf("system prompt missing normalized ResponseSchema JSON instruction: %q", sysStr)
	}
	if userStr, ok := planPro.Request.Messages[1].Content.(string); !ok || !strings.Contains(userStr, "is not supported by deepseek-v4-pro") {
		t.Fatalf("expected non-vision image fallback note for pro model, got %#v", planPro.Request.Messages[1].Content)
	}
	if len(planPro.Request.Stop) != 16 {
		t.Fatalf("Stop len = %d, want capped 16", len(planPro.Request.Stop))
	}
	if len(planPro.Request.Stop[0]) > 512 || !utf8.ValidString(planPro.Request.Stop[0]) {
		t.Fatalf("first stop sequence invalid UTF-8 or >512 bytes: len=%d valid=%v", len(planPro.Request.Stop[0]), utf8.ValidString(planPro.Request.Stop[0]))
	}

	// Thinking mode on flash omits temperature and clamps top_p up to 0.95.
	lowTemp := 0.2
	lowTopP := 0.5
	flashThinkReq := gemini.GenerateContentRequest{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hi"}}}},
		GenerationConfig: &gemini.GenerationConfig{
			Temperature:      &lowTemp,
			TopP:             &lowTopP,
			ResponseMimeType: "application/json", // no schema -> generic JSON instruction
		},
	}
	planThink, err := translate.BuildChatRequest(flashThinkReq, targetFlash, "high", false, nil, "")
	if err != nil {
		t.Fatalf("BuildChatRequest flash thinking: %v", err)
	}
	if planThink.Request.Temperature != nil {
		t.Fatalf("thinking mode must omit temperature, got %v", *planThink.Request.Temperature)
	}
	if planThink.Request.TopP == nil || *planThink.Request.TopP != 0.95 {
		t.Fatalf("flash thinking top_p = %v, want clamped 0.95", planThink.Request.TopP)
	}
	if sysStr, _ := planThink.Request.Messages[0].Content.(string); !strings.Contains(sysStr, "Respond with valid JSON") {
		t.Fatalf("expected fallback JSON instruction, got %q", sysStr)
	}
}

func TestSanitizeMessagesSystemDeferralAndOrphanCleanup(t *testing.T) {
	if got := translate.SanitizeMessages(nil); got != nil {
		t.Fatalf("SanitizeMessages(nil) = %#v, want nil", got)
	}

	in := []deepseek.ChatMessage{
		{Role: "user", Content: "hi"},
		{
			Role: "assistant",
			ToolCalls: []deepseek.ToolCall{
				{ID: "ok", Type: "function", Function: deepseek.ToolCallFunction{Name: "a", Arguments: "{}"}},
				{ID: "lost", Type: "function", Function: deepseek.ToolCallFunction{Name: "b", Arguments: `{"x":1}`}},
			},
		},
		{Role: "system", Content: "mid-stream policy reminder"},
		{Role: "tool", ToolCallID: "ok", Content: "ok-res"},
		{Role: "tool", ToolCallID: "ok", Content: "dup-res"}, // duplicate tool_call_id -> orphan user
	}

	out := translate.SanitizeMessages(in)
	// Expected order: user -> assistant(kept ok, noted lost) -> tool(ok) -> user(orphan dup) -> system(deferred)
	if len(out) != 5 {
		t.Fatalf("len(out) = %d, want 5: %+v", len(out), out)
	}
	if out[1].Role != "assistant" || len(out[1].ToolCalls) != 1 || out[1].ToolCalls[0].ID != "ok" {
		t.Fatalf("assistant calls not filtered properly: %+v", out[1])
	}
	if asstText, _ := out[1].Content.(string); !strings.Contains(asstText, "[Earlier tool call b") {
		t.Fatalf("expected lost tool call annotation on assistant message, got %#v", out[1].Content)
	}
	if out[2].Role != "tool" || out[2].ToolCallID != "ok" {
		t.Fatalf("out[2] = %+v, want matching tool ok", out[2])
	}
	if out[3].Role != "user" {
		t.Fatalf("duplicate tool reply out[3] role = %q, want user", out[3].Role)
	}
	if out[4].Role != "system" {
		t.Fatalf("intervening system message must be deferred after tool block, got out[4]=%+v", out[4])
	}
}

func TestResponseErrorBranchesAndStreamUsageOnLength(t *testing.T) {
	cache := replay.NewCache(16, 1<<20, time.Hour)
	plan := translate.RequestPlan{
		ModelVersion:    "deepseek-flash",
		IncludeThoughts: false, // suppress thoughts from output, yet still store in ReplayCache!
		Names:           translate.NewToolNameMap(nil),
	}

	if _, err := translate.TranslateUnaryResponse(nil, plan, nil, ""); err == nil {
		t.Fatal("expected error for nil unary response")
	}
	if _, err := translate.TranslateUnaryResponse(&deepseek.ChatCompletionResponse{Error: &deepseek.ErrorDetail{Message: "bad"}}, plan, nil, ""); err == nil {
		t.Fatal("expected error when Response.Error set")
	}
	if _, err := translate.TranslateUnaryResponse(&deepseek.ChatCompletionResponse{}, plan, nil, ""); err == nil {
		t.Fatal("expected error on empty Choices")
	}

	hiddenThoughtsResp := &deepseek.ChatCompletionResponse{
		ID: "u1",
		Choices: []deepseek.Choice{{
			Message: deepseek.ResponseMessage{
				Content:          "Final visible answer.",
				ReasoningContent: "Secret chain of thought",
			},
			FinishReason: "content_filter",
		}},
	}
	gemResp, err := translate.TranslateUnaryResponse(hiddenThoughtsResp, plan, cache, "s-hide")
	if err != nil {
		t.Fatalf("TranslateUnaryResponse: %v", err)
	}
	if len(gemResp.Candidates[0].Content.Parts) != 1 || gemResp.Candidates[0].Content.Parts[0].Thought {
		t.Fatalf("IncludeThoughts=false should omit Thought part, got %+v", gemResp.Candidates[0].Content.Parts)
	}
	if gemResp.Candidates[0].FinishReason != "SAFETY" {
		t.Fatalf("content_filter finishReason = %q, want SAFETY", gemResp.Candidates[0].FinishReason)
	}
	if cached, ok := cache.LookupTurn("s-hide", nil, "Final visible answer."); !ok || cached != "Secret chain of thought" {
		t.Fatalf("ReplayCache missing hidden thought: ok=%v got=%q", ok, cached)
	}

	// Upstream 429 on stream -> Abort with 429 RESOURCE_EXHAUSTED before headers are flushed.
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"rate limit hit","type":"rate_limit_error"}}`)
	}))
	defer srv429.Close()

	ds429 := deepseek.NewClient(srv429.URL, config.NewSecretString("sk-1"), time.Second)
	rec429 := httptest.NewRecorder()
	sw429 := gemini.NewStreamWriter(rec429, true)
	err429 := translate.StreamDeepSeekToGemini(context.Background(), ds429, plan, sw429, nil, "")
	if err429 == nil || rec429.Code != http.StatusTooManyRequests || !strings.Contains(rec429.Body.String(), "RESOURCE_EXHAUSTED") {
		t.Fatalf("expected HTTP 429 RESOURCE_EXHAUSTED abort, code=%d err=%v body=%s", rec429.Code, err429, rec429.Body.String())
	}

	// Stream with length finish_reason + separate choices:[] usage chunk + IncludeThoughts=true.
	srvLen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keep-alive\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"s1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think\",\"content\":\"part\"},\"finish_reason\":\"length\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"s1\",\"model\":\"deepseek-flash\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":7,\"total_tokens\":17,\"completion_tokens_details\":{\"reasoning_tokens\":3}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srvLen.Close()

	planThink := plan
	planThink.IncludeThoughts = true
	dsLen := deepseek.NewClient(srvLen.URL, config.NewSecretString("sk-1"), time.Second)
	recLen := httptest.NewRecorder()
	swLen := gemini.NewStreamWriter(recLen, true)
	if err := translate.StreamDeepSeekToGemini(context.Background(), dsLen, planThink, swLen, nil, ""); err != nil {
		t.Fatalf("StreamDeepSeekToGemini length+usage: %v", err)
	}
	bodyLen := recLen.Body.String()
	if !strings.Contains(bodyLen, `"thought":true`) || !strings.Contains(bodyLen, `"finishReason":"MAX_TOKENS"`) || !strings.Contains(bodyLen, `"candidatesTokenCount":4`) {
		t.Fatalf("unexpected stream MAX_TOKENS + trailing usage output: %s", bodyLen)
	}

	// Premature [DONE] without any valid choices -> aborts 502 without fake STOP.
	srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keep-alive\n\ndata: [DONE]\n\n")
	}))
	defer srvEmpty.Close()

	dsEmpty := deepseek.NewClient(srvEmpty.URL, config.NewSecretString("sk-1"), time.Second)
	recEmpty := httptest.NewRecorder()
	swEmpty := gemini.NewStreamWriter(recEmpty, true)
	if err := translate.StreamDeepSeekToGemini(context.Background(), dsEmpty, plan, swEmpty, nil, ""); err == nil {
		t.Fatal("expected error for empty stream without valid completion")
	}
	if recEmpty.Code != http.StatusBadGateway || strings.Contains(recEmpty.Body.String(), `"STOP"`) {
		t.Fatalf("empty stream abort code=%d body=%s", recEmpty.Code, recEmpty.Body.String())
	}
}
