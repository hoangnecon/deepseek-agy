package server_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoangnecon/deepseek-agy/internal/config"
	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/passthrough"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
	"github.com/hoangnecon/deepseek-agy/internal/server"
	"github.com/hoangnecon/deepseek-agy/internal/tlsdual"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func testBaseConfig(dsURL, gemURL, aiURL string, ccURLs []string) config.Config {
	return config.Config{
		Host:            config.DefaultHost,
		Port:            config.DefaultPort,
		DeepSeekAPIKey:  config.NewSecretString("sk-test-secret"),
		DeepSeekBaseURL: dsURL,
		GeminiBaseURL:   gemURL,
		AICodeBaseURL:   aiURL,
		CloudCodeURLs:   ccURLs,
		IdleWatchdog:    5 * time.Second,
	}
}

func TestHealthzReturnsServiceIdentityAndCABundle(t *testing.T) {
	certs := tlsdual.CertPaths{CABundle: "/tmp/test-ca-bundle.pem"}
	srv := server.New(testBaseConfig("", "", "", nil), certs, nil, nil, nil)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", rec.Code)
	}
	var payload struct {
		OK       bool   `json:"ok"`
		Service  string `json:"service"`
		CABundle string `json:"caBundle"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /healthz: %v", err)
	}
	if !payload.OK || payload.Service != "deepseek-agy" || payload.CABundle != certs.CABundle {
		t.Fatalf("unexpected /healthz payload: %+v", payload)
	}
}

func TestResolveModelTargetAllowlistAndFlags(t *testing.T) {
	tests := []struct {
		raw       string
		enablePro bool
		noFast    bool
		wantModel string
		wantEff   string
		wantVis   bool
		wantDis   bool
		wantKnown bool
	}{
		{"deepseek-flash", false, false, "deepseek-flash", "high", true, false, true},
		{"models/byom/deepseek-flash", false, false, "deepseek-flash", "high", true, false, true},
		{"byom/deepseek-flash-low", false, false, "deepseek-flash", "low", true, false, true},
		{"byom/deepseek-flash-high", false, false, "deepseek-flash", "high", true, false, true},
		{"byom/deepseek-flash-xhigh", false, false, "deepseek-flash", "max", true, false, true},
		{"byom/deepseek-flash-fast", false, false, "deepseek-flash", "none", true, false, true},
		{"byom/deepseek-flash-fast", false, true, "deepseek-flash", "none", true, true, true},
		{"deepseek-v4-pro", false, false, "deepseek-v4-pro", "high", false, true, true},
		{"deepseek-v4-pro", true, false, "deepseek-v4-pro", "high", false, false, true},
		{"byom/deepseek-v4-pro-low", true, false, "deepseek-v4-pro", "low", false, false, true},
		{"byom/deepseek-v4-pro-high", true, false, "deepseek-v4-pro", "high", false, false, true},
		{"byom/deepseek-v4-pro-xhigh", true, false, "deepseek-v4-pro", "max", false, false, true},
		{"byom/deepseek-v4-pro-fast", true, false, "deepseek-v4-pro", "none", false, false, true},
		{"byom/deepseek-v4-pro-fast", true, true, "deepseek-v4-pro", "none", false, true, true},
		{"gemini-2.5-pro", true, false, "", "", false, false, false},
	}

	for _, tc := range tests {
		target, disabled, known := server.ResolveModelTarget(tc.raw, tc.enablePro, tc.noFast)
		if known != tc.wantKnown || disabled != tc.wantDis {
			t.Errorf("ResolveModelTarget(%q, pro=%v, noFast=%v) -> (disabled=%v, known=%v), want (disabled=%v, known=%v)",
				tc.raw, tc.enablePro, tc.noFast, disabled, known, tc.wantDis, tc.wantKnown)
			continue
		}
		if known && (target.WireModel != tc.wantModel || target.DefaultEffort != tc.wantEff || target.SupportsVision != tc.wantVis) {
			t.Errorf("ResolveModelTarget(%q) target = %+v, want (%s, %s, vis=%v)",
				tc.raw, target, tc.wantModel, tc.wantEff, tc.wantVis)
		}
	}
}

func TestRealGeminiAPIKeyRoutesDeepSeekAndPassthroughCorrectly(t *testing.T) {
	var dsCalls, gemCalls atomic.Int32

	dsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dsCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ds-1","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"from-deepseek"},"finish_reason":"stop"}]}`))
	}))
	defer dsUpstream.Close()

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"native-gemini-gzip"}]}}]}`))
	_ = gz.Close()
	rawGzip := gzBuf.Bytes()
	wantGzipHash := sha256Hex(rawGzip)

	gemUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gemCalls.Add(1)
		switch r.URL.Path {
		case "/v1beta/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"}]}`))
		case "/v1beta/models/gemini-2.5-pro":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"models/gemini-2.5-pro","displayName":"Gemini 2.5 Pro"}`))
		case "/v1beta/models/gemini-2.5-pro:generateContent":
			if r.Header.Get("x-goog-api-key") != "AIzaRealUserKey" {
				t.Errorf("missing real key on passthrough: %q", r.Header.Get("x-goog-api-key"))
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(rawGzip)
		default:
			t.Errorf("unexpected Google Gemini upstream path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gemUpstream.Close()

	cfg := testBaseConfig(dsUpstream.URL, gemUpstream.URL, "", nil)
	dsClient := deepseek.NewClient(dsUpstream.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	srv := server.New(cfg, tlsdual.CertPaths{}, dsClient, nil, nil)
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	// 1. Real key + deepseek-flash@high -> routes to DeepSeek (Google untouched).
	reqDS, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/deepseek-flash@high:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	reqDS.Header.Set("x-goog-api-key", "AIzaRealUserKey")
	reqDS.Header.Set("Content-Type", "application/json")
	respDS, err := client.Do(reqDS)
	if err != nil {
		t.Fatalf("deepseek request: %v", err)
	}
	bodyDS, _ := io.ReadAll(respDS.Body)
	respDS.Body.Close()
	if respDS.StatusCode != http.StatusOK || !strings.Contains(string(bodyDS), "from-deepseek") {
		t.Fatalf("expected DeepSeek response, got %d %s", respDS.StatusCode, bodyDS)
	}
	if gemCalls.Load() != 0 || dsCalls.Load() != 1 {
		t.Fatalf("unexpected call counts after deepseek: ds=%d gem=%d", dsCalls.Load(), gemCalls.Load())
	}

	// 2. Real key + gemini-2.5-pro -> byte-for-byte passthrough to Google.
	reqGem, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	reqGem.Header.Set("x-goog-api-key", "AIzaRealUserKey")
	reqGem.Header.Set("Accept-Encoding", "gzip")
	respGem, err := client.Do(reqGem)
	if err != nil {
		t.Fatalf("gemini passthrough: %v", err)
	}
	bodyGem, _ := io.ReadAll(respGem.Body)
	respGem.Body.Close()
	if respGem.StatusCode != http.StatusOK || respGem.Header.Get("Content-Encoding") != "gzip" || sha256Hex(bodyGem) != wantGzipHash {
		t.Fatalf("expected byte-for-byte gzip passthrough; status=%d ce=%q hash=%s want=%s", respGem.StatusCode, respGem.Header.Get("Content-Encoding"), sha256Hex(bodyGem), wantGzipHash)
	}

	// 3. Real key + GET /v1beta/models -> passthrough to Google.
	reqListReal, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1beta/models?key=AIzaRealQueryKey", nil)
	respListReal, err := client.Do(reqListReal)
	if err != nil {
		t.Fatalf("GET /v1beta/models real key: %v", err)
	}
	listRealBody, _ := io.ReadAll(respListReal.Body)
	respListReal.Body.Close()
	if !strings.Contains(string(listRealBody), "models/gemini-2.5-pro") {
		t.Fatalf("expected passthrough list models, got %s", listRealBody)
	}

	// 4. Placeholder key + GET /v1beta/models and GET /v1beta/models/{model} -> synthetic DeepSeek list/model.
	reqListLocal, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1beta/models", nil)
	reqListLocal.Header.Set("x-goog-api-key", config.PlaceholderGeminiAPIKey)
	respListLocal, err := client.Do(reqListLocal)
	if err != nil {
		t.Fatalf("GET /v1beta/models local key: %v", err)
	}
	var listResp gemini.ListModelsResponse
	if err := json.NewDecoder(respListLocal.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode synthetic list: %v", err)
	}
	respListLocal.Body.Close()
	if len(listResp.Models) != 1 || listResp.Models[0].Name != "models/deepseek-flash" || listResp.Models[0].InputTokenLimit != 1048576 || listResp.Models[0].OutputTokenLimit != 393216 {
		t.Fatalf("unexpected synthetic list models: %+v", listResp)
	}

	reqGetLocal, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1beta/models/byom%2Fdeepseek-flash-high", nil)
	reqGetLocal.Header.Set("Authorization", "Bearer "+config.PlaceholderGeminiAPIKey)
	respGetLocal, err := client.Do(reqGetLocal)
	if err != nil {
		t.Fatalf("GET /v1beta/models/{model}: %v", err)
	}
	var gotModel gemini.Model
	if err := json.NewDecoder(respGetLocal.Body).Decode(&gotModel); err != nil {
		t.Fatalf("decode synthetic getModel: %v", err)
	}
	respGetLocal.Body.Close()
	if gotModel.BaseModelID != "deepseek-flash" || gotModel.InputTokenLimit != 1048576 || gotModel.OutputTokenLimit != 393216 || !gotModel.Thinking {
		t.Fatalf("unexpected synthetic getModel: %+v", gotModel)
	}

	// 5. Placeholder key + gemini-2.5-pro -> 404 NOT_FOUND (must NOT hit DeepSeek or Google).
	gemBefore := gemCalls.Load()
	dsBefore := dsCalls.Load()
	reqPlaceholderGem, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	reqPlaceholderGem.Header.Set("x-goog-api-key", config.PlaceholderGeminiAPIKey)
	respPlaceholderGem, err := client.Do(reqPlaceholderGem)
	if err != nil {
		t.Fatalf("placeholder gemini request: %v", err)
	}
	respPlaceholderGem.Body.Close()
	if respPlaceholderGem.StatusCode != http.StatusNotFound {
		t.Fatalf("placeholder + gemini-2.5-pro status = %d, want 404", respPlaceholderGem.StatusCode)
	}
	if gemCalls.Load() != gemBefore || dsCalls.Load() != dsBefore {
		t.Fatalf("placeholder + gemini-2.5-pro must not hit any upstream")
	}
}

func TestDisabledProModelReturns404EvenWithRealKey(t *testing.T) {
	var dsCalls, gemCalls atomic.Int32
	dsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dsCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer dsUpstream.Close()
	gemUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gemCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer gemUpstream.Close()

	cfg := testBaseConfig(dsUpstream.URL, gemUpstream.URL, "", nil)
	cfg.EnablePro = false
	cfg.NoFast = true
	dsClient := deepseek.NewClient(dsUpstream.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	srv := server.New(cfg, tlsdual.CertPaths{}, dsClient, nil, nil)
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1beta/models/deepseek-v4-pro:generateContent"},
		{http.MethodPost, "/v1beta/models/byom%2Fdeepseek-v4-pro-high:streamGenerateContent"},
		{http.MethodGet, "/v1beta/models/deepseek-v4-pro"},
		{http.MethodPost, "/v1beta/models/byom%2Fdeepseek-flash-fast:generateContent"},
		{http.MethodGet, "/v1beta/models/byom%2Fdeepseek-flash-fast"},
	} {
		var body io.Reader
		if tc.method == http.MethodPost {
			body = strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		}
		req, _ := http.NewRequest(tc.method, gw.URL+tc.path, body)
		req.Header.Set("x-goog-api-key", "AIzaRealUserKey")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		var errEnv gemini.APIError
		_ = json.NewDecoder(resp.Body).Decode(&errEnv)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || errEnv.Error.Status != "NOT_FOUND" {
			t.Fatalf("%s %s status=%d err=%+v, want 404 NOT_FOUND", tc.method, tc.path, resp.StatusCode, errEnv)
		}
	}
	if dsCalls.Load() != 0 || gemCalls.Load() != 0 {
		t.Fatalf("disabled model leaked upstream: ds=%d gem=%d", dsCalls.Load(), gemCalls.Load())
	}
}

func TestDeepSeekRouteEnforces48MiBMaxBytesReader(t *testing.T) {
	var dsCalls atomic.Int32
	dsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dsCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer dsUpstream.Close()

	cfg := testBaseConfig(dsUpstream.URL, "", "", nil)
	dsClient := deepseek.NewClient(dsUpstream.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	srv := server.New(cfg, tlsdual.CertPaths{}, dsClient, nil, nil)
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	oversize := make([]byte, config.MaxDeepSeekBodyBytes+1024)
	for i := range oversize {
		oversize[i] = 'a'
	}
	// Test both known Content-Length and chunked (ContentLength = -1).
	for _, chunked := range []bool{false, true} {
		var body io.Reader = bytes.NewReader(oversize)
		if chunked {
			body = io.NopCloser(bytes.NewReader(oversize))
		}
		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/deepseek-flash:generateContent", body)
		if chunked {
			req.ContentLength = -1
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("oversize request (chunked=%v): %v", chunked, err)
		}
		var errEnv gemini.APIError
		_ = json.NewDecoder(resp.Body).Decode(&errEnv)
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge || errEnv.Error.Status != "INVALID_ARGUMENT" {
			t.Fatalf("chunked=%v status=%d err=%+v, want 413 INVALID_ARGUMENT", chunked, resp.StatusCode, errEnv)
		}
	}
	if dsCalls.Load() != 0 {
		t.Fatalf("oversized request reached DeepSeek upstream")
	}
}

func TestDeepSeekCountTokensAndUnaryHTTP200ErrorEnvelope(t *testing.T) {
	dsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"err-1","choices":[],"error":{"message":"backend overload","type":"server_error"}}`))
	}))
	defer dsUpstream.Close()

	cfg := testBaseConfig(dsUpstream.URL, "", "", nil)
	dsClient := deepseek.NewClient(dsUpstream.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	srv := server.New(cfg, tlsdual.CertPaths{}, dsClient, nil, nil)

	// 1. :countTokens using generateContentRequest envelope runs locally.
	recCT := httptest.NewRecorder()
	reqCT := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:countTokens", strings.NewReader(`{"generateContentRequest":{"contents":[{"role":"user","parts":[{"text":"hello world token count"}]}]}}`))
	srv.Handler().ServeHTTP(recCT, reqCT)
	if recCT.Code != http.StatusOK {
		t.Fatalf(":countTokens status = %d, want 200", recCT.Code)
	}
	var ct gemini.CountTokensResponse
	if err := json.Unmarshal(recCT.Body.Bytes(), &ct); err != nil || ct.TotalTokens <= 0 {
		t.Fatalf("unexpected :countTokens response: %+v err=%v", ct, err)
	}

	// 2. Unary HTTP 200 with error/empty choices maps to 502 UNAVAILABLE (never fake 200 STOP).
	recUnary := httptest.NewRecorder()
	reqUnary := httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	srv.Handler().ServeHTTP(recUnary, reqUnary)
	if recUnary.Code != http.StatusBadGateway {
		t.Fatalf("unary error status = %d, want 502 (%s)", recUnary.Code, recUnary.Body.String())
	}
	var errEnv gemini.APIError
	_ = json.Unmarshal(recUnary.Body.Bytes(), &errEnv)
	if errEnv.Error.Status != "UNAVAILABLE" {
		t.Fatalf("expected UNAVAILABLE status, got %+v", errEnv)
	}
}

