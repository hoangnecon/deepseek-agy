package gemini

import "encoding/json"

// PlaceholderThoughtSignature is standard base64 of Google's documented bypass sentinel
// "skip_thought_signature_validator" for non-Gemini model tool calls.
const PlaceholderThoughtSignature = "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="

type GenerateContentRequest struct {
	Model             string            `json:"model,omitempty"`
	SystemInstruction *Content          `json:"systemInstruction,omitempty"`
	Contents          []Content         `json:"contents"`
	Tools             []Tool            `json:"tools,omitempty"`
	ToolConfig        *ToolConfig       `json:"toolConfig,omitempty"`
	GenerationConfig  *GenerationConfig `json:"generationConfig,omitempty"`
	SessionID         string            `json:"sessionId,omitempty"`
	CachedContent     string            `json:"cachedContent,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	ContinuationToken string            `json:"continuationToken,omitempty"`
	ServiceTier       string            `json:"serviceTier,omitempty"`
}

func (r *GenerateContentRequest) UnmarshalJSON(data []byte) error {
	type wire struct {
		Model                string            `json:"model"`
		SystemInstruction    *Content          `json:"systemInstruction"`
		SystemInstructionAlt *Content          `json:"system_instruction"`
		Contents             []Content         `json:"contents"`
		Tools                []Tool            `json:"tools"`
		ToolConfig           *ToolConfig       `json:"toolConfig"`
		ToolConfigAlt        *ToolConfig       `json:"tool_config"`
		GenerationConfig     *GenerationConfig `json:"generationConfig"`
		GenerationConfigAlt  *GenerationConfig `json:"generation_config"`
		SessionID            string            `json:"sessionId"`
		SessionIDAlt         string            `json:"session_id"`
		CachedContent        string            `json:"cachedContent"`
		CachedContentAlt     string            `json:"cached_content"`
		Labels               map[string]string `json:"labels"`
		ContinuationToken    string            `json:"continuationToken"`
		ContinuationTokenAlt string            `json:"continuation_token"`
		ServiceTier          string            `json:"serviceTier"`
		ServiceTierAlt       string            `json:"service_tier"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.Model = w.Model
	r.SystemInstruction = firstNonNil(w.SystemInstruction, w.SystemInstructionAlt)
	r.Contents = w.Contents
	r.Tools = w.Tools
	r.ToolConfig = firstNonNil(w.ToolConfig, w.ToolConfigAlt)
	r.GenerationConfig = firstNonNil(w.GenerationConfig, w.GenerationConfigAlt)
	r.SessionID = firstNonEmpty(w.SessionID, w.SessionIDAlt)
	r.CachedContent = firstNonEmpty(w.CachedContent, w.CachedContentAlt)
	r.Labels = w.Labels
	r.ContinuationToken = firstNonEmpty(w.ContinuationToken, w.ContinuationTokenAlt)
	r.ServiceTier = firstNonEmpty(w.ServiceTier, w.ServiceTierAlt)
	return nil
}

type Content struct {
	Role  string `json:"role,omitempty"`
	Parts []Part `json:"parts"`
}

type Part struct {
	Text             string            `json:"text,omitempty"`
	InlineData       *Blob             `json:"inlineData,omitempty"`
	FunctionCall     *FunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *FunctionResponse `json:"functionResponse,omitempty"`
	FileData         *FileData         `json:"fileData,omitempty"`
	Thought          bool              `json:"thought,omitempty"`
	ThoughtSignature string            `json:"thoughtSignature,omitempty"`
}

