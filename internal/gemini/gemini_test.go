package gemini

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePathEscapedAndPrefixRoutes(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		path    string
		wantOK  bool
		wantAct Action
		wantMod string
		wantEff string
		wantRaw string
	}{
		{
			name:    "list models v1beta",
			method:  http.MethodGet,
			path:    "/v1beta/models",
			wantOK:  true,
			wantAct: ActionListModels,
		},
		{
			name:    "list models bare with trailing slash",
			method:  http.MethodGet,
			path:    "/models/",
			wantOK:  true,
			wantAct: ActionListModels,
		},
		{
			name:    "get model url-escaped slash",
			method:  http.MethodGet,
			path:    "/v1beta/models/byom%2Fdeepseek-flash-high",
			wantOK:  true,
			wantAct: ActionGetModel,
			wantMod: "byom/deepseek-flash-high",
			wantRaw: "byom/deepseek-flash-high",
		},
		{
			name:    "prefixed streamGenerateContent with effort",
			method:  http.MethodPost,
			path:    "/models/p/v1beta/models/deepseek-flash@xhigh:streamGenerateContent",
			wantOK:  true,
			wantAct: ActionStreamGenerateContent,
			wantMod: "deepseek-flash",
			wantEff: "xhigh",
			wantRaw: "deepseek-flash@xhigh",
		},
		{
			name:    "byom slash path without escaping",
			method:  http.MethodPost,
			path:    "/v1beta/models/byom/deepseek-flash-high:generateContent",
			wantOK:  true,
			wantAct: ActionGenerateContent,
			wantMod: "byom/deepseek-flash-high",
			wantRaw: "byom/deepseek-flash-high",
		},
		{
			name:    "countTokens v1",
			method:  http.MethodPost,
			path:    "/v1/models/deepseek-flash:countTokens",
			wantOK:  true,
			wantAct: ActionCountTokens,
			wantMod: "deepseek-flash",
			wantRaw: "deepseek-flash",
		},
		{
			name:   "malformed empty model on action",
			method: http.MethodPost,
			path:   "/v1beta/models/:generateContent",
			wantOK: false,
		},
		{
			name:   "wrong HTTP method for generateContent",
			method: http.MethodGet,
			path:   "/v1beta/models/deepseek-flash:generateContent",
			wantOK: false,
		},
		{
			name:   "unknown action",
			method: http.MethodPost,
			path:   "/v1beta/models/deepseek-flash:embedContent",
			wantOK: false,
		},
		{
			name:    "get model strips duplicated models prefix",
			method:  http.MethodGet,
			path:    "/v1beta/models/models/deepseek-flash",
			wantOK:  true,
			wantAct: ActionGetModel,
			wantMod: "deepseek-flash",
			wantRaw: "deepseek-flash",
		},
		{
			name:   "prefixed empty model rejected",
			method: http.MethodPost,
			path:   "/models/p/v1beta/models/:generateContent",
			wantOK: false,
		},
		{
			name:   "malformed empty model on GET model",
			method: http.MethodGet,
			path:   "/v1beta/models/@high",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParsePath(tc.method, tc.path)
			if ok != tc.wantOK {
				t.Fatalf("ParsePath(%s, %q) ok=%v, want %v (got=%+v)", tc.method, tc.path, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Action != tc.wantAct || got.Model != tc.wantMod || got.Effort != tc.wantEff || got.RawModel != tc.wantRaw {
				t.Fatalf("ParsePath(%s, %q) = %+v, want action=%q model=%q effort=%q raw=%q",
					tc.method, tc.path, got, tc.wantAct, tc.wantMod, tc.wantEff, tc.wantRaw)
			}
		})
	}
}

