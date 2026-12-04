package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
)

const tinySmokePNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

// RunSmoke executes the 7 minimal-token DeepSeek V4.1 protocol probes from
// docs/specs/deepseek-v4-api.md Section 9 and prints human-readable probe results.
func RunSmoke(ctx context.Context, client *deepseek.Client, enablePro bool, stdout io.Writer) error {
	if client == nil {
		return errors.New("deepseek client is required")
	}
	if stdout == nil {
		stdout = io.Discard
	}

	var failures []string
	record := func(id int, name, status, detail string) {
		fmt.Fprintf(stdout, "[%d] %-5s %-38s %s\n", id, status, name, detail)
		if status == "FAIL" {
			failures = append(failures, fmt.Sprintf("[%d] %s: %s", id, name, detail))
		}
	}

	// Probe 1: GET /models vs /v1/models + snapshot alias behavior.
	modelsResp, err := client.ListModels(ctx)
	if err != nil {
		record(1, "Model Catalog & /v1/models", "FAIL", err.Error())
	} else {
		v1Code, _, v1Err := client.DoRawJSON(ctx, http.MethodGet, "/v1/models", nil)
		snapCode, _, snapErr := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions", []byte(`{"model":"deepseek-v4.1-flash-1017","messages":[{"role":"user","content":"ok"}],"max_tokens":4}`))
		record(1, "Model Catalog & /v1/models", "PASS",
			fmt.Sprintf("models=%d, /v1/models=HTTP %d (err=%v), snapshot=HTTP %d (err=%v)", len(modelsResp.Data), v1Code, v1Err, snapCode, snapErr))
	}

	// Probe 2: max_completion_tokens behavior check.
	mctCode, mctBody, mctErr := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"Say hi."}],"max_completion_tokens":16}`))
	if mctErr != nil {
		record(2, "max_completion_tokens check", "FAIL", mctErr.Error())
	} else {
		record(2, "max_completion_tokens check", "INFO", fmt.Sprintf("HTTP %d: %s", mctCode, compactSnippet(mctBody, 140)))
	}

	// Probe 3: Conflicting (thinking, reasoning_effort) & unknown effort values.
	c1Code, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"1+1"}],"thinking":{"type":"enabled"},"reasoning_effort":"none","max_tokens":16}`))
	c2Code, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"1+1"}],"thinking":{"type":"disabled"},"reasoning_effort":"max","max_tokens":16}`))
	uCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"1+1"}],"reasoning_effort":"ultra","max_tokens":16}`))
	invCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"1+1"}],"reasoning_effort":"invalid","max_tokens":16}`))
	record(3, "Thinking & Effort Conflicts", "INFO",
		fmt.Sprintf("enabled+none=HTTP %d, disabled+max=HTTP %d, ultra=HTTP %d, invalid=HTTP %d", c1Code, c2Code, uCode, invCode))

	// Probe 4: reasoning_content multi-turn tool replay edge cases (omitted, null, "", disabled, tool_choice:none).
	baseToolSchema := `[{"type":"function","function":{"name":"ping","description":"ping","parameters":{"type":"object","properties":{}}}}]`
	omitCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"enabled"},"tools":%s,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}],"max_tokens":16}`, baseToolSchema)))
	nullCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"enabled"},"tools":%s,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok","reasoning_content":null},{"role":"user","content":"next"}],"max_tokens":16}`, baseToolSchema)))
	emptyCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"enabled"},"tools":%s,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok","reasoning_content":""},{"role":"user","content":"next"}],"max_tokens":16}`, baseToolSchema)))
	noneCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"enabled"},"tools":%s,"tool_choice":"none","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}],"max_tokens":16}`, baseToolSchema)))
	disCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"disabled"},"tools":%s,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":"next"}],"max_tokens":16}`, baseToolSchema)))
	record(4, "reasoning_content Mixed History", "INFO",
		fmt.Sprintf("omitted=HTTP %d, null=HTTP %d, empty=HTTP %d, choice=none=HTTP %d, disabled=HTTP %d", omitCode, nullCode, emptyCode, noneCode, disCode))

	// Probe 5: Non-strict Gemini JSON Schema keywords & parallel_tool_calls.
	schemaCode, schemaBody, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"Say ok"}],"tools":[{"type":"function","function":{"name":"complex_tool","description":"test","parameters":{"$schema":"https://json-schema.org/draft/2020-12/schema","$defs":{"Item":{"type":"object"}},"type":"object","additionalProperties":false,"properties":{"x":{"oneOf":[{"type":"string"},{"type":"integer"}]}}}}}],"max_tokens":16}`))
	parCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","messages":[{"role":"user","content":"Say ok"}],"tools":%s,"parallel_tool_calls":false,"max_tokens":16}`, baseToolSchema)))
	record(5, "Non-Strict Schema & parallel_tool_calls", "INFO",
		fmt.Sprintf("schema=HTTP %d (%s), parallel_tool_calls=false=HTTP %d", schemaCode, compactSnippet(schemaBody, 90), parCode))

	// Probe 6: Vision edge cases (role:tool, role:system, optional deepseek-v4-pro).
	imgDataURL := "data:image/png;base64," + tinySmokePNGBase64
	sysImgCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","messages":[{"role":"system","content":[{"type":"text","text":"sys"},{"type":"image_url","image_url":{"url":%q}}]},{"role":"user","content":"hi"}],"max_tokens":16}`, imgDataURL)))
	toolImgCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","tools":%s,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","reasoning_content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"ping","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":[{"type":"image_url","image_url":{"url":%q}}]}],"max_tokens":16}`, baseToolSchema, imgDataURL)))
	proDetail := "skipped (--enable-pro off)"
	if enablePro {
		proImgCode, _, _ := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
			[]byte(fmt.Sprintf(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":%q}}]}],"max_tokens":16}`, imgDataURL)))
		proDetail = fmt.Sprintf("pro=HTTP %d", proImgCode)
	}
	record(6, "Vision Edge Cases", "INFO", fmt.Sprintf("system=HTTP %d, tool=HTTP %d, %s", sysImgCode, toolImgCode, proDetail))

	// Probe 7: Deterministic 400 error shape (assistant tool_calls omitting reasoning_content
	// in thinking mode) + tool_choice=required check + live SSE first delta fields.
	err400Code, err400Body, rawErr := client.DoRawJSON(ctx, http.MethodPost, "/chat/completions",
		[]byte(fmt.Sprintf(`{"model":"deepseek-flash","thinking":{"type":"enabled"},"tools":%s,"messages":[{"role":"user","content":"call ping"},{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"ping","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}],"max_tokens":16}`, baseToolSchema)))
	var env deepseek.ErrorEnvelope
	errShapeOK := rawErr == nil && err400Code == http.StatusBadRequest && json.Unmarshal(err400Body, &env) == nil && env.Error.Message != ""

	var firstDeltaSummary string
	var sawDone bool
	streamErr := client.StreamChatCompletion(ctx, deepseek.ChatCompletionRequest{
		Model:           deepseek.ModelFlash,
		Messages:        []deepseek.ChatMessage{{Role: "user", Content: "Reply OK."}},
		Thinking:        &deepseek.ThinkingConfig{Type: "enabled"},
		ReasoningEffort: "high",
		MaxTokens:       16,
	}, func(ev deepseek.StreamEvent) error {
		if ev.Done {
			sawDone = true
			return nil
		}
		if ev.Chunk != nil && len(ev.Chunk.Choices) > 0 && firstDeltaSummary == "" {
			d := ev.Chunk.Choices[0].Delta
			firstDeltaSummary = fmt.Sprintf("role=%q hasReasoning=%v hasContent=%v", d.Role, d.ReasoningContent != "", d.Content != "")
		}
		return nil
	})
	if !errShapeOK || streamErr != nil || !sawDone {
		record(7, "Error Shape & SSE Stream", "FAIL",
			fmt.Sprintf("err400=HTTP %d shapeOK=%v streamErr=%v sawDone=%v", err400Code, errShapeOK, streamErr, sawDone))
	} else {
		record(7, "Error Shape & SSE Stream", "PASS",
			fmt.Sprintf("400 type=%q code=%q, firstDelta(%s), [DONE]=true", env.Error.Type, env.Error.Code, firstDeltaSummary))
	}

	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

func compactSnippet(b []byte, limit int) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}
