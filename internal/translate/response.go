package translate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
	"github.com/hoangnecon/deepseek-agy/internal/replay"
)

// TranslateUnaryResponse converts a completed unary DeepSeek ChatCompletionResponse into
// a Gemini GenerateContentResponse, respecting IncludeThoughts and populating ReplayCache.
func TranslateUnaryResponse(
	resp *deepseek.ChatCompletionResponse,
	plan RequestPlan,
	cache *replay.Cache,
	sessionID string,
) (gemini.GenerateContentResponse, error) {
	if resp == nil {
		return gemini.GenerateContentResponse{}, errors.New("deepseek returned nil response")
	}
	if resp.Error != nil {
		return gemini.GenerateContentResponse{}, fmt.Errorf("deepseek upstream error: %s", resp.Error.Message)
	}
	if len(resp.Choices) == 0 {
		return gemini.GenerateContentResponse{}, errors.New("deepseek returned empty choices")
	}

	ch := resp.Choices[0]
	parts := make([]gemini.Part, 0, len(ch.Message.ToolCalls)+2)
	if plan.IncludeThoughts && ch.Message.ReasoningContent != "" {
		parts = append(parts, gemini.Part{Text: ch.Message.ReasoningContent, Thought: true})
	}
	if ch.Message.Content != "" {
		parts = append(parts, gemini.Part{Text: ch.Message.Content})
	}

	toolRefs := make([]replay.ToolCallRef, 0, len(ch.Message.ToolCalls))
	for idx, tc := range ch.Message.ToolCalls {
		origName := plan.Names.Reverse(tc.Function.Name)
		args := parseToolArgsJSON(tc.Function.Arguments)
		part := gemini.Part{
			FunctionCall: &gemini.FunctionCall{
				ID:   tc.ID,
				Name: origName,
				Args: args,
			},
		}
		if idx == 0 {
			part.ThoughtSignature = gemini.PlaceholderThoughtSignature
		}
		parts = append(parts, part)
		toolRefs = append(toolRefs, replay.ToolCallRef{
			ID:                tc.ID,
			Name:              origName,
			CanonicalArgsJSON: replay.CanonicalJSON(args),
		})
	}

	if cache != nil && ch.Message.ReasoningContent != "" {
		cache.StoreTurn(sessionID, toolRefs, ch.Message.Content, ch.Message.ReasoningContent)
	}

	finishReason, finishMessage := mapFinishReason(ch.FinishReason)
	return gemini.GenerateContentResponse{
		Candidates: []gemini.Candidate{
			{
				Index:         0,
				Content:       &gemini.Content{Role: "model", Parts: parts},
				FinishReason:  finishReason,
				FinishMessage: finishMessage,
			},
		},
		UsageMetadata: mapUsageMetadata(resp.Usage),
		ModelVersion:  plan.ModelVersion,
		ResponseID:    resp.ID,
	}, nil
}

type accToolCall struct {
	Index int
	ID    string
	Name  string
	Args  strings.Builder
}

