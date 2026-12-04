package translate

import (
	"encoding/json"

	"github.com/hoangnecon/deepseek-agy/internal/deepseek"
	"github.com/hoangnecon/deepseek-agy/internal/gemini"
)

const estimatedTokensPerImage = 1024

// EstimateCountTokens returns a local deterministic token estimate for Gemini :countTokens
// without making any upstream API request.
func EstimateCountTokens(req gemini.GenerateContentRequest) int {
	total := 0
	if req.SystemInstruction != nil {
		total += estimateGeminiContentTokens(*req.SystemInstruction)
	}
	for _, c := range req.Contents {
		total += estimateGeminiContentTokens(c)
	}
	for _, t := range req.Tools {
		for _, fd := range t.FunctionDeclarations {
			total += 8 + estimateTextTokens(fd.Name) + estimateTextTokens(fd.Description)
			if len(fd.ParametersJsonSchema) > 0 {
				if b, err := json.Marshal(fd.ParametersJsonSchema); err == nil {
					total += estimateTextTokens(string(b))
				}
			} else if len(fd.Parameters) > 0 {
				if b, err := json.Marshal(fd.Parameters); err == nil {
					total += estimateTextTokens(string(b))
				}
			}
		}
	}
	if total == 0 {
		return 1
	}
	return total
}

func estimateGeminiContentTokens(c gemini.Content) int {
	total := 4
	for _, p := range c.Parts {
		if p.Text != "" {
			total += estimateTextTokens(p.Text)
		}
		if p.InlineData != nil {
			if isSupportedImageMIME(p.InlineData.MimeType) {
				total += estimatedTokensPerImage
			} else {
				total += 16
			}
		}
		if p.FileData != nil {
			if isSupportedImageMIME(p.FileData.MimeType) {
				total += estimatedTokensPerImage
			} else {
				total += 16 + estimateTextTokens(p.FileData.FileURI)
			}
		}
		if p.FunctionCall != nil {
			total += 8 + estimateTextTokens(p.FunctionCall.Name)
			if b, err := json.Marshal(p.FunctionCall.Args); err == nil {
				total += estimateTextTokens(string(b))
			}
		}
		if p.FunctionResponse != nil {
			total += 8 + estimateTextTokens(p.FunctionResponse.Name)
			if b, err := json.Marshal(p.FunctionResponse.Response); err == nil {
				total += estimateTextTokens(string(b))
			}
			for _, fp := range p.FunctionResponse.Parts {
				if fp.InlineData != nil && isSupportedImageMIME(fp.InlineData.MimeType) {
					total += estimatedTokensPerImage
				} else if fp.FileData != nil && isSupportedImageMIME(fp.FileData.MimeType) {
					total += estimatedTokensPerImage
				} else {
					total += 16
				}
			}
		}
	}
	return total
}

func estimateChatRequestPromptTokens(msgs []deepseek.ChatMessage, tools []deepseek.ToolDefinition) int {
	total := 0
	for _, m := range msgs {
		total += 4 + estimateTextTokens(m.Role)
		if m.ReasoningContent != nil {
			total += estimateTextTokens(*m.ReasoningContent)
		}
		if m.ToolCallID != "" {
			total += estimateTextTokens(m.ToolCallID)
		}
		switch c := m.Content.(type) {
		case string:
			total += estimateTextTokens(c)
		case []deepseek.ContentPart:
			for _, part := range c {
				if part.Type == "image_url" {
					total += estimatedTokensPerImage
				} else {
					total += estimateTextTokens(part.Text)
				}
			}
		}
		for _, tc := range m.ToolCalls {
			total += 8 + estimateTextTokens(tc.ID) + estimateTextTokens(tc.Function.Name) + estimateTextTokens(tc.Function.Arguments)
		}
	}
	for _, td := range tools {
		total += 8 + estimateTextTokens(td.Function.Name) + estimateTextTokens(td.Function.Description)
		if len(td.Function.Parameters) > 0 {
			if b, err := json.Marshal(td.Function.Parameters); err == nil {
				total += estimateTextTokens(string(b))
			}
		}
	}
	return total
}

func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	// Conservative ~3 UTF-8 bytes per token ensures both English and CJK inputs stay safely bounded.
	return (len(s) + 2) / 3
}
