package deepseek_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
)

func TestChatCompletionRequestWireSerialization(t *testing.T) {
	var capturedBody []byte
	var capturedAuth string
	var capturedPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		capturedPath = r.URL.Path
		var err error
		capturedBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp-1","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	emptyRC := ""
	client := deepseek.NewClient(srv.URL, config.NewSecretString("sk-test-secret"), time.Second)
	req := deepseek.ChatCompletionRequest{
		Model: deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{
			{Role: "user", Content: "check screenshot"},
			{
				Role:             "assistant",
				Content:          "",
				ReasoningContent: &emptyRC,
				ToolCalls: []deepseek.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: deepseek.ToolCallFunction{
							Name:      "take_screenshot",
							Arguments: "{}",
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_1",
				Content: []deepseek.ContentPart{
					{Type: "text", Text: "captured"},
					{Type: "image_url", ImageURL: &deepseek.ImageURL{URL: "data:image/png;base64,AAAA", Detail: "auto"}},
				},
			},
			{
				Role:             "assistant",
				Content:          "no thinking replay here",
				ReasoningContent: nil,
			},
		},
		Tools: []deepseek.ToolDefinition{
			{
				Type: "function",
				Function: deepseek.FunctionSpec{
					Name:        "take_screenshot",
					Description: "Take screenshot",
					Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
				},
			},
		},
		ToolChoice:      "auto",
		Thinking:        &deepseek.ThinkingConfig{Type: "enabled"},
		ReasoningEffort: "high",
		MaxTokens:       4096,
		Stream:          true, // CreateChatCompletion must force stream=false and omit stream_options
		StreamOptions:   &deepseek.StreamOptions{IncludeUsage: true},
	}

	if _, err := client.CreateChatCompletion(context.Background(), req); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}

	if capturedPath != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", capturedPath)
	}
	if capturedAuth != "Bearer sk-test-secret" {
		t.Fatalf("Authorization = %q, want Bearer token", capturedAuth)
	}

	raw := string(capturedBody)
	if strings.Contains(raw, "max_completion_tokens") {
		t.Fatalf("request unexpectedly contains max_completion_tokens: %s", raw)
	}
	if strings.Contains(raw, "stream_options") {
		t.Fatalf("non-streaming request must omit stream_options: %s", raw)
	}

	var decoded map[string]any
	if err := json.Unmarshal(capturedBody, &decoded); err != nil {
		t.Fatalf("unmarshal captured request: %v", err)
	}
	if decoded["stream"] != false {
		t.Fatalf("stream = %v, want false", decoded["stream"])
	}
	if decoded["max_tokens"] != float64(4096) {
		t.Fatalf("max_tokens = %v, want 4096", decoded["max_tokens"])
	}

	msgs, ok := decoded["messages"].([]any)
	if !ok || len(msgs) != 4 {
		t.Fatalf("messages = %#v, want 4 elements", decoded["messages"])
	}
	toolAssistant := msgs[1].(map[string]any)
	if c, exists := toolAssistant["content"]; !exists || c != "" {
		t.Fatalf("tool-only assistant message must explicitly serialize content:\"\", got exists=%v val=%#v", exists, c)
	}
	if rc, exists := toolAssistant["reasoning_content"]; !exists || rc != "" {
		t.Fatalf("non-nil empty ReasoningContent must serialize reasoning_content:\"\", got exists=%v val=%#v", exists, rc)
	}
	toolMsg := msgs[2].(map[string]any)
	parts, ok := toolMsg["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("multimodal tool content = %#v, want 2 parts", toolMsg["content"])
	}
	noThinkingAssistant := msgs[3].(map[string]any)
	if _, exists := noThinkingAssistant["reasoning_content"]; exists {
		t.Fatalf("nil ReasoningContent must be omitted from JSON: %#v", noThinkingAssistant)
	}
}