func TestEndToEndCloudCodeCatalogAndStreamingGeminiSSEAndArrayFallback(t *testing.T) {
	// 1. Mock CloudCode upstream (handles catalog, experiments without orchestrator, native gzip passthrough, and h2 gRPC).
	nativeReqBytes := []byte("  { \"native\": \"cloudcode\" , \"thoughtSignature\": \"native_google_sig\" }\n")
	wantNativeReqHash := sha256Hex(nativeReqBytes)

	var gzNativeResp bytes.Buffer
	gzN := gzip.NewWriter(&gzNativeResp)
	_, _ = gzN.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"native-cc","thoughtSignature":"orig-cc-sig"}]}}]}`))
	_ = gzN.Close()
	rawNativeCCResp := gzNativeResp.Bytes()
	wantNativeCCRespHash := sha256Hex(rawNativeCCResp)

	var gzUnmodExp bytes.Buffer
	gzExp := gzip.NewWriter(&gzUnmodExp)
	_, _ = gzExp.Write([]byte(`{"experimentIds":[1],"flags":[{"name":"unrelated","boolValue":true}]}`))
	_ = gzExp.Close()
	rawUnmodExp := gzUnmodExp.Bytes()
	wantUnmodExpHash := sha256Hex(rawUnmodExp)

	mockCC := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:fetchAvailableModels":
			var gzCat bytes.Buffer
			gz := gzip.NewWriter(&gzCat)
			_, _ = gz.Write([]byte(`{
				"models": {"gemini-4-neon-high": {"model": "MODEL_PLACEHOLDER_M1"}},
				"groupedModels": {"gemini-4-neon": {"displayName": "Gemini 4 Neon"}},
				"agentModelSorts": [{"displayName": "Recommended", "groups": [{"displayName": "Models", "modelIds": ["gemini-4-neon-high"]}]}]
			}`))
			_ = gz.Close()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzCat.Bytes())
		case "/v1internal:listExperiments":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(rawUnmodExp)
		case "/v1internal:streamGenerateContent":
			got, _ := io.ReadAll(r.Body)
			if sha256Hex(got) != wantNativeReqHash {
				t.Errorf("native CloudCode request SHA-256 mismatch")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(rawNativeCCResp)
		case "/google.internal.cloud.code.v1internal.VoiceService/StreamVoice":
			if r.ProtoMajor != 2 {
				t.Errorf("gRPC upstream expected HTTP/2, got %s", r.Proto)
			}
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Add("Trailer", "Grpc-Status")
			w.Header().Add("Trailer", "Grpc-Message")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			buf := make([]byte, 32)
			n, _ := r.Body.Read(buf)
			_, _ = w.Write([]byte("echo:" + string(buf[:n])))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			rest, _ := io.ReadAll(r.Body)
			_, _ = w.Write([]byte("+" + string(rest)))
			w.Header().Set("Grpc-Status", "0")
			w.Header().Set("Grpc-Message", "ok")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	mockCC.EnableHTTP2 = true
	mockCC.StartTLS()
	defer mockCC.Close()

	// 2. Mock AICode upstream (fetchConfig with existing orchestrator-model-roles + native passthrough).
	mockAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1alpha:fetchConfig":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"experimentConfig":{"experimentFlags":[{"name":"orchestrator-model-roles","stringValue":"{\"orchestrators\":[\"gemini-4-neon\"],\"executors\":[\"gemini-4-hydrogen\"]}"}]}}`))
		case "/v1alpha:generateContent":
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockAI.Close()

	// 3. Mock DeepSeek streaming upstream (SSE + mid-stream error mode).
	var failMidStream atomic.Bool
	mockDS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(": keep-alive\n\n"))
		_, _ = w.Write([]byte(`data: {"id":"ds-stream","choices":[{"index":0,"delta":{"reasoning_content":"pondering"}}]}` + "\n\n"))
		fl.Flush()
		if failMidStream.Load() {
			_, _ = w.Write([]byte(`data: {"id":"ds-stream","choices":[],"error":{"message":"upstream interrupted","type":"server_error"}}` + "\n\n"))
			fl.Flush()
			return
		}
		_, _ = w.Write([]byte(`data: {"id":"ds-stream","choices":[{"index":0,"delta":{"content":"answer"}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"id":"ds-stream","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"completion_tokens_details":{"reasoning_tokens":2}}}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	defer mockDS.Close()

	// Wire dual HTTP+TLS server using tlsdual + NewHTTPServer(tlsCfg).
	tmp := t.TempDir()
	sysCA := filepath.Join(tmp, "sys.pem")
	_ = os.WriteFile(sysCA, []byte(""), 0o644)
	t.Setenv("SSL_CERT_FILE", sysCA)

	certs, tlsCfg, err := tlsdual.EnsureLocalCerts(filepath.Join(tmp, "certs"))
	if err != nil {
		t.Fatalf("EnsureLocalCerts: %v", err)
	}

	proxyTr := passthrough.NewDefaultTransport()
	if ccTr, ok := mockCC.Client().Transport.(*http.Transport); ok {
		proxyTr.TLSClientConfig = ccTr.TLSClientConfig.Clone()
	}
	proxy := passthrough.NewProxy(&http.Client{Timeout: 0, Transport: proxyTr})

	cfg := testBaseConfig(mockDS.URL, "", mockAI.URL, []string{mockCC.URL})
	dsClient := deepseek.NewClient(mockDS.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	cache := replay.NewCache(0, 0, 0)
	srv := server.New(cfg, certs, dsClient, cache, proxy)

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dualLn := tlsdual.WrapDualListener(rawLn, tlsCfg)
	httpSrv := srv.NewHTTPServer(tlsCfg)
	go func() { _ = httpSrv.Serve(dualLn) }()
	defer httpSrv.Close()

	addr := rawLn.Addr().String()
	plainClient := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	// A. Catalog injection via /v1internal:fetchAvailableModels.
	respCat, err := plainClient.Post("http://"+addr+"/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("fetchAvailableModels: %v", err)
	}
	var catDoc map[string]any
	_ = json.NewDecoder(respCat.Body).Decode(&catDoc)
	respCat.Body.Close()
	catModels := catDoc["models"].(map[string]any)
	if _, ok := catModels["byom/deepseek-flash-high"]; !ok {
		t.Fatalf("missing injected byom/deepseek-flash-high in catalog")
	}
	if _, ok := catModels["gemini-pro-orchestrator"]; ok {
		t.Fatalf("must NEVER inject gemini-pro-orchestrator")
	}

	// B. listExperiments without orchestrator-model-roles -> exact raw compressed gzip bytes preserved.
	respExp, err := plainClient.Post("http://"+addr+"/v1internal:listExperiments", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("listExperiments: %v", err)
	}
	gotExpRaw, _ := io.ReadAll(respExp.Body)
	respExp.Body.Close()
	if respExp.Header.Get("Content-Encoding") != "gzip" || sha256Hex(gotExpRaw) != wantUnmodExpHash {
		t.Fatalf("unmodified listExperiments altered raw gzip response: ce=%q hash=%s want=%s", respExp.Header.Get("Content-Encoding"), sha256Hex(gotExpRaw), wantUnmodExpHash)
	}

	// C. fetchConfig with existing orchestrator-model-roles -> appended byom/deepseek-flash.
	respAI, err := plainClient.Get("http://" + addr + "/v1alpha:fetchConfig")
	if err != nil {
		t.Fatalf("fetchConfig: %v", err)
	}
	aiBody, _ := io.ReadAll(respAI.Body)
	respAI.Body.Close()
	if !strings.Contains(string(aiBody), "byom/deepseek-flash") {
		t.Fatalf("expected byom/deepseek-flash in fetchConfig, got %s", aiBody)
	}

	// D. Native CloudCode passthrough -> SHA-256 byte-for-byte identity.
	respNativeCC, err := plainClient.Post("http://"+addr+"/v1internal:streamGenerateContent", "application/json", bytes.NewReader(nativeReqBytes))
	if err != nil {
		t.Fatalf("native CloudCode: %v", err)
	}
	gotNativeCC, _ := io.ReadAll(respNativeCC.Body)
	respNativeCC.Body.Close()
	if respNativeCC.Header.Get("Content-Encoding") != "gzip" || sha256Hex(gotNativeCC) != wantNativeCCRespHash {
		t.Fatalf("native CloudCode passthrough corrupted bytes/encoding: ce=%q hash=%s want=%s", respNativeCC.Header.Get("Content-Encoding"), sha256Hex(gotNativeCC), wantNativeCCRespHash)
	}

	// E. Native AICode passthrough -> SHA-256 byte-for-byte identity.
	respNativeAI, err := plainClient.Post("http://"+addr+"/v1alpha:generateContent", "application/json", bytes.NewReader(nativeReqBytes))
	if err != nil {
		t.Fatalf("native AICode: %v", err)
	}
	gotNativeAI, _ := io.ReadAll(respNativeAI.Body)
	respNativeAI.Body.Close()
	if sha256Hex(gotNativeAI) != wantNativeReqHash {
		t.Fatalf("native AICode passthrough altered bytes")
	}

	// F. Dual-TLS HTTP/2 gRPC bidi stream on the exact same port via NewHTTPServer(tlsCfg).
	caPEM, _ := os.ReadFile(certs.CABundle)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	h2Client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableCompression: true,
			ForceAttemptHTTP2:  true,
			TLSClientConfig:    &tls.Config{RootCAs: pool, NextProtos: []string{"h2"}},
		},
	}
	pr, pw := io.Pipe()
	grpcReq, _ := http.NewRequest(http.MethodPost, "https://"+addr+"/google.internal.cloud.code.v1internal.VoiceService/StreamVoice", pr)
	grpcReq.Header.Set("Content-Type", "application/grpc")
	grpcReq.Header.Set("Te", "trailers")
	go func() { _, _ = pw.Write([]byte("ping")) }()
	grpcResp, err := h2Client.Do(grpcReq)
	if err != nil {
		t.Fatalf("h2 gRPC: %v", err)
	}
	first := make([]byte, 32)
	n, _ := grpcResp.Body.Read(first)
	if !strings.Contains(string(first[:n]), "echo:ping") {
		t.Fatalf("expected echo:ping before half-close, got %q", string(first[:n]))
	}
	_, _ = pw.Write([]byte("pong"))
	_ = pw.Close()
	rest, _ := io.ReadAll(grpcResp.Body)
	grpcResp.Body.Close()
	if string(first[:n])+string(rest) != "echo:ping+pong" || grpcResp.Trailer.Get("Grpc-Status") != "0" {
		t.Fatalf("unexpected gRPC result: body=%q status=%q", string(first[:n])+string(rest), grpcResp.Trailer.Get("Grpc-Status"))
	}

	// G. DeepSeek SSE stream (NO [DONE] sentinel).
	respSSE, err := plainClient.Post("http://"+addr+"/v1beta/models/deepseek-flash@high:streamGenerateContent?alt=sse", "application/json", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	if err != nil {
		t.Fatalf("SSE stream: %v", err)
	}
	sseBytes, _ := io.ReadAll(respSSE.Body)
	respSSE.Body.Close()
	if respSSE.StatusCode != http.StatusOK || strings.Contains(string(sseBytes), "[DONE]") || !strings.Contains(string(sseBytes), `"answer"`) {
		t.Fatalf("unexpected SSE output: status=%d body=%s", respSSE.StatusCode, sseBytes)
	}

	// H. DeepSeek alt!=sse JSON array mode (valid JSON array on success, unclosed abort on mid-stream error).
	respArr, err := plainClient.Post("http://"+addr+"/v1beta/models/deepseek-flash@high:streamGenerateContent", "application/json", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	if err != nil {
		t.Fatalf("array stream: %v", err)
	}
	var arrChunks []gemini.GenerateContentResponse
	if err := json.NewDecoder(respArr.Body).Decode(&arrChunks); err != nil {
		t.Fatalf("decode alt!=sse JSON array: %v", err)
	}
	respArr.Body.Close()
	if len(arrChunks) == 0 {
		t.Fatalf("expected chunks in alt!=sse JSON array")
	}

	failMidStream.Store(true)
	respAbort, err := plainClient.Post("http://"+addr+"/v1beta/models/deepseek-flash@high:streamGenerateContent", "application/json", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	if err != nil {
		t.Fatalf("expected HTTP 200 header commit before mid-stream abort, got transport err: %v", err)
	}
	defer respAbort.Body.Close()
	var abortChunks []gemini.GenerateContentResponse
	if decErr := json.NewDecoder(respAbort.Body).Decode(&abortChunks); decErr == nil {
		t.Fatalf("expected JSON array decode error on post-header mid-stream abort, got %+v", abortChunks)
	}
}

func TestDeepSeekMultiTurnToolCallAndVisionThroughServer(t *testing.T) {
	var turn atomic.Int32
	var seenSecondReq deepseek.ChatCompletionRequest

	dsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := turn.Add(1)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			var req1 deepseek.ChatCompletionRequest
			if err := json.Unmarshal(body, &req1); err != nil {
				t.Errorf("unmarshal turn 1 DeepSeek req: %v", err)
			}
			wireToolName := req1.Tools[0].Function.Name
			if wireToolName == "mcp.fs:read_file" {
				t.Errorf("expected sanitized DeepSeek tool name without '.' or ':'")
			}
			resp1 := map[string]any{
				"id":    "turn-1",
				"model": "deepseek-flash",
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role":              "assistant",
						"content":           "",
						"reasoning_content": "need two tools",
						"tool_calls": []any{
							map[string]any{"id": "tc_1", "type": "function", "function": map[string]any{"name": wireToolName, "arguments": `{"path":"a.txt"}`}},
							map[string]any{"id": "tc_2", "type": "function", "function": map[string]any{"name": wireToolName, "arguments": `{"path":"b.txt"}`}},
						},
					},
					"finish_reason": "tool_calls",
				}},
			}
			_ = json.NewEncoder(w).Encode(resp1)
			return
		}
		if err := json.Unmarshal(body, &seenSecondReq); err != nil {
			t.Errorf("unmarshal second DeepSeek req: %v", err)
		}
		_, _ = w.Write([]byte(`{"id":"turn-2","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"saw screenshot"},"finish_reason":"stop"}]}`))
	}))
	defer dsUpstream.Close()

	cfg := testBaseConfig(dsUpstream.URL, "", "", nil)
	dsClient := deepseek.NewClient(dsUpstream.URL, cfg.DeepSeekAPIKey, cfg.IdleWatchdog)
	srv := server.New(cfg, tlsdual.CertPaths{}, dsClient, replay.NewCache(0, 0, 0), nil)

	// Turn 1: MCP tool name containing '.' and ':' -> parallel function calls, PlaceholderThoughtSignature ONLY on index 0.
	turn1Req := `{
		"sessionId":"sess-e2e",
		"tools":[{"functionDeclarations":[{"name":"mcp.fs:read_file","parameters":{"type":"OBJECT","properties":{"path":{"type":"STRING"}}}}]}],
		"contents":[{"role":"user","parts":[{"text":"read two files"}]}]
	}`
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash@high:generateContent", strings.NewReader(turn1Req)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("turn 1 status = %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 gemini.GenerateContentResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode turn 1: %v", err)
	}
	parts := resp1.Candidates[0].Content.Parts
	var fcParts []gemini.Part
	for _, p := range parts {
		if p.FunctionCall != nil {
			fcParts = append(fcParts, p)
		}
	}
	if len(fcParts) != 2 {
		t.Fatalf("expected 2 functionCall parts, got %d", len(fcParts))
	}
	if fcParts[0].FunctionCall.Name != "mcp.fs:read_file" || fcParts[1].FunctionCall.Name != "mcp.fs:read_file" {
		t.Fatalf("expected reverse-mapped original MCP tool name, got %q / %q", fcParts[0].FunctionCall.Name, fcParts[1].FunctionCall.Name)
	}
	if fcParts[0].ThoughtSignature != gemini.PlaceholderThoughtSignature {
		t.Fatalf("index 0 missing PlaceholderThoughtSignature: %q", fcParts[0].ThoughtSignature)
	}
	if fcParts[1].ThoughtSignature != "" {
		t.Fatalf("index 1 must NOT carry ThoughtSignature, got %q", fcParts[1].ThoughtSignature)
	}

	// Turn 2: strip Thought: true from history and attach PNG image inside FunctionResponse.parts[].inlineData.
	turn2Req := `{
		"sessionId":"sess-e2e",
		"tools":[{"functionDeclarations":[{"name":"mcp.fs:read_file","parameters":{"type":"OBJECT","properties":{"path":{"type":"STRING"}}}}]}],
		"contents":[
			{"role":"user","parts":[{"text":"read two files"}]},
			{"role":"model","parts":[
				{"functionCall":{"id":"tc_1","name":"mcp.fs:read_file","args":{"path":"a.txt"}}},
				{"functionCall":{"id":"tc_2","name":"mcp.fs:read_file","args":{"path":"b.txt"}}}
			]},
			{"role":"user","parts":[
				{"functionResponse":{"id":"tc_1","name":"mcp.fs:read_file","response":{"output":"file-a"},"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]}},
				{"functionResponse":{"id":"tc_2","name":"mcp.fs:read_file","response":{"output":"file-b"}}}
			]}
		]
	}`
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek-flash@high:generateContent", strings.NewReader(turn2Req)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("turn 2 status = %d: %s", rec2.Code, rec2.Body.String())
	}

	var sawAssistantReasoning, sawToolImage bool
	for _, m := range seenSecondReq.Messages {
		if m.Role == "assistant" && m.ReasoningContent != nil && *m.ReasoningContent == "need two tools" {
			sawAssistantReasoning = true
		}
		if m.Role == "tool" {
			if partsList, ok := m.Content.([]any); ok {
				for _, item := range partsList {
					if pm, ok := item.(map[string]any); ok && pm["type"] == "image_url" {
						sawToolImage = true
					}
				}
			}
		}
	}
	if !sawAssistantReasoning {
		t.Fatalf("turn 2 did not recover reasoning_content from ReplayCache: %+v", seenSecondReq.Messages)
	}
	if !sawToolImage {
		t.Fatalf("turn 2 did not preserve FunctionResponse inlineData image in role=tool: %+v", seenSecondReq.Messages)
	}
}
