package deepseek

const (
	ModelFlash = "deepseek-flash"
	ModelV4Pro = "deepseek-v4-pro"
)

// ThinkingConfig toggles DeepSeek thinking mode explicitly.
type ThinkingConfig struct {
	Type string `json:"type"`
}

// ImageURL describes an inline base64 data URI or external HTTP(S) image reference.
type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

// ContentPart represents a text or image_url block inside a multimodal message content array.
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ChatMessage represents a single message in a DeepSeek Chat Completions request.
// Content intentionally omits `omitempty` so tool-only assistant turns serialize `"content": ""`.
type ChatMessage struct {
	Role             string     `json:"role"`
	Content          any        `json:"content"`
	ReasoningContent *string    `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

// FunctionSpec describes a callable tool function and its JSON Schema parameters.
type FunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ToolDefinition wraps a function tool specification in OpenAI Chat Completions format.
type ToolDefinition struct {
	Type     string       `json:"type"`
	Function FunctionSpec `json:"function"`
}

// ToolChoiceFunc names a specific function for forced non-thinking tool selection.
type ToolChoiceFunc struct {
	Name string `json:"name"`
}

// ToolChoiceObject forces calling a specific named tool function.
type ToolChoiceObject struct {
	Type     string         `json:"type"`
	Function ToolChoiceFunc `json:"function"`
}

// ResponseFormat configures text or json_object output formatting.
type ResponseFormat struct {
	Type string `json:"type"`
}

// StreamOptions configures SSE streaming behavior such as usage reporting.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// ChatCompletionRequest is the DeepSeek /chat/completions request payload.
// Output bounds strictly use max_tokens (never max_completion_tokens).
type ChatCompletionRequest struct {
	Model           string           `json:"model"`
	Messages        []ChatMessage    `json:"messages"`
	Tools           []ToolDefinition `json:"tools,omitempty"`
	ToolChoice      any              `json:"tool_choice,omitempty"`
	Thinking        *ThinkingConfig  `json:"thinking,omitempty"`
	ReasoningEffort string           `json:"reasoning_effort,omitempty"`
	MaxTokens       int              `json:"max_tokens,omitempty"`
	Temperature     *float64         `json:"temperature,omitempty"`
	TopP            *float64         `json:"top_p,omitempty"`
	Stop            []string         `json:"stop,omitempty"`
	ResponseFormat  *ResponseFormat  `json:"response_format,omitempty"`
	Stream          bool             `json:"stream"`
	StreamOptions   *StreamOptions   `json:"stream_options,omitempty"`
}

// ToolCallFunction contains the function name and JSON arguments string for a tool call.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall represents a completed function call emitted by the assistant.
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// PromptTokensDetails breaks down cached prompt tokens.
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// CompletionTokensDetails breaks down reasoning tokens within completion tokens.
type CompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// Usage reports token and context-cache statistics from DeepSeek responses.
type Usage struct {
	PromptTokens            int                      `json:"prompt_tokens"`
	CompletionTokens        int                      `json:"completion_tokens"`
	TotalTokens             int                      `json:"total_tokens"`
	PromptCacheHitTokens    int                      `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens   int                      `json:"prompt_cache_miss_tokens"`
	PromptTokensDetails     *PromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *CompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

// ErrorDetail describes a DeepSeek API error object.
type ErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param"`
	Code    string `json:"code"`
}

// ErrorEnvelope wraps an API error returned by DeepSeek.
type ErrorEnvelope struct {
	Error ErrorDetail `json:"error"`
}

// ResponseMessage contains the assistant message fields from a unary response.
type ResponseMessage struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content"`
	ToolCalls        []ToolCall `json:"tool_calls"`
}

// Choice represents a single candidate choice in a unary response.
type Choice struct {
	Index        int             `json:"index"`
	Message      ResponseMessage `json:"message"`
	FinishReason string          `json:"finish_reason"`
}

// ChatCompletionResponse represents a unary DeepSeek /chat/completions response.
type ChatCompletionResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []Choice     `json:"choices"`
	Usage   *Usage       `json:"usage"`
	Error   *ErrorDetail `json:"error"`
}

// StreamToolCallDelta represents an incremental tool call fragment in an SSE delta.
type StreamToolCallDelta struct {
	Index    int              `json:"index"`
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// StreamDelta represents incremental assistant output inside an SSE chunk choice.
type StreamDelta struct {
	Role             string                `json:"role"`
	Content          string                `json:"content"`
	ReasoningContent string                `json:"reasoning_content"`
	ToolCalls        []StreamToolCallDelta `json:"tool_calls"`
}

// StreamChoice represents a single choice in a DeepSeek SSE chunk.
type StreamChoice struct {
	Index        int         `json:"index"`
	Delta        StreamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
}

// StreamChunk represents a decoded DeepSeek SSE `data:` JSON frame.
type StreamChunk struct {
	ID      string         `json:"id"`
	Model   string         `json:"model"`
	Choices []StreamChoice `json:"choices"`
	Usage   *Usage         `json:"usage"`
	Error   *ErrorDetail   `json:"error"`
}

// EffortInfo describes supported and default thinking effort levels for a model.
type EffortInfo struct {
	SupportedLevels []string `json:"supported_levels"`
	DefaultLevel    string   `json:"default_level"`
}

// ModelInfo describes a model entry returned by GET /models.
type ModelInfo struct {
	ID              string      `json:"id"`
	Object          string      `json:"object"`
	OwnedBy         string      `json:"owned_by"`
	Name            string      `json:"name"`
	ContextWindow   int         `json:"context_window"`
	MaxOutputTokens int         `json:"max_output_tokens"`
	InputModalities []string    `json:"input_modalities"`
	Effort          *EffortInfo `json:"effort"`
}

// ModelsResponse represents the GET /models response payload.
type ModelsResponse struct {
	Object string      `json:"object"`
	Data   []ModelInfo `json:"data"`
}

// BalanceInfo describes the balance of a single currency account.
// Amounts are decimal strings exactly as DeepSeek returns them (for example "1.95"),
// never floats, so no precision is lost when displaying or comparing them.
type BalanceInfo struct {
	Currency        string `json:"currency"`
	TotalBalance    string `json:"total_balance"`
	GrantedBalance  string `json:"granted_balance"`
	ToppedUpBalance string `json:"topped_up_balance"`
}

// BalanceResponse represents the GET /user/balance response payload.
type BalanceResponse struct {
	IsAvailable  bool          `json:"is_available"`
	BalanceInfos []BalanceInfo `json:"balance_infos"`
}