func TestStreamChatCompletionKeepAliveResetsIdleWatchdog(t *testing.T) {
	var capturedStreamOptions bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		if so, ok := decoded["stream_options"].(map[string]any); ok && so["include_usage"] == true {
			capturedStreamOptions = true
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)

		// Three keep-alives spaced 45ms apart exceed an 80ms watchdog unless each resets the timer.
		for i := 0; i < 3; i++ {
			time.Sleep(45 * time.Millisecond)
			_, _ = io.WriteString(w, ": keep-alive\n\n")
			flusher.Flush()
		}

		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"think \"},\"finish_reason\":null}],\"usage\":null}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\",\"tool_calls\":[{\"index\":0,\"id\":\"call_0\",\"type\":\"function\",\"function\":{\"name\":\"fn\",\"arguments\":\"{\\\"k\\\":\"}}]},\"finish_reason\":null}],\"usage\":null}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":null}],\"usage\":null}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"prompt_cache_hit_tokens\":4,\"prompt_cache_miss_tokens\":6,\"prompt_tokens_details\":{\"cached_tokens\":4},\"completion_tokens_details\":{\"reasoning_tokens\":3}}}\n\n")
		flusher.Flush()
		_, _ = io.WriteString(w, "data:[DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString("sk-stream-key"), 80*time.Millisecond)
	var keepAlives int
	var gotDone bool
	var reasoning strings.Builder
	var content strings.Builder
	var args strings.Builder
	var finalFinish string
	var finalUsage *deepseek.Usage

	err := client.StreamChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "hi"}},
	}, func(ev deepseek.StreamEvent) error {
		if ev.KeepAlive {
			keepAlives++
		}
		if ev.Done {
			gotDone = true
		}
		if ev.Chunk != nil && len(ev.Chunk.Choices) > 0 {
			ch := ev.Chunk.Choices[0]
			reasoning.WriteString(ch.Delta.ReasoningContent)
			content.WriteString(ch.Delta.Content)
			for _, tc := range ch.Delta.ToolCalls {
				args.WriteString(tc.Function.Arguments)
			}
			if ch.FinishReason != nil {
				finalFinish = *ch.FinishReason
			}
			if ev.Chunk.Usage != nil {
				finalUsage = ev.Chunk.Usage
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChatCompletion unexpected error: %v", err)
	}
	if !capturedStreamOptions {
		t.Fatal("expected stream_options.include_usage=true to be sent automatically")
	}
	if keepAlives != 3 {
		t.Fatalf("keepAlives = %d, want 3", keepAlives)
	}
	if !gotDone {
		t.Fatal("expected Done event on data:[DONE]")
	}
	if reasoning.String() != "think " || content.String() != "hi" || args.String() != `{"k":1}` {
		t.Fatalf("unexpected streamed fragments: reasoning=%q content=%q args=%q", reasoning.String(), content.String(), args.String())
	}
	if finalFinish != "tool_calls" {
		t.Fatalf("finalFinish = %q, want tool_calls", finalFinish)
	}
	if finalUsage == nil || finalUsage.PromptCacheHitTokens != 4 || finalUsage.CompletionTokensDetails == nil || finalUsage.CompletionTokensDetails.ReasoningTokens != 3 {
		t.Fatalf("unexpected finalUsage: %+v", finalUsage)
	}
}

func TestStreamChatCompletionMidStreamHTTP200ErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"c2\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		// DeepSeek emits HTTP 200 mid-stream error with empty choices and no [DONE]
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"inference timeout\",\"type\":\"server_error\",\"param\":null,\"code\":\"server_error\"},\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1,\"total_tokens\":6}}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString("sk-secret"), time.Second)
	var sawContent string
	var sawErrDetail *deepseek.ErrorDetail
	var sawDone bool

	err := client.StreamChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "hi"}},
	}, func(ev deepseek.StreamEvent) error {
		if ev.Done {
			sawDone = true
		}
		if ev.Chunk != nil {
			if ev.Chunk.Error != nil {
				sawErrDetail = ev.Chunk.Error
			}
			if len(ev.Chunk.Choices) > 0 {
				sawContent += ev.Chunk.Choices[0].Delta.Content
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChatCompletion returned unexpected error: %v", err)
	}
	if sawDone {
		t.Fatal("did not expect Done event when upstream omitted [DONE]")
	}
	if sawContent != "partial" {
		t.Fatalf("sawContent = %q, want partial", sawContent)
	}
	if sawErrDetail == nil || sawErrDetail.Message != "inference timeout" || sawErrDetail.Code != "server_error" {
		t.Fatalf("sawErrDetail = %+v, want inference timeout", sawErrDetail)
	}
}

func TestStreamChatCompletionIdleTimeoutWithoutKeepAlive(t *testing.T) {
	unblock := make(chan struct{})
	defer close(unblock)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"c3\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"start\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		select {
		case <-unblock:
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString("sk-timeout-secret"), 80*time.Millisecond)
	start := time.Now()
	err := client.StreamChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "hang"}},
	}, func(ev deepseek.StreamEvent) error {
		return nil
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected idle timeout error on stalled stream")
	}
	if elapsed > 700*time.Millisecond {
		t.Fatalf("idle timeout took too long: %v", elapsed)
	}
}