// StreamDeepSeekToGemini streams a DeepSeek Chat Completions SSE response directly into a Gemini StreamWriter.
func StreamDeepSeekToGemini(
	ctx context.Context,
	client *deepseek.Client,
	plan RequestPlan,
	writer *gemini.StreamWriter,
	cache *replay.Cache,
	sessionID string,
) error {
	var (
		sawValidEvent bool
		finishReason  string
		responseID    string
		reasoningBuf  strings.Builder
		contentBuf    strings.Builder
		toolSlots     = make(map[int]*accToolCall)
		lastUsage     *deepseek.Usage
		midStreamErr  *deepseek.ErrorDetail
		writeErr      error
	)

	errStopMidStream := errors.New("mid-stream error")
	errDownstreamWrite := errors.New("downstream write error")

	streamErr := client.StreamChatCompletion(ctx, plan.Request, func(ev deepseek.StreamEvent) error {
		if ev.KeepAlive || ev.Done || ev.Chunk == nil {
			return nil
		}
		chunk := ev.Chunk
		// Always check chunk.Error before indexing chunk.Choices.
		if chunk.Error != nil {
			midStreamErr = chunk.Error
			return errStopMidStream
		}
		if chunk.ID != "" {
			responseID = chunk.ID
		}
		if chunk.Usage != nil {
			lastUsage = chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			return nil
		}

		sawValidEvent = true
		ch := chunk.Choices[0]
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			finishReason = *ch.FinishReason
		}

		if ch.Delta.ReasoningContent != "" {
			reasoningBuf.WriteString(ch.Delta.ReasoningContent)
			if plan.IncludeThoughts {
				if err := writer.WriteChunk(gemini.GenerateContentResponse{
					Candidates: []gemini.Candidate{
						{
							Index:   0,
							Content: &gemini.Content{Role: "model", Parts: []gemini.Part{{Text: ch.Delta.ReasoningContent, Thought: true}}},
						},
					},
					ModelVersion: plan.ModelVersion,
					ResponseID:   responseID,
				}); err != nil {
					writeErr = err
					return errDownstreamWrite
				}
			}
		}

		if ch.Delta.Content != "" {
			contentBuf.WriteString(ch.Delta.Content)
			if err := writer.WriteChunk(gemini.GenerateContentResponse{
				Candidates: []gemini.Candidate{
					{
						Index:   0,
						Content: &gemini.Content{Role: "model", Parts: []gemini.Part{{Text: ch.Delta.Content}}},
					},
				},
				ModelVersion: plan.ModelVersion,
				ResponseID:   responseID,
			}); err != nil {
				writeErr = err
				return errDownstreamWrite
			}
		}

		for _, tcd := range ch.Delta.ToolCalls {
			slot, ok := toolSlots[tcd.Index]
			if !ok {
				slot = &accToolCall{Index: tcd.Index}
				toolSlots[tcd.Index] = slot
			}
			if tcd.ID != "" {
				slot.ID = tcd.ID
			}
			if tcd.Function.Name != "" {
				slot.Name = tcd.Function.Name
			}
			if tcd.Function.Arguments != "" {
				slot.Args.WriteString(tcd.Function.Arguments)
			}
		}
		return nil
	})

	if writeErr != nil {
		return writeErr
	}
	if midStreamErr != nil {
		msg := midStreamErr.Message
		if msg == "" {
			msg = "deepseek mid-stream error"
		}
		writer.Abort(http.StatusBadGateway, "UNAVAILABLE", msg)
		return fmt.Errorf("deepseek mid-stream error: %s", msg)
	}
	if streamErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(streamErr, context.Canceled) {
			return context.Canceled
		}
		var ue *deepseek.UpstreamError
		if errors.As(streamErr, &ue) {
			writer.Abort(ue.StatusCode, gemini.HTTPStatusToGeminiStatus(ue.StatusCode), ue.Error())
			return streamErr
		}
		writer.Abort(http.StatusBadGateway, "UNAVAILABLE", streamErr.Error())
		return streamErr
	}

	if !sawValidEvent || finishReason == "" {
		msg := "deepseek stream ended prematurely without completion"
		writer.Abort(http.StatusBadGateway, "UNAVAILABLE", msg)
		return errors.New(msg)
	}

	mappedFinish, finishMessage := mapFinishReason(finishReason)
	usageMeta := mapUsageMetadata(lastUsage)

	var toolRefs []replay.ToolCallRef
	if len(toolSlots) > 0 {
		indices := make([]int, 0, len(toolSlots))
		for idx := range toolSlots {
			indices = append(indices, idx)
		}
		slices.Sort(indices)

		fcParts := make([]gemini.Part, 0, len(indices))
		toolRefs = make([]replay.ToolCallRef, 0, len(indices))
		for pos, idx := range indices {
			slot := toolSlots[idx]
			origName := plan.Names.Reverse(slot.Name)
			args := parseToolArgsJSON(slot.Args.String())
			part := gemini.Part{
				FunctionCall: &gemini.FunctionCall{
					ID:   slot.ID,
					Name: origName,
					Args: args,
				},
			}
			// Emit PlaceholderThoughtSignature on ONLY index 0 of parallel function calls.
			if pos == 0 {
				part.ThoughtSignature = gemini.PlaceholderThoughtSignature
			}
			fcParts = append(fcParts, part)
			toolRefs = append(toolRefs, replay.ToolCallRef{
				ID:                slot.ID,
				Name:              origName,
				CanonicalArgsJSON: replay.CanonicalJSON(args),
			})
		}

		if err := writer.WriteChunk(gemini.GenerateContentResponse{
			Candidates: []gemini.Candidate{
				{
					Index:         0,
					Content:       &gemini.Content{Role: "model", Parts: fcParts},
					FinishReason:  mappedFinish,
					FinishMessage: finishMessage,
				},
			},
			UsageMetadata: usageMeta,
			ModelVersion:  plan.ModelVersion,
			ResponseID:    responseID,
		}); err != nil {
			return err
		}
	} else {
		if err := writer.WriteChunk(gemini.GenerateContentResponse{
			Candidates: []gemini.Candidate{
				{
					Index:         0,
					FinishReason:  mappedFinish,
					FinishMessage: finishMessage,
				},
			},
			UsageMetadata: usageMeta,
			ModelVersion:  plan.ModelVersion,
			ResponseID:    responseID,
		}); err != nil {
			return err
		}
	}

	if cache != nil && reasoningBuf.Len() > 0 {
		cache.StoreTurn(sessionID, toolRefs, contentBuf.String(), reasoningBuf.String())
	}

	return writer.Close()
}

func parseToolArgsJSON(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmed), &args); err != nil || args == nil {
		return map[string]any{}
	}
	return args
}

func mapFinishReason(dsReason string) (finishReason, finishMessage string) {
	switch dsReason {
	case "", "stop", "tool_calls":
		return "STOP", ""
	case "length":
		return "MAX_TOKENS", ""
	case "content_filter":
		return "SAFETY", ""
	case "insufficient_system_resource", "aborted":
		return "OTHER", fmt.Sprintf("upstream generation interrupted (%s)", dsReason)
	default:
		return "OTHER", fmt.Sprintf("upstream finish_reason (%s)", dsReason)
	}
}

func mapUsageMetadata(u *deepseek.Usage) *gemini.UsageMetadata {
	if u == nil {
		return nil
	}
	cached := u.PromptCacheHitTokens
	if cached == 0 && u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
	}
	thoughts := 0
	if u.CompletionTokensDetails != nil {
		thoughts = u.CompletionTokensDetails.ReasoningTokens
	}
	candidates := max(0, u.CompletionTokens-thoughts)
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + candidates + thoughts
	}
	return &gemini.UsageMetadata{
		PromptTokenCount:        u.PromptTokens,
		CandidatesTokenCount:    candidates,
		TotalTokenCount:         total,
		CachedContentTokenCount: cached,
		ThoughtsTokenCount:      thoughts,
	}
}