func (p *Part) UnmarshalJSON(data []byte) error {
	type wire struct {
		Text                string            `json:"text"`
		InlineData          *Blob             `json:"inlineData"`
		InlineDataAlt       *Blob             `json:"inline_data"`
		FunctionCall        *FunctionCall     `json:"functionCall"`
		FunctionCallAlt     *FunctionCall     `json:"function_call"`
		FunctionResponse    *FunctionResponse `json:"functionResponse"`
		FunctionResponseAlt *FunctionResponse `json:"function_response"`
		FileData            *FileData         `json:"fileData"`
		FileDataAlt         *FileData         `json:"file_data"`
		Thought             bool              `json:"thought"`
		ThoughtSignature    string            `json:"thoughtSignature"`
		ThoughtSignatureAlt string            `json:"thought_signature"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	p.Text = w.Text
	p.InlineData = firstNonNil(w.InlineData, w.InlineDataAlt)
	p.FunctionCall = firstNonNil(w.FunctionCall, w.FunctionCallAlt)
	p.FunctionResponse = firstNonNil(w.FunctionResponse, w.FunctionResponseAlt)
	p.FileData = firstNonNil(w.FileData, w.FileDataAlt)
	p.Thought = w.Thought
	p.ThoughtSignature = firstNonEmpty(w.ThoughtSignature, w.ThoughtSignatureAlt)
	return nil
}

type Blob struct {
	MimeType    string `json:"mimeType"`
	Data        string `json:"data"`
	DisplayName string `json:"displayName,omitempty"`
}

func (b *Blob) UnmarshalJSON(data []byte) error {
	type wire struct {
		MimeType       string `json:"mimeType"`
		MimeTypeAlt    string `json:"mime_type"`
		Data           string `json:"data"`
		DisplayName    string `json:"displayName"`
		DisplayNameAlt string `json:"display_name"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	b.MimeType = firstNonEmpty(w.MimeType, w.MimeTypeAlt)
	b.Data = w.Data
	b.DisplayName = firstNonEmpty(w.DisplayName, w.DisplayNameAlt)
	return nil
}

type FileData struct {
	MimeType    string `json:"mimeType,omitempty"`
	FileURI     string `json:"fileUri"`
	DisplayName string `json:"displayName,omitempty"`
}

func (f *FileData) UnmarshalJSON(data []byte) error {
	type wire struct {
		MimeType       string `json:"mimeType"`
		MimeTypeAlt    string `json:"mime_type"`
		FileURI        string `json:"fileUri"`
		FileURIAlt     string `json:"file_uri"`
		DisplayName    string `json:"displayName"`
		DisplayNameAlt string `json:"display_name"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	f.MimeType = firstNonEmpty(w.MimeType, w.MimeTypeAlt)
	f.FileURI = firstNonEmpty(w.FileURI, w.FileURIAlt)
	f.DisplayName = firstNonEmpty(w.DisplayName, w.DisplayNameAlt)
	return nil
}

type FunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

// MarshalJSON guarantees "args": {} rather than null when Args is nil,
// matching Antigravity/protobuf Struct validation.
func (fc FunctionCall) MarshalJSON() ([]byte, error) {
	type alias struct {
		ID   string         `json:"id,omitempty"`
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	}
	args := fc.Args
	if args == nil {
		args = map[string]any{}
	}
	return json.Marshal(alias{
		ID:   fc.ID,
		Name: fc.Name,
		Args: args,
	})
}

type FunctionResponsePart struct {
	InlineData *Blob     `json:"inlineData,omitempty"`
	FileData   *FileData `json:"fileData,omitempty"`
}

func (p *FunctionResponsePart) UnmarshalJSON(data []byte) error {
	type wire struct {
		InlineData    *Blob     `json:"inlineData"`
		InlineDataAlt *Blob     `json:"inline_data"`
		FileData      *FileData `json:"fileData"`
		FileDataAlt   *FileData `json:"file_data"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	p.InlineData = firstNonNil(w.InlineData, w.InlineDataAlt)
	p.FileData = firstNonNil(w.FileData, w.FileDataAlt)
	return nil
}

type FunctionResponse struct {
	ID       string                 `json:"id,omitempty"`
	Name     string                 `json:"name"`
	Response map[string]any         `json:"response"`
	Parts    []FunctionResponsePart `json:"parts,omitempty"`
}

type Tool struct {
	FunctionDeclarations []FunctionDeclaration `json:"functionDeclarations,omitempty"`
}

func (t *Tool) UnmarshalJSON(data []byte) error {
	type wire struct {
		FunctionDeclarations    []FunctionDeclaration `json:"functionDeclarations"`
		FunctionDeclarationsAlt []FunctionDeclaration `json:"function_declarations"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	if len(w.FunctionDeclarations) > 0 {
		t.FunctionDeclarations = w.FunctionDeclarations
	} else {
		t.FunctionDeclarations = w.FunctionDeclarationsAlt
	}
	return nil
}

type FunctionDeclaration struct {
	Name                 string         `json:"name"`
	Description          string         `json:"description,omitempty"`
	Parameters           map[string]any `json:"parameters,omitempty"`
	ParametersJsonSchema map[string]any `json:"parametersJsonSchema,omitempty"`
}

func (fd *FunctionDeclaration) UnmarshalJSON(data []byte) error {
	type wire struct {
		Name                    string         `json:"name"`
		Description             string         `json:"description"`
		Parameters              map[string]any `json:"parameters"`
		ParametersJsonSchema    map[string]any `json:"parametersJsonSchema"`
		ParametersJsonSchemaAlt map[string]any `json:"parameters_json_schema"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	fd.Name = w.Name
	fd.Description = w.Description
	fd.Parameters = w.Parameters
	fd.ParametersJsonSchema = firstNonNilMap(w.ParametersJsonSchema, w.ParametersJsonSchemaAlt)
	return nil
}

type ToolConfig struct {
	FunctionCallingConfig *FunctionCallingConfig `json:"functionCallingConfig,omitempty"`
}

func (tc *ToolConfig) UnmarshalJSON(data []byte) error {
	type wire struct {
		FunctionCallingConfig    *FunctionCallingConfig `json:"functionCallingConfig"`
		FunctionCallingConfigAlt *FunctionCallingConfig `json:"function_calling_config"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	tc.FunctionCallingConfig = firstNonNil(w.FunctionCallingConfig, w.FunctionCallingConfigAlt)
	return nil
}

type FunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

func (fc *FunctionCallingConfig) UnmarshalJSON(data []byte) error {
	type wire struct {
		Mode                    string   `json:"mode"`
		AllowedFunctionNames    []string `json:"allowedFunctionNames"`
		AllowedFunctionNamesAlt []string `json:"allowed_function_names"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	fc.Mode = w.Mode
	if len(w.AllowedFunctionNames) > 0 {
		fc.AllowedFunctionNames = w.AllowedFunctionNames
	} else {
		fc.AllowedFunctionNames = w.AllowedFunctionNamesAlt
	}
	return nil
}

type GenerationConfig struct {
	Temperature        *float64        `json:"temperature,omitempty"`
	TopP               *float64        `json:"topP,omitempty"`
	TopK               *int            `json:"topK,omitempty"`
	MaxOutputTokens    int             `json:"maxOutputTokens,omitempty"`
	StopSequences      []string        `json:"stopSequences,omitempty"`
	ResponseMimeType   string          `json:"responseMimeType,omitempty"`
	ResponseSchema     map[string]any  `json:"responseSchema,omitempty"`
	ResponseJsonSchema map[string]any  `json:"responseJsonSchema,omitempty"`
	ThinkingConfig     *ThinkingConfig `json:"thinkingConfig,omitempty"`
}

func (gc *GenerationConfig) UnmarshalJSON(data []byte) error {
	type wire struct {
		Temperature           *float64        `json:"temperature"`
		TopP                  *float64        `json:"topP"`
		TopPAlt               *float64        `json:"top_p"`
		TopK                  *int            `json:"topK"`
		TopKAlt               *int            `json:"top_k"`
		MaxOutputTokens       int             `json:"maxOutputTokens"`
		MaxOutputTokensAlt    int             `json:"max_output_tokens"`
		StopSequences         []string        `json:"stopSequences"`
		StopSequencesAlt      []string        `json:"stop_sequences"`
		ResponseMimeType      string          `json:"responseMimeType"`
		ResponseMimeTypeAlt   string          `json:"response_mime_type"`
		ResponseSchema        map[string]any  `json:"responseSchema"`
		ResponseSchemaAlt     map[string]any  `json:"response_schema"`
		ResponseJsonSchema    map[string]any  `json:"responseJsonSchema"`
		ResponseJsonSchemaU   map[string]any  `json:"_responseJsonSchema"`
		ResponseJsonSchemaAlt map[string]any  `json:"response_json_schema"`
		ThinkingConfig        *ThinkingConfig `json:"thinkingConfig"`
		ThinkingConfigAlt     *ThinkingConfig `json:"thinking_config"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	gc.Temperature = w.Temperature
	gc.TopP = firstNonNil(w.TopP, w.TopPAlt)
	gc.TopK = firstNonNil(w.TopK, w.TopKAlt)
	gc.MaxOutputTokens = w.MaxOutputTokens
	if gc.MaxOutputTokens == 0 {
		gc.MaxOutputTokens = w.MaxOutputTokensAlt
	}
	if len(w.StopSequences) > 0 {
		gc.StopSequences = w.StopSequences
	} else {
		gc.StopSequences = w.StopSequencesAlt
	}
	gc.ResponseMimeType = firstNonEmpty(w.ResponseMimeType, w.ResponseMimeTypeAlt)
	gc.ResponseSchema = firstNonNilMap(w.ResponseSchema, w.ResponseSchemaAlt)
	gc.ResponseJsonSchema = firstNonNilMap(w.ResponseJsonSchema, w.ResponseJsonSchemaU, w.ResponseJsonSchemaAlt)
	gc.ThinkingConfig = firstNonNil(w.ThinkingConfig, w.ThinkingConfigAlt)
	return nil
}

type ThinkingConfig struct {
	IncludeThoughts *bool  `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

func (tc *ThinkingConfig) UnmarshalJSON(data []byte) error {
	type wire struct {
		IncludeThoughts    *bool  `json:"includeThoughts"`
		IncludeThoughtsAlt *bool  `json:"include_thoughts"`
		ThinkingBudget     *int   `json:"thinkingBudget"`
		ThinkingBudgetAlt  *int   `json:"thinking_budget"`
		ThinkingLevel      string `json:"thinkingLevel"`
		ThinkingLevelAlt   string `json:"thinking_level"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	tc.IncludeThoughts = firstNonNil(w.IncludeThoughts, w.IncludeThoughtsAlt)
	tc.ThinkingBudget = firstNonNil(w.ThinkingBudget, w.ThinkingBudgetAlt)
	tc.ThinkingLevel = firstNonEmpty(w.ThinkingLevel, w.ThinkingLevelAlt)
	return nil
}

type GenerateContentResponse struct {
	Candidates    []Candidate    `json:"candidates,omitempty"`
	UsageMetadata *UsageMetadata `json:"usageMetadata,omitempty"`
	ModelVersion  string         `json:"modelVersion,omitempty"`
	ResponseID    string         `json:"responseId,omitempty"`
}

type Candidate struct {
	Content       *Content `json:"content,omitempty"`
	FinishReason  string   `json:"finishReason,omitempty"`
	FinishMessage string   `json:"finishMessage,omitempty"`
	Index         int      `json:"index"`
}

type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
}

type CountTokensResponse struct {
	TotalTokens int `json:"totalTokens"`
}

type Model struct {
	Name                       string   `json:"name"`
	BaseModelID                string   `json:"baseModelId,omitempty"`
	Version                    string   `json:"version,omitempty"`
	DisplayName                string   `json:"displayName,omitempty"`
	Description                string   `json:"description,omitempty"`
	InputTokenLimit            int      `json:"inputTokenLimit,omitempty"`
	OutputTokenLimit           int      `json:"outputTokenLimit,omitempty"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods,omitempty"`
	Thinking                   bool     `json:"thinking,omitempty"`
}

type ListModelsResponse struct {
	Models []Model `json:"models"`
}

func firstNonNil[T any](vals ...*T) *T {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonNilMap(maps ...map[string]any) map[string]any {
	for _, m := range maps {
		if m != nil {
			return m
		}
	}
	return nil
}