func TestCreateChatCompletionAndListModelsRedactsKeyOnError(t *testing.T) {
	const rawSecret = "sk-very-sensitive-key-987654"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"object": "list",
				"data": [
					{
						"id": "deepseek-flash",
						"object": "model",
						"owned_by": "deepseek",
						"name": "DeepSeek-V4.1-Flash",
						"context_window": 1048576,
						"max_output_tokens": 393216,
						"input_modalities": ["text", "image"],
						"effort": {"supported_levels": ["low", "high", "max"], "default_level": "high"}
					}
				]
			}`)
		case "/chat/completions":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "trigger-blank-lines") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, "\n\n\n{\"id\":\"ok-blank\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":\"stop\"}]}")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"bad request echoing key %s","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}`, rawSecret)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString(rawSecret), time.Second)

	models, err := client.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models.Data) != 1 || models.Data[0].ID != "deepseek-flash" ||
		models.Data[0].Name != "DeepSeek-V4.1-Flash" ||
		models.Data[0].ContextWindow != 1048576 ||
		models.Data[0].MaxOutputTokens != 393216 ||
		len(models.Data[0].InputModalities) != 2 ||
		models.Data[0].Effort == nil || models.Data[0].Effort.DefaultLevel != "high" {
		t.Fatalf("unexpected ModelsResponse: %+v", models)
	}

	// Non-streaming leading blank lines must decode cleanly (DeepSeek non-streaming keep-alive behavior).
	respOK, err := client.CreateChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "trigger-blank-lines"}},
	})
	if err != nil {
		t.Fatalf("CreateChatCompletion with leading blank lines: %v", err)
	}
	if respOK.ID != "ok-blank" || len(respOK.Choices) != 1 || respOK.Choices[0].Message.Content != "done" {
		t.Fatalf("unexpected respOK: %+v", respOK)
	}

	// HTTP 400 error must populate UpstreamError and redact rawSecret everywhere.
	_, err = client.CreateChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "fail"}},
	})
	var ue *deepseek.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *deepseek.UpstreamError, got %T (%v)", err, err)
	}
	if ue.StatusCode != http.StatusBadRequest || ue.RetryAfter != "3" || ue.Envelope == nil {
		t.Fatalf("unexpected UpstreamError: %+v", ue)
	}
	if strings.Contains(ue.Error(), rawSecret) || strings.Contains(ue.RawBody, rawSecret) || strings.Contains(ue.Envelope.Error.Message, rawSecret) {
		t.Fatalf("UpstreamError leaked API key: err=%q raw=%q msg=%q", ue.Error(), ue.RawBody, ue.Envelope.Error.Message)
	}
}