func TestTypesMarshalArgsNeverNullAndTolerateSnakeCaseAndProtoSchema(t *testing.T) {
	fc := FunctionCall{ID: "call_1", Name: "get_weather", Args: nil}
	b, err := json.Marshal(fc)
	if err != nil {
		t.Fatalf("Marshal FunctionCall: %v", err)
	}
	if !strings.Contains(string(b), `"args":{}`) || strings.Contains(string(b), `"args":null`) {
		t.Fatalf("FunctionCall marshaled unexpected args: %s", b)
	}

	rawReq := `{
		"system_instruction": {"parts": [{"text": "be concise"}]},
		"contents": [
			{"role": "model", "parts": [
				{"function_call": {"name": "read", "args": {"path": "a"}}, "thought_signature": "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="}
			]},
			{"role": "user", "parts": [
				{"inline_data": {"mime_type": "image/png", "data": "AQID"}},
				{"function_response": {"name": "read", "response": {"output": "ok"}, "parts": [{"inline_data": {"mime_type": "image/png", "data": "BAUG"}}, {"file_data": {"mime_type": "image/jpeg", "file_uri": "https://example.com/a.jpg"}}]}}
			]}
		],
		"generation_config": {
			"max_output_tokens": 2048,
			"response_mime_type": "application/json",
			"_responseJsonSchema": {"type": "object", "properties": {"ok": {"type": "boolean"}}},
			"thinking_config": {"include_thoughts": true, "thinking_level": "HIGH"}
		},
		"tool_config": {"function_calling_config": {"mode": "ANY", "allowed_function_names": ["read"]}}
	}`

	var req GenerateContentRequest
	if err := json.Unmarshal([]byte(rawReq), &req); err != nil {
		t.Fatalf("Unmarshal snake_case GenerateContentRequest: %v", err)
	}
	if req.SystemInstruction == nil || len(req.SystemInstruction.Parts) != 1 || req.SystemInstruction.Parts[0].Text != "be concise" {
		t.Fatalf("SystemInstruction not parsed: %+v", req.SystemInstruction)
	}
	if req.Contents[0].Parts[0].FunctionCall == nil || req.Contents[0].Parts[0].ThoughtSignature != PlaceholderThoughtSignature {
		t.Fatalf("FunctionCall/ThoughtSignature mismatch: %+v", req.Contents[0].Parts[0])
	}
	if req.Contents[1].Parts[0].InlineData == nil || req.Contents[1].Parts[0].InlineData.MimeType != "image/png" {
		t.Fatalf("InlineData not parsed: %+v", req.Contents[1].Parts[0])
	}
	fr := req.Contents[1].Parts[1].FunctionResponse
	if fr == nil || len(fr.Parts) != 2 || fr.Parts[0].InlineData == nil || fr.Parts[1].FileData == nil || fr.Parts[1].FileData.FileURI != "https://example.com/a.jpg" {
		t.Fatalf("FunctionResponse.Parts not parsed: %+v", fr)
	}
	if req.GenerationConfig == nil || req.GenerationConfig.ResponseJsonSchema["type"] != "object" {
		t.Fatalf("_responseJsonSchema not parsed: %+v", req.GenerationConfig)
	}
	if req.GenerationConfig.ThinkingConfig == nil || req.GenerationConfig.ThinkingConfig.ThinkingLevel != "HIGH" {
		t.Fatalf("ThinkingConfig not parsed: %+v", req.GenerationConfig.ThinkingConfig)
	}
	if req.ToolConfig == nil || req.ToolConfig.FunctionCallingConfig == nil || req.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
		t.Fatalf("ToolConfig not parsed: %+v", req.ToolConfig)
	}
}