func TestDoRawJSONSupportsCustomPathsAndProbes(t *testing.T) {
	const rawSecret = "sk-probe-secret-111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+rawSecret {
			t.Fatalf("missing auth header: %q", r.Header.Get("Authorization"))
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"not found"}}`)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/chat/completions" {
			if r.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", r.Header.Get("Content-Type"))
			}
			body, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"echo":`+string(body)+`}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString(rawSecret), time.Second)
	status, body, err := client.DoRawJSON(context.Background(), http.MethodGet, "/v1/models", nil)
	if err != nil {
		t.Fatalf("DoRawJSON GET /v1/models error: %v", err)
	}
	if status != http.StatusNotFound || !strings.Contains(string(body), "not found") {
		t.Fatalf("DoRawJSON GET /v1/models = (%d, %s)", status, string(body))
	}

	probePayload := []byte(`{"model":"deepseek-flash","max_completion_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	status, body, err = client.DoRawJSON(context.Background(), http.MethodPost, "/chat/completions", probePayload)
	if err != nil {
		t.Fatalf("DoRawJSON POST error: %v", err)
	}
	if status != http.StatusBadRequest || !strings.Contains(string(body), `"max_completion_tokens":16`) {
		t.Fatalf("DoRawJSON POST = (%d, %s)", status, string(body))
	}
}

func TestStreamChatCompletionNonJSON502LargeChunkAndCallbackAbort(t *testing.T) {
	// 1. Non-JSON 502 error response populates UpstreamError with nil Envelope and redacted RawBody.
	const rawSecret = "sk-html-secret-555"
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, "<html>502 Bad Gateway (%s)</html>", rawSecret)
	}))
	defer errSrv.Close()

	errClient := deepseek.NewClient(errSrv.URL, config.NewSecretString(rawSecret), time.Second)
	err := errClient.StreamChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "hi"}},
	}, func(deepseek.StreamEvent) error { return nil })

	var ue *deepseek.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *deepseek.UpstreamError, got %T (%v)", err, err)
	}
	if ue.StatusCode != http.StatusBadGateway || ue.Envelope != nil {
		t.Fatalf("expected nil Envelope on HTML 502, got %+v", ue)
	}
	if strings.Contains(ue.Error(), rawSecret) || strings.Contains(ue.RawBody, rawSecret) {
		t.Fatalf("502 error leaked secret: %q", ue.Error())
	}

	// 2. SSE chunks larger than 64 KiB are scanned cleanly, and callback abort cancels upstream.
	bigText := strings.Repeat("x", 80*1024)
	upstreamCanceled := make(chan struct{})
	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"big\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", bigText)
		flusher.Flush()
		_, _ = io.WriteString(w, "data: {\"id\":\"big\",\"model\":\"deepseek-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"second\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
			close(upstreamCanceled)
		case <-time.After(2 * time.Second):
		}
	}))
	defer streamSrv.Close()

	streamClient := deepseek.NewClient(streamSrv.URL, config.NewSecretString(rawSecret), time.Second)
	sentinel := errors.New("downstream client disconnected")
	var gotFirst string
	err = streamClient.StreamChatCompletion(context.Background(), deepseek.ChatCompletionRequest{
		Model:    deepseek.ModelFlash,
		Messages: []deepseek.ChatMessage{{Role: "user", Content: "hi"}},
	}, func(ev deepseek.StreamEvent) error {
		if ev.Chunk != nil && len(ev.Chunk.Choices) > 0 {
			gotFirst = ev.Chunk.Choices[0].Delta.Content
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected callback sentinel error, got %v", err)
	}
	if gotFirst != bigText {
		t.Fatalf("gotFirst length = %d, want %d", len(gotFirst), len(bigText))
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream handler context was not canceled after callback error")
	}
}

func TestGetBalanceDecodesLiveShape(t *testing.T) {
	const rawSecret = "sk-balance-read-key"
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		if r.ContentLength > 0 {
			t.Errorf("GetBalance must not send a request body, ContentLength=%d", r.ContentLength)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"1.95","granted_balance":"0.00","topped_up_balance":"1.95"},{"currency":"CNY","total_balance":"12.34","granted_balance":"2.00","topped_up_balance":"10.34"}]}`)
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString(rawSecret), time.Second)
	balance, err := client.GetBalance(context.Background())
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/user/balance" {
		t.Fatalf("request = %s %s, want GET /user/balance", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+rawSecret {
		t.Fatalf("Authorization = %q, want Bearer token", gotAuth)
	}
	if balance == nil || !balance.IsAvailable {
		t.Fatalf("balance = %+v, want IsAvailable true", balance)
	}
	if len(balance.BalanceInfos) != 2 {
		t.Fatalf("BalanceInfos len = %d, want 2", len(balance.BalanceInfos))
	}
	usd := balance.BalanceInfos[0]
	if usd.Currency != "USD" || usd.TotalBalance != "1.95" || usd.GrantedBalance != "0.00" || usd.ToppedUpBalance != "1.95" {
		t.Fatalf("USD balance = %+v", usd)
	}
	if cny := balance.BalanceInfos[1]; cny.Currency != "CNY" || cny.TotalBalance != "12.34" {
		t.Fatalf("CNY balance = %+v", cny)
	}
}

func TestGetBalanceEmptyBalanceInfosAndUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_available":false,"balance_infos":[]}`)
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString("sk-empty-balance"), time.Second)
	balance, err := client.GetBalance(context.Background())
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if balance == nil || balance.IsAvailable || len(balance.BalanceInfos) != 0 {
		t.Fatalf("balance = %+v, want unavailable with no balance buckets", balance)
	}
}