func TestStreamWriterSSEOmitsDoneSentinel(t *testing.T) {
	reqSSEQuery := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:streamGenerateContent?alt=sse", nil)
	reqSSEAccept := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:streamGenerateContent", nil)
	reqSSEAccept.Header.Set("Accept", "application/json, text/event-stream")
	reqPlain := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:streamGenerateContent", nil)
	if !IsSSE(reqSSEQuery) || !IsSSE(reqSSEAccept) || IsSSE(reqPlain) || IsSSE(nil) {
		t.Fatalf("IsSSE mismatch: query=%v accept=%v plain=%v nil=%v",
			IsSSE(reqSSEQuery), IsSSE(reqSSEAccept), IsSSE(reqPlain), IsSSE(nil))
	}

	// Pre-header abort returns HTTP error status + JSON envelope.
	recPre := httptest.NewRecorder()
	swPre := NewStreamWriter(recPre, true)
	if swPre.HeadersCommitted() {
		t.Fatal("expected HeadersCommitted false before WriteChunk")
	}
	swPre.Abort(http.StatusTooManyRequests, "", "rate limited")
	if recPre.Code != http.StatusTooManyRequests {
		t.Fatalf("pre-header Abort status = %d, want 429", recPre.Code)
	}
	var errResp APIError
	if err := json.Unmarshal(recPre.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode pre-header Abort JSON: %v", err)
	}
	if errResp.Error.Status != "RESOURCE_EXHAUSTED" || errResp.Error.Code != 429 {
		t.Fatalf("unexpected ErrorBody: %+v", errResp.Error)
	}

	// Normal SSE streaming + post-header Abort.
	rec := httptest.NewRecorder()
	sw := NewStreamWriter(rec, true)
	if err := sw.WriteChunk(GenerateContentResponse{
		Candidates: []Candidate{{Index: 0, Content: &Content{Role: "model", Parts: []Part{{Text: "hi"}}}}},
	}); err != nil {
		t.Fatalf("WriteChunk: %v", err)
	}
	if !sw.HeadersCommitted() {
		t.Fatal("expected HeadersCommitted true after WriteChunk")
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	body := rec.Body.String()
	if strings.Contains(body, "[DONE]") {
		t.Fatalf("Gemini SSE must never emit [DONE], got: %s", body)
	}
	if !strings.HasPrefix(body, "data: {") || !strings.HasSuffix(body, "\n\n") {
		t.Fatalf("unexpected SSE framing: %q", body)
	}

	recErr := httptest.NewRecorder()
	swErr := NewStreamWriter(recErr, true)
	_ = swErr.WriteChunk(GenerateContentResponse{ModelVersion: "deepseek-flash"})
	swErr.Abort(http.StatusBadGateway, "UNAVAILABLE", "upstream interrupted")
	if !strings.Contains(recErr.Body.String(), `"status":"UNAVAILABLE"`) {
		t.Fatalf("post-header SSE Abort missing error JSON: %s", recErr.Body.String())
	}
}

func TestStreamWriterAltNotSSEAbortOmitsClosingBracket(t *testing.T) {
	// 1) Normal alt!=sse closes valid JSON array.
	recOK := httptest.NewRecorder()
	swOK := NewStreamWriter(recOK, false)
	_ = swOK.WriteChunk(GenerateContentResponse{ResponseID: "1"})
	_ = swOK.WriteChunk(GenerateContentResponse{ResponseID: "2"})
	_ = swOK.Close()
	var decoded []GenerateContentResponse
	if err := json.Unmarshal(recOK.Body.Bytes(), &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("expected valid JSON array of 2 responses, err=%v body=%s", err, recOK.Body.String())
	}

	// 2) ResponseRecorder Abort panics with http.ErrAbortHandler and omits closing ']'.
	rec := httptest.NewRecorder()
	sw := NewStreamWriter(rec, false)
	if err := sw.WriteChunk(GenerateContentResponse{ResponseID: "1"}); err != nil {
		t.Fatalf("WriteChunk: %v", err)
	}
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		sw.Abort(http.StatusBadGateway, "UNAVAILABLE", "upstream cut")
	}()
	if panicked != http.ErrAbortHandler {
		t.Fatalf("expected panic(http.ErrAbortHandler), got %v", panicked)
	}
	if strings.Contains(rec.Body.String(), "]") {
		t.Fatalf("aborted alt!=sse JSON array must omit closing ']', got: %s", rec.Body.String())
	}

	// 3) Real HTTP server + http.Client must reject the aborted JSON array stream.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := NewStreamWriter(w, IsSSE(r))
		_ = s.WriteChunk(GenerateContentResponse{ResponseID: "1"})
		s.Abort(http.StatusBadGateway, "UNAVAILABLE", "mid-stream fail")
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1beta/models/deepseek-flash:streamGenerateContent")
	if err != nil {
		return // connection abort during read/headers is also acceptable failure
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(resp.Body)
	if readErr == nil {
		var arr []GenerateContentResponse
		if jsonErr := json.Unmarshal(raw, &arr); jsonErr == nil {
			t.Fatalf("expected JSON decoder failure on aborted alt!=sse array, decoded %+v from %s", arr, raw)
		}
	}
}