func TestGetBalanceUpstreamErrorRedactsKey(t *testing.T) {
	const rawSecret = "sk-balance-error-secret-2468"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			t.Fatalf("path = %q, want /user/balance", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"Authentication Fails, your api key %s is invalid","type":"authentication_error","param":null,"code":"invalid_api_key"}}`, rawSecret)
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString(rawSecret), time.Second)
	balance, err := client.GetBalance(context.Background())
	if err == nil {
		t.Fatalf("expected error on HTTP 401, got balance %+v", balance)
	}
	if balance != nil {
		t.Fatalf("balance = %+v, want nil on error", balance)
	}
	var ue *deepseek.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *deepseek.UpstreamError, got %T (%v)", err, err)
	}
	if ue.StatusCode != http.StatusUnauthorized || ue.Envelope == nil || ue.Envelope.Error.Code != "invalid_api_key" {
		t.Fatalf("unexpected UpstreamError: %+v", ue)
	}
	if strings.Contains(ue.Error(), rawSecret) || strings.Contains(ue.RawBody, rawSecret) ||
		strings.Contains(ue.Envelope.Error.Message, rawSecret) {
		t.Fatalf("GetBalance error leaked the API key: err=%q raw=%q msg=%q", ue.Error(), ue.RawBody, ue.Envelope.Error.Message)
	}
	if !strings.Contains(ue.Error(), "[REDACTED]") {
		t.Fatalf("expected a redaction marker in %q", ue.Error())
	}
}

func TestGetBalanceMalformedJSON(t *testing.T) {
	const rawSecret = "sk-balance-json-secret-1357"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"is_available":true,"balance_infos":`) // truncated
	}))
	defer srv.Close()

	client := deepseek.NewClient(srv.URL, config.NewSecretString(rawSecret), time.Second)
	_, err := client.GetBalance(context.Background())
	if err == nil {
		t.Fatal("expected a decode error for a truncated /user/balance body")
	}
	if !strings.Contains(err.Error(), "/user/balance") {
		t.Fatalf("error should name /user/balance, got: %v", err)
	}
	if strings.Contains(err.Error(), rawSecret) {
		t.Fatalf("decode error leaked the API key: %v", err)
	}
}

func TestBalanceResponseJSONTags(t *testing.T) {
	payload := []byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"1.95","granted_balance":"0.00","topped_up_balance":"1.95"}]}`)
	var decoded deepseek.BalanceResponse
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("unmarshal BalanceResponse: %v", err)
	}
	if !decoded.IsAvailable || len(decoded.BalanceInfos) != 1 {
		t.Fatalf("decoded = %+v", decoded)
	}
	roundTrip, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal BalanceResponse: %v", err)
	}
	for _, want := range []string{`"is_available":true`, `"currency":"USD"`, `"total_balance":"1.95"`, `"granted_balance":"0.00"`, `"topped_up_balance":"1.95"`} {
		if !strings.Contains(string(roundTrip), want) {
			t.Fatalf("marshaled BalanceResponse %s missing %s", roundTrip, want)
		}
	}
}
