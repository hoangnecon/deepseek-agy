# Gemini v1beta Wire & Antigravity 2.0 Gateway Specification (Approach A)

This specification defines the official Google Gemini `v1beta` HTTP/JSON/SSE wire contract and the Antigravity 2.0 CloudCode/AICode/gRPC wire invariants for the **Deepseekagy** local gateway (**Approach A**: minimal zero-dependency Go gateway, DeepSeek-only API key, zero binary patching of `/Applications/Antigravity 2.app`, and 100% byte-for-byte passthrough for native Google/Claude traffic).

Every claim below is tagged by provenance and separated into **VERIFIED** facts (with exact file/line or official URL citations) and **ASSUMED / UNKNOWN** items requiring live smoke verification.

---

## 1. Authoritative Sources Inspected

1. **Official Google Protobuf Specifications (saved verbatim in this directory):**
   - [google-generative_service.proto](./google-generative_service.proto) (`1,893` lines, `75,189` bytes; HTTP `200` from `https://raw.githubusercontent.com/googleapis/googleapis/master/google/ai/generativelanguage/v1beta/generative_service.proto`)
   - [google-content.proto](./google-content.proto) (`771` lines, `29,085` bytes; HTTP `200` from `https://raw.githubusercontent.com/googleapis/googleapis/master/google/ai/generativelanguage/v1beta/content.proto`)
2. **Official Live Google Discovery & Docs & Go SDK:**
   - REST Discovery v1beta schema: `https://generativelanguage.googleapis.com/$discovery/rest?version=v1beta` (`223` schemas, `391,771` bytes)
   - Official Go SDK (`googleapis/go-genai`, `main` branch): `models.go`, `api_client.go`, `types.go` (`https://raw.githubusercontent.com/googleapis/go-genai/main/...`)
   - Official Gemini API Docs:
     - GenerateContent Reference: `https://ai.google.dev/api/generate-content` (`https://aistudio.google.com/api-reference/generate-content/stream-generate-content.md`)
     - Thought Signatures: `https://aistudio.google.com/docs/thought-signatures.md?generate-content=true` (web: `https://ai.google.dev/gemini-api/docs/thought-signatures`)
     - Thinking & Levels: `https://aistudio.google.com/docs/thinking.md.txt`
     - API Errors: `https://aistudio.google.com/docs/api-errors.md?generate-content=true`
3. **Antigravity 2.0 Reference Implementation (`agy-byom`, upstream `github.com/minhdevtry/agy-byom`; every file below is cited by repository-relative path):**
   - agy-byom `internal/server/cloudcode.go` (`958` lines)
   - agy-byom `internal/server/tls.go` (`130` lines)
   - agy-byom `internal/server/proxy.go` (`1,110` lines)
   - agy-byom `internal/server/server.go` (`274` lines)
   - agy-byom `internal/antigravity/localcerts.go` (`275` lines)
   - agy-byom `internal/antigravity/envhook.go` (`472` lines)
   - agy-byom `docs/ARCHITECTURE.md` (`98` lines)
   - Supporting files read in full: agy-byom `internal/protocol/gemini.go`, agy-byom `internal/protocol/openai.go`, agy-byom `internal/protocol/translate_req.go`, agy-byom `internal/protocol/translate_resp.go`, agy-byom `internal/server/browserguard.go`, agy-byom `internal/antigravity/idesettings.go`, agy-byom `internal/antigravity/settings.go`, agy-byom `cmd/agy-byom/main.go`, agy-byom `internal/server/cloudcode_test.go`, agy-byom `internal/server/grpc_tls_test.go`.
4. **Local macOS App Bundle Metadata (read-only):**
   - `/Applications/Antigravity 2.app/Contents/Info.plist`

---

## 2. Gemini `v1beta` REST Endpoints & Wire Routing (VERIFIED)

### 2.1 Official Gemini Endpoints
From [google-generative_service.proto](./google-generative_service.proto#L37-L133) and Discovery `v1beta` (`resources.models.methods`):

| Operation | HTTP Method & Path | Query Params | Request Body | Response Body |
|---|---|---|---|---|
| List Models | `GET /v1beta/models` | `pageSize` (int32), `pageToken` (string), `key` | — | `ListModelsResponse` (`models[]`, `nextPageToken`) |
| Get Model | `GET /v1beta/models/{model}` | `key` | — | `Model` |
| Unary Generate | `POST /v1beta/models/{model}:generateContent` | `key` | `GenerateContentRequest` | `GenerateContentResponse` |
| Stream Generate | `POST /v1beta/models/{model}:streamGenerateContent` | `alt=sse` (or omitted for JSON array), `key` | `GenerateContentRequest` | SSE `text/event-stream` or JSON array `[GenerateContentResponse, ...]` |
| Count Tokens | `POST /v1beta/models/{model}:countTokens` | `key` | `CountTokensRequest` | `CountTokensResponse` |

**Authentication on Gemini wire:**
- `x-goog-api-key` header (`go-genai/api_client.go:360-362`), `?key=<api_key>` query parameter (Discovery top-level parameter `key`), or `Authorization: Bearer <oauth_token>` (agy-byom `internal/server/proxy.go:1013-1025`).

**Path Parsing & Antigravity Prefix Quirks (`proxy.go:31, 41-52, 414-451`):**
- Antigravity / Gemini SDK clients may hit `/v1beta/models/<model>:<action>`, `/v1/models/<model>:<action>`, `/models/<model>:<action>`, or `/models/<prefix>/v1beta/models/<model>:<action>`.
- Model names may carry `@<effort>` suffixes (e.g. `deepseek-flash@high`), stripped at `strings.LastIndex(requestedModel, "@")` (`proxy.go:48-52`).
- Model IDs containing `/` (or `models/`) require splitting action with `strings.LastIndex(rest, ":")` after locating `v1beta/models/`, `v1/models/`, or `models/` (`proxy.go:420-445`).
- Model discovery (`GET /v1beta/models` or `GET /models`) returns `GeminiModelList` (`models[]` of `Model` objects with `name: "models/<id>"`, `displayName`, `inputTokenLimit`, `outputTokenLimit`, `supportedGenerationMethods: ["generateContent", "streamGenerateContent", "countTokens"]`; `proxy.go:384-412`, Discovery `Model`).

---

## 3. Exact Gemini `v1beta` JSON Wire Schema (VERIFIED)

### 3.1 Proto3 JSON Encoding Rules & `.proto` vs. Live Discovery Drift
- **CamelCase wire names:** Proto3 JSON serializes `snake_case` proto fields as `camelCase` unless overridden by `json_name`.
  - **Explicit `json_name` override trap:** In [google-generative_service.proto:463-473](./google-generative_service.proto#L463-L473), `GenerationConfig.response_json_schema` has `json_name = "_responseJsonSchema"`, while `response_json_schema_ordered` has `json_name = "responseJsonSchema"`.
- **Accepting snake_case defensively:** Official Google REST docs sometimes depict `inline_data`, `thought_signature`, and `system_instruction` in snake_case (`aistudio.google.com/docs/thought-signatures.md?generate-content=true`, `stream-generate-content.md:835`), and `agy-byom` accepts both `systemInstruction` and `system_instruction` (agy-byom `internal/protocol/gemini.go:87-88`). Gateways should emit canonical **camelCase** and optionally tolerate `snake_case` on ingress.
- **`int64` JSON string encoding:** Proto3 JSON and Discovery encode `int64` fields as **JSON strings** (`"type": "string", "format": "int64"`). Specifically, `Schema.minItems`, `maxItems`, `minLength`, `maxLength`, `minProperties`, `maxProperties` ([google-content.proto:692-721](./google-content.proto#L692-L721); Discovery `Schema`) can arrive as strings (`"5"`) rather than integers (`5`) and must be parsed to integers when converting to standard JSON Schema (agy-byom `internal/protocol/translate_req.go:524-531`).
- **`bytes` JSON base64 encoding:** Proto3 `bytes` fields (`Part.thoughtSignature`, `Blob.data`, `FunctionResponseBlob.data`, `continuationToken`) serialize as standard base64 strings (`"format": "byte"` in Discovery).
- **Important `.proto` vs. Live Discovery Drift:** The public `googleapis/googleapis` `master` `.proto` files lag behind Google's live `v1beta` Discovery JSON and `googleapis/go-genai`. Key fields **live on the wire today** that are absent from `master` `.proto`:
  - `ThinkingConfig.thinkingLevel` (`THINKING_LEVEL_UNSPECIFIED`, `MINIMAL`, `LOW`, `MEDIUM`, `HIGH`, `XHIGH`) — present in Discovery `ThinkingConfig` & `go-genai/types.go:3047-3055`, absent from `google-generative_service.proto:297-304`.
  - `Candidate.FinishReason` adds `MISSING_THOUGHT_SIGNATURE`, `MALFORMED_RESPONSE`, `ESCALATION`, `PUP_LIMITED_DISABLED`, `CONTINUATION` in Discovery & `go-genai/types.go:513-526` (plus Vertex-only `MODEL_ARMOR` in `go-genai`).
  - `FunctionDeclaration.name` and `FunctionCall.name` / `FunctionResponse.name` max length increased from `64` (`google-content.proto:532, 592, 630`) to `128` in Discovery & `go-genai/types.go:2766`.
  - `GenerateContentRequest` adds `labels`, `store`, `continuationToken`, `serviceTier` in Discovery; `UsageMetadata` adds `serviceTier`; `GenerateContentResponse` adds `modelStatus`.
  - `Part` adds `toolCall`, `toolResponse`, `audioTranscription`, `mediaProcessing`, `speechMetadata`, `documentMetadata`, `spreadsheetMetadata`, `audioMetadata`, `mediaResolution` in Discovery & `go-genai/types.go:1919-1948`.
  - `Blob` and `FileData` add `displayName`; `FunctionResponsePart` adds `fileData` (`FunctionResponseFileData`).

### 3.2 `GenerateContentRequest`
Sources: [google-generative_service.proto:166-242](./google-generative_service.proto#L166-L242), Discovery `GenerateContentRequest`, agy-byom `internal/protocol/gemini.go:84-94`.

| JSON Field | Type | Required | Notes |
|---|---|---|---|
| `model` | `string` | Path / Optional in body | Format `models/{model}` (`proto:170`). Usually omitted or echoed when in URL path. |
| `systemInstruction` | `Content` | No | Developer system prompt (`proto:180`; text only). Also tolerate `system_instruction`. |
| `contents` | `Content[]` | Yes | Conversation history + latest turn (`proto:189`). |
| `tools` | `Tool[]` | No | Declared functions / built-in tools (`proto:201`). |
| `toolConfig` | `ToolConfig` | No | Controls function calling mode & retrieval (`proto:207`). |
| `safetySettings` | `SafetySetting[]` | No | Safety filter thresholds (`proto:226`). |
| `generationConfig` | `GenerationConfig` | No | Sampling, output limits, structured output, thinking config (`proto:230`). |
| `cachedContent` | `string` | No | `cachedContents/{id}` (`proto:236`). |
| `labels` | `map<string,string>` | No | Discovery addition. |
| `store` | `boolean` | No | Discovery addition. |
| `continuationToken` | `string` (base64) | No | Discovery addition (resumes `FinishReason: CONTINUATION`). |
| `serviceTier` | `string` | No | Discovery addition: `unspecified`, `standard`, `flex`, `priority`. |
| `sessionId` | `string` | No | Observed Antigravity client field (`gemini.go:85`). |

### 3.3 `Content` & `Part`
Sources: [google-content.proto:84-151](./google-content.proto#L84-L151), Discovery `Content` & `Part`, `go-genai/types.go:1889-2064`.

**`Content`:**
- `role` (`string`, optional): `"user"` or `"model"` (`proto:89`; defaults to `"user"` if omitted per `go-genai/types.go:2061-2062`). Note: `google-content.proto:335` references `"function"` in older documentation, whereas live Gemini 3/4 docs send `functionResponse` inside `"role": "user"` (`thought-signatures.md:289-300`), and Antigravity clients occasionally omit `role` or tag `functionResponse` turns with `"role": "model"` (`translate_req.go:220`).
- `parts` (`Part[]`): Ordered content parts.

**`Part`:**
A `Part` contains one `data` oneof variant plus optional metadata and thinking fields:

| JSON Field | Type | Notes |
|---|---|---|
| `text` | `string` | Plain text or thought summary text (`proto:106`). |
| `inlineData` | `Blob` | Inline base64 media (`proto:109`). |
| `functionCall` | `FunctionCall` | Model-predicted tool invocation (`proto:114`). |
| `functionResponse` | `FunctionResponse` | Client-supplied tool execution result (`proto:120`). |
| `fileData` | `FileData` | URI-referenced media (`proto:123`). |
| `executableCode` | `ExecutableCode` | `{language: "PYTHON", code: string}` (`proto:126, 235-250`). |
| `codeExecutionResult` | `CodeExecutionResult` | `{outcome: "OUTCOME_OK"\|"OUTCOME_FAILED"\|"OUTCOME_DEADLINE_EXCEEDED", output: string}` (`proto:129, 256-280`). |
| `toolCall` / `toolResponse` | object | Discovery additions for server-side tool invocations. |
| `thought` | `boolean` | `true` if this part is model reasoning/thought (`proto:140`). |
| `thoughtSignature` | `string` (base64 `bytes`) | Opaque cryptographic signature (`proto:144`). **Must be valid standard base64.** |
| `videoMetadata` | `VideoMetadata` | `{startOffset, endOffset, fps}` (`proto:136, 215-227`). |
| `partMetadata` | `object` (`Struct`) | Custom agent key-value metadata (`proto:150`). |
| `mediaResolution`, `mediaProcessing`, `audioMetadata`, `documentMetadata`, `spreadsheetMetadata`, `speechMetadata`, `audioTranscription` | various | Discovery & `go-genai/types.go:1932-1948` additions. |

> **Subtle Wire Gotcha (`go-genai/types.go:2039-2054`):**
> `keepEmptyTextOnThoughtSignaturePart`: When a `Part` carries `thoughtSignature` without any other `data` field (e.g., an empty final chunk carrying only a signature on a non-tool response), Go's `omitempty` drops `"text": ""`, which can cause the API to reject a signature-only `Part` with no `data` oneof field. `go-genai` explicitly re-injects `"text": ""` in that case (never on `functionCall` parts).

### 3.4 `thought` & `thoughtSignature` Rules
Sources: [google-content.proto:140-144](./google-content.proto#L140-L144), `thought-signatures.md?generate-content=true` (`lines 18-140, 554-567, 864-915`).

- **`thought: true`**: Marks reasoning/thought parts in `candidates[].content.parts[]` when `thinkingConfig.includeThoughts` is enabled. On ingress to non-Google models (DeepSeek), `Part`s with `thought: true` are generally ignored/stripped when rebuilding assistant `content` unless replaying intra-turn `reasoning_content` (see DeepSeek spec for exact intra-turn rules).
- **`thoughtSignature` on `functionCall` parts (Gemini 3/4 strict validation):**
  - Single `functionCall`: carries `thoughtSignature`.
  - Parallel `functionCall`s in one `Content`: **only the first** `functionCall` part carries `thoughtSignature`; subsequent parallel `functionCall`s omit it.
  - Sequential multi-step tool loop within the current turn (all model `Content` items after the most recent `user` non-`functionResponse` turn): the **first** `functionCall` part in each model step **must** include `thoughtSignature`, or Google returns `HTTP 400 INVALID_ARGUMENT` (`"Function call <name> in the <idx>. content block is missing a thought_signature."`).
  - Interleaving parallel `FC1+sig, FR1, FC2, FR2` instead of `FC1+sig, FC2, FR1, FR2` returns `HTTP 400`.
- **Official Dummy/Placeholder Bypass (`thought-signatures.md:864-876`):**
  - Google documents `"skip_thought_signature_validator"` (and `"context_engineering_is_the_way_to_go"`) as valid bypass sentinels for traces transferred from non-Gemini models.
  - **Base64 requirement (`gemini.go:14-18`):** Because protobuf `bytes` unmarshals into `[]byte` in Go (`go-genai/types.go:1915`, Antigravity's Go protobuf client), raw `"skip_thought_signature_validator"` fails with `illegal base64 data`. Gateways MUST emit standard base64 `"c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="` (`PlaceholderThoughtSignature`). See Section 4.4.

### 3.5 `FunctionCall`, `FunctionResponse`, `InlineData` (`Blob`), `FileData`
Sources: [google-content.proto:173-212, 585-659](./google-content.proto#L173-L212), Discovery, `go-genai/types.go:1530-1772`.

- **`FunctionCall`**:
  - `id` (`string`, optional): unique call identifier for matching `FunctionResponse.id`.
  - `name` (`string`, required): `[a-zA-Z0-9_-]`, max `64` chars in proto (`proto:592`), `128` in Discovery/`go-genai`.
  - `args` (`object` / `google.protobuf.Struct`, optional): **Wire gotcha:** must never serialize as JSON `null` (use `{}` when empty, as `args: null` trips Antigravity's `"expected a JSON object, got null"` validator; agy-byom `internal/protocol/translate_resp.go:380-395`).
- **`FunctionResponse`**:
  - `id` (`string`, optional): matches `FunctionCall.id`. (When Antigravity/legacy clients omit `id`, correlate FIFO by `name` against pending `FunctionCall`s; agy-byom `internal/protocol/openai.go:250-260`).
  - `name` (`string`, required).
  - `response` (`object` / `google.protobuf.Struct`, required): arbitrary JSON object (`"output"`, `"result"`, `"error"` conventions; `proto:634-638`).
  - `parts` (`FunctionResponsePart[]`, optional): multimodal parts `{inlineData: {mimeType, data, displayName?}}` or `{fileData: {mimeType, fileUri, displayName?}}` (Discovery).
  - `willContinue` (`bool`, optional) and `scheduling` (`SCHEDULING_UNSPECIFIED`, `SILENT`, `WHEN_IDLE`, `INTERRUPT`, optional) — `NON_BLOCKING` Bidi calls only (`proto:645-658`).
- **`InlineData` (`Blob`)**:
  - `mimeType` (`string`, required): IANA MIME type (e.g., `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `audio/*`, `video/*`, `application/pdf`).
  - `data` (`string`, base64 `bytes`, required).
  - `displayName` (`string`, optional; Discovery).
- **`FileData`**:
  - `mimeType` (`string`, optional in proto, required in `go-genai`).
  - `fileUri` (`string`, required).
  - `displayName` (`string`, optional; Discovery).

### 3.6 `Tool`, `FunctionDeclaration` (`parameters` vs `parametersJsonSchema`), & `ToolConfig`
Sources: [google-content.proto:289-580, 665-746](./google-content.proto#L289-L580), Discovery, agy-byom `internal/protocol/gemini.go:140-167`, agy-byom `internal/protocol/translate_req.go:509-564`.

- **`Tool`**:
  - `functionDeclarations` (`FunctionDeclaration[]`, max `512` in `go-genai/types.go:2953`).
  - Built-in Google tools (cannot be executed by DeepSeek; ignore or reject cleanly if unsupported): `googleSearchRetrieval`, `codeExecution`, `googleSearch`, `computerUse`, `urlContext`, `fileSearch`, `googleMaps`, Discovery `mcpServers`.
- **`FunctionDeclaration`**:
  - `name` (`string`, required): `a-z, A-Z, 0-9, _, :, ., -`, max `64` (`proto:532`) or `128` (Discovery).
  - `description` (`string`, required in proto, optional in `go-genai`).
  - **`parameters` vs `parametersJsonSchema` (mutually exclusive, `proto:561`)**:
    - `parameters` (`Schema`): Legacy Gemini OpenAPI 3.03 subset using **UPPERCASE `Type` enums** (`STRING`, `NUMBER`, `INTEGER`, `BOOLEAN`, `ARRAY`, `OBJECT`, `NULL`; `proto:32-56`), `nullable` (`bool`), `propertyOrdering` (`string[]`), `anyOf` (`Schema[]`), and **string-encoded `int64` limits** (`minItems`, `maxItems`, `minLength`, `maxLength`, `minProperties`, `maxProperties`).
    - `parametersJsonSchema` (`any` / `google.protobuf.Value`): Standard JSON Schema object (`{"type": "object", "properties": ..., "additionalProperties": false, "required": [...]}`).
    - **Gateway normalization rule:** Prefer `parametersJsonSchema` when non-empty, else fall back to `parameters` (`gemini.go:153-158`). Recursively lowercase `type`, parse stringified `int64` constraint keywords to integers, strip `$schema`, and ensure `"type": "object"` has `"properties": {}` when absent (`translate_req.go:509-564`).
  - `response` (`Schema`) / `responseJsonSchema` (`any`, mutually exclusive with `response`).
  - `behavior` (`UNSPECIFIED`, `BLOCKING`, `NON_BLOCKING`; Bidi only).
- **`ToolConfig`**:
  - `functionCallingConfig`:
    - `mode`: `MODE_UNSPECIFIED` | `AUTO` (default) | `ANY` (force a function call) | `NONE` (disable function calls) | `VALIDATED` (auto or tool call, constrained decoding).
    - `allowedFunctionNames` (`string[]`): only valid when `mode` is `ANY` or `VALIDATED` (`proto:501`).
  - `retrievalConfig`: `{latLng: {latitude, longitude}, languageCode}`.
  - `includeServerSideToolInvocations` (`bool`, Discovery).

### 3.7 `GenerationConfig` & `ThinkingConfig`
Sources: [google-generative_service.proto:297-555](./google-generative_service.proto#L297-L555), Discovery `GenerationConfig` & `ThinkingConfig`, `go-genai/types.go:3047-3055`.

- **`GenerationConfig` fields**:
  - `candidateCount` (`int32`, default `1`)
  - `stopSequences` (`string[]`, up to `5`)
  - `maxOutputTokens` (`int32`)
  - `temperature` (`float`, `[0.0, 2.0]`)
  - `topP` (`float`), `topK` (`int32`), `seed` (`int32`)
  - `presencePenalty` (`float`), `frequencyPenalty` (`float`)
  - `responseMimeType` (`string`: `text/plain`, `application/json`, `text/x.enum`)
  - `responseSchema` (`Schema`, deprecated in Discovery), `_responseJsonSchema` (`proto:464`, deprecated), `responseJsonSchema` (`proto:471`, `response_json_schema_ordered` / Discovery)
  - `responseLogprobs` (`bool`), `logprobs` (`int32` `[0, 20]`)
  - `responseModalities` (`MODALITY_UNSPECIFIED`, `TEXT`, `IMAGE`, `AUDIO`)
  - `speechConfig`, `imageConfig`, `mediaResolution` (`MEDIA_RESOLUTION_UNSPECIFIED`, `LOW`, `MEDIUM`, `HIGH`), `enableEnhancedCivicAnswers`
  - Discovery additions: `responseFormat`, `translationConfig`, `audioTranscriptionConfig`, `enableAffectiveDialog`
  - `thinkingConfig` (`ThinkingConfig`)
- **`ThinkingConfig` fields**:
  - `includeThoughts` (`bool`): whether thought summaries (`Part.thought = true`) are returned.
  - `thinkingBudget` (`int32`): explicit thinking token budget.
  - `thinkingLevel` (`string` enum in Discovery & `go-genai`, absent from `master` `.proto`): `THINKING_LEVEL_UNSPECIFIED`, `MINIMAL`, `LOW`, `MEDIUM`, `HIGH`, `XHIGH`.

### 3.8 `GenerateContentResponse`, `Candidate`, `FinishReason`, & `UsageMetadata`
Sources: [google-generative_service.proto:591-810](./google-generative_service.proto#L591-L810), Discovery, `go-genai/types.go:464-530, 3923-4131`.

- **`GenerateContentResponse`**:
  - `candidates` (`Candidate[]`)
  - `promptFeedback` (`{blockReason: BLOCK_REASON_UNSPECIFIED|SAFETY|OTHER|BLOCKLIST|PROHIBITED_CONTENT|IMAGE_SAFETY, safetyRatings[]}`)
  - `usageMetadata` (`UsageMetadata`)
  - `modelVersion` (`string`)
  - `responseId` (`string`)
  - `modelStatus` (`{message, modelStage, retirementTime}`, Discovery)
- **`Candidate`**:
  - `index` (`int32`, 0-based)
  - `content` (`Content` with `role: "model"` and `parts[]`)
  - `finishReason` (`FinishReason`, omitted on non-final streaming chunks)
  - `finishMessage` (`string`, optional detail when `finishReason` is set)
  - `safetyRatings`, `citationMetadata`, `tokenCount` (`int32`), `groundingAttributions`, `groundingMetadata`, `avgLogprobs` (`double`), `logprobsResult`, `urlContextMetadata`
  - `continuationToken` (`string`/base64, Discovery — set when `finishReason == "CONTINUATION"`)
- **`FinishReason` enum values**:
  - Proto ([google-generative_service.proto:689-748](./google-generative_service.proto#L689-L748)): `FINISH_REASON_UNSPECIFIED`, `STOP`, `MAX_TOKENS`, `SAFETY`, `RECITATION`, `LANGUAGE`, `OTHER`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `MALFORMED_FUNCTION_CALL`, `IMAGE_SAFETY`, `IMAGE_PROHIBITED_CONTENT`, `IMAGE_OTHER`, `NO_IMAGE`, `IMAGE_RECITATION`, `UNEXPECTED_TOOL_CALL`, `TOO_MANY_TOOL_CALLS`.
  - Discovery & `go-genai` additions (`types.go:513-529`): `MISSING_THOUGHT_SIGNATURE`, `MALFORMED_RESPONSE`, `ESCALATION`, `PUP_LIMITED_DISABLED`, `CONTINUATION` (and Vertex-only `MODEL_ARMOR`).
- **`UsageMetadata`** ([google-generative_service.proto:628-668](./google-generative_service.proto#L628-L668), Discovery `UsageMetadata`):
  - `promptTokenCount` (`int32`): **Total effective prompt tokens, INCLUDING `cachedContentTokenCount`** (`proto:629-631`).
  - `cachedContentTokenCount` (`int32`): Cached subset of `promptTokenCount`.
  - `candidatesTokenCount` (`int32`): Generated non-thought output tokens across candidates.
  - `toolUsePromptTokenCount` (`int32`): Tokens in tool-use prompt inputs.
  - `thoughtsTokenCount` (`int32`): Thinking tokens for reasoning models.
  - `totalTokenCount` (`int32`): Sum of `promptTokenCount + candidatesTokenCount + toolUsePromptTokenCount + thoughtsTokenCount` (Discovery `UsageMetadata` & `go-genai/types.go:4003-4005`). *(Gotcha: OpenAI/DeepSeek `completion_tokens` includes reasoning tokens, so when mapping from OpenAI `usage`, avoid double-counting `thoughtsTokenCount` on top of `candidatesTokenCount` inside `totalTokenCount` — either subtract reasoning tokens from `candidatesTokenCount` or keep `totalTokenCount = promptTokenCount + completionTokens`.)*
  - Modality breakdown arrays: `promptTokensDetails`, `cacheTokensDetails`, `candidatesTokensDetails`, `toolUsePromptTokensDetails` (`ModalityTokenCount { modality: TEXT|IMAGE|VIDEO|AUDIO|DOCUMENT, tokenCount: int32 }`), plus Discovery `serviceTier`.

### 3.9 Gemini Error Object
Sources: `https://aistudio.google.com/docs/api-errors.md?generate-content=true`, Discovery `Status`, `go-genai/api_client.go:578-624`, agy-byom `internal/server/proxy.go:1068-1089`.

```json
{
  "error": {
    "code": 400,
    "message": "API key not valid. Please pass a valid API key.",
    "status": "INVALID_ARGUMENT",
    "details": []
  }
}
```

Standard HTTP -> gRPC `status` mappings (`api-errors.md:19-30`, `proxy.go:1070-1081`):
- `400`: `INVALID_ARGUMENT` (or `FAILED_PRECONDITION`)
- `402`: `RESOURCE_EXHAUSTED`
- `403`: `PERMISSION_DENIED`
- `404`: `NOT_FOUND`
- `429`: `RESOURCE_EXHAUSTED`
- `499`: `CANCELLED`
- `500`: `INTERNAL`
- `503`: `UNAVAILABLE`
- `504`: `DEADLINE_EXCEEDED`

Mid-stream errors in `go-genai` (`api_client.go:511-519`): if an SSE `data:` JSON chunk contains `"error": {...}`, `go-genai` parses it as `APIError` and yields an error from the stream iterator.

### 3.10 Streaming Wire Framing: SSE (`?alt=sse`) vs. JSON Array Fallback (`alt!=sse`)
Sources: `go-genai/models.go:4399`, `go-genai/api_client.go:494-567, 656-678`, agy-byom `internal/server/proxy.go:105-111, 320-381, 881-938`.

1. **SSE mode (`POST .../models/{model}:streamGenerateContent?alt=sse` or `Accept: text/event-stream`):**
   - Response headers: `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`.
   - Event framing: each chunk is a single-line JSON-encoded `GenerateContentResponse` framed as:
     ```text
     data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Hello"}]}}]}

     ```
     followed by `\n\n` (note `go-genai` splits events on `\n\n` or `\r\n\r\n`).
   - **CRITICAL GOTCHA — NO `[DONE]` sentinel in Gemini SSE!**
     Unlike OpenAI SSE, `go-genai/api_client.go:501-510` switches on `case "data":` and immediately calls `json.Unmarshal(data, &respRaw)` **without** checking for `[DONE]`. Emitting `data: [DONE]\n\n` causes official Go GenAI SDK clients to fail with a JSON unmarshal error on the last event! End the stream cleanly by closing the HTTP chunked body after the final `finishReason` + `usageMetadata` chunk.
2. **JSON array fallback (`alt!=sse`, e.g. `alt` omitted and `Accept` does not request `text/event-stream`):**
   - Response headers: `Content-Type: application/json`, `Cache-Control: no-cache`, `Connection: keep-alive`.
   - Body framing: streams a valid JSON array incrementally:
     - Write `[` before first chunk,
     - Write `,\n` before each subsequent marshaled `GenerateContentResponse`,
     - Write `]` after the final chunk (`proxy.go:337-376, 897-934`).

---

## 4. Antigravity 2.0 CloudCode / AICode / gRPC Wire Contract

### 4.1 Augmented Endpoints vs. Strict Approach A Policy
Sources: agy-byom `internal/server/cloudcode.go:81-91, 178-200, 357-654`, agy-byom `internal/server/server.go:199-228`, agy-byom `docs/ARCHITECTURE.md:28-34`.

- **CloudCode base upstreams:** `https://daily-cloudcode-pa.googleapis.com` (primary), `https://cloudcode-pa.googleapis.com` (fallback) (`cloudcode.go:20-23, 52-67`). Matches `/v1internal:*` and `/v1internal/*` (`cloudcode.go:81-83`).
- **AICode base upstream:** `https://aicode.googleapis.com` (`cloudcode.go:23, 43-50`). Matches `/v1alpha:*`, `/v1alpha/*`, `/v1beta:*`, `/v1main:*`, `/v1main/*` (`cloudcode.go:85-91`).

Only **1–3 metadata endpoints** are JSON-augmented (all other endpoints pass through byte-for-byte):
1. **`POST /v1internal:fetchAvailableModels` (Required):**
   - Calls upstream with the client's OAuth `Authorization` header (gzip-decoded if upstream sent `Content-Encoding: gzip`, `cloudcode.go:232, 939-958`), runs `InjectBYOMModelsIntoCatalog`, and returns updated JSON (stripping upstream `Content-Encoding` since body was re-encoded, `cloudcode.go:254-257`).
   - If upstream returns non-200 (`resp.StatusCode != 200`), copy upstream headers and body verbatim without modification (`cloudcode.go:222-227`).
2. **Optional Orchestrator Role Injection (ONLY for accounts that already have Orchestrator — NO free-tier unlock bypasses!):**
   - `POST /v1internal:listExperiments` (CloudCode Mendel flags: `flags[]`, `cloudcode.go:185-188, 557-560`).
   - `GET /v1alpha:fetchConfig` (AICode Mendel flags used by CCPA accounts: `experimentConfig.experimentFlags[]`, `cloudcode.go:195-198, 565-573`).
   - **Reference `agy-byom` behavior (`cloudcode.go:487-501, 589-654`):**
     - Looks up Mendel flag `"orchestrator-model-roles"` whose `stringValue` is JSON `{"orchestrators": [...], "executors": [...]}`.
     - Note that `agy-byom` includes an opt-in `UnlockOrchestrator` feature (`cloudcode.go:487-501, 631-637`) that synthesizes `gemini-pro-orchestrator` in `fetchAvailableModels` and prepends BYOM models ahead of native models even when the flag was missing.
   - **Approach A Invariant (NO free-tier unlock bypasses):**
     - **DO NOT** inject `gemini-pro-orchestrator` into `/v1internal:fetchAvailableModels` and **DO NOT** create a synthetic `orchestrator-model-roles` flag if the upstream account's response does not already include Orchestrator / `orchestrator-model-roles`!
     - If `orchestrator-model-roles` IS already present in `/v1internal:listExperiments` or `/v1alpha:fetchConfig`, append the enabled DeepSeek `byom/<alias>` keys to `orchestrators` and/or `executors` (preserving existing native entries first). Otherwise leave experiments/config untouched (or pass those two endpoints through untouched).

### 4.2 Exact CloudCode Catalog Entry Format (`FetchAvailableModelsResponse`)
Sources: agy-byom `internal/server/cloudcode.go:357-505, 656-835`, agy-byom `internal/server/cloudcode_test.go:18-142, 631-676`.

1. **Placeholder Enum Slots (`MODEL_PLACEHOLDER_M334`..`M365`):**
   - Scan `doc["models"]` values for existing `"model"` strings to build `usedSlots`, then allocate unused `"MODEL_PLACEHOLDER_M334"` through `"MODEL_PLACEHOLDER_M365"` (`32` slots max, `cloudcode.go:364-384`).
2. **Thinking Effort Variants & `groupedModels`:**
   - Base key is `"byom/<alias>"` (`cloudcode.go:404`).
   - Supported Antigravity picker effort specs (`cloudcode.go:666-671`):
     - `low` (`"Low"`, `thinkingLevel: 1`)
     - `medium` (`"Medium"`, `thinkingLevel: 2`)
     - `high` (`"High"`, `thinkingLevel: 3`)
     - `xhigh` (`"Extra"`, `thinkingLevel: 4`)
     - Note `defaultThinkingLevelNum` maps `"minimal"|"low" -> 1`, `"medium" -> 2`, `"xhigh"|"max" -> 4`, default `"high" -> 3` (`cloudcode.go:694-705`).
   - If `doc["groupedModels"]` exists and is non-empty, AND the model has `reasoning: true` with `len(levels) > 1` (`cloudcode.go:386-387, 407-462`):
     - Create one entry in `doc["models"]` per effort level at key `"byom/<alias>-<suffix>"` with `displayName: "<Name> (<Display>)"` and `modelUrl: "gemini-api://<id>@<suffix>"`.
     - Create group entry in `doc["groupedModels"]["byom/<alias>"]`:
       ```json
       {
         "displayName": "DeepSeek V4.1 Flash",
         "defaultThinkingSuffix": "high",
         "supportedThinkingLevels": [
           {"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
           {"thinkingSuffix": "high", "thinkingDisplayName": "High"}
         ]
       }
       ```
   - Otherwise (non-reasoning or single-level or `groupedModels` absent): create single entry at `doc["models"]["byom/<alias>"]` (`cloudcode.go:463-474`).
3. **Catalog Model Entry Fields (`buildCatalogModelEntry`, `cloudcode.go:707-766`):**
   ```json
   {
     "model": "MODEL_PLACEHOLDER_M334",
     "displayName": "DeepSeek V4.1 Flash (High)",
     "modelUrl": "gemini-api://deepseek-flash@high",
     "maxTokens": 1040000,
     "maxOutputTokens": 65536,
     "recommended": true,
     "supportsThinking": true,
     "supportsThoughtCirculation": true,
     "supportsImages": true,
     "supportsVideo": false,
     "supportsPdf": false,
     "supportedMimeTypes": {
       "text/plain": true,
       "image/png": true,
       "image/jpeg": true,
       "image/webp": true,
       "image/gif": true
     },
     "apiProvider": "API_PROVIDER_GOOGLE_GEMINI",
     "modelProvider": "MODEL_PROVIDER_GOOGLE",
     "toolFormatterType": "TOOL_FORMATTER_TYPE_NONE",
     "quotaInfo": { "remainingFraction": 1.0 },
     "thinkingLevel": 3
   }
   ```
   - **Critical `maxTokens` + `40000` host reserve invariant (`cloudcode.go:724-735`):** Antigravity triggers conversation compaction at `maxTokens - max(maxOutputTokens, 40000)`. Therefore set `catalogMaxTok = contextWindow + max(maxOutputTokens, 40000)` so the host never compacts prematurely!
   - `thinkingLevel` is omitted when `supportsThinking == false` (`cloudcode.go:762-764`).
   - `supportedMimeTypes`: always `"text/plain": true`; add `"image/png"`, `"image/jpeg"`, `"image/webp"`, `"image/gif"` when `supportsImages` is true; add `"video/mp4": true` when `supportsVideo` is true (`cloudcode.go:711-722`).
4. **`agentModelSorts` (`cloudcode.go:768-827`):**
   - Locate the sort object in `doc["agentModelSorts"]` whose `displayName` equals `"Recommended"` (case-insensitive; default index `0`, or create `Recommended -> Models` if empty/missing).
   - Append the injected model keys to `groups[0].modelIds` (deduplicated).
   - **Default effort ordering (`cloudcode.go:448-455`, `cloudcode_test.go:670-675`):** Put the configured default effort key (e.g. `byom/deepseek-flash-high`) **first** in the group's added keys so Antigravity selects that effort level by default in the picker.

### 4.3 Byte-for-Byte Passthrough Contract (Native Google/Claude & Voice gRPC)
Sources: agy-byom `internal/server/cloudcode.go:52-79, 178-200, 260-352, 837-937`, agy-byom `internal/server/server.go:54-95`, agy-byom `internal/server/tls.go:14-130`, agy-byom `internal/antigravity/localcerts.go:45-245`, agy-byom `internal/server/proxy.go:995-1066`, agy-byom `cmd/agy-byom/main.go:136-152`.

1. **Zero JSON unmarshal/remarshal on native traffic:**
   - All native Google/Claude CloudCode/AICode requests and native Gemini API requests carrying real Google credentials bypass JSON decoding/re-encoding completely and forward raw request/response bytes verbatim (`cloudcode.go:260-308`, `proxy.go:1029-1066`).
   - *(Note on `agy-byom` vs Approach A: `agy-byom` runs `sanitizeCloudCodeRequestBody` on CloudCode `:generateContent`/`:streamGenerateContent`/`:countTokens` ONLY to strip legacy `agy-*-sig-v1:` markers and returns untouched bytes whenever absent [`cloudcode.go:111-143`]. Because Deepseekagy never emits synthetic signatures, native bodies always pass through untouched byte-for-byte — or optionally keep the exact same fail-open prefix guard if migrating from `agy-byom` transcripts.)*
2. **`http.Transport{DisableCompression: true}` (Critical Go `net/http` invariant):**
   - Verified via `go doc net/http.Transport`: when `DisableCompression` is `false` (Go's default), if the inbound request has no `Accept-Encoding` header, Go's `Transport` silently injects `Accept-Encoding: gzip`, transparently gunzips the response body, and **deletes** `Content-Encoding` and `Content-Length` from `resp.Header`.
   - Note that `agy-byom/internal/server/server.go:58-64` did not set `DisableCompression: true` on `s.httpClient.Transport` (even though `cloudcode.go:310, 843` sets `preserveEncoding=true`).
   - **Requirement for Deepseekagy:** Set `DisableCompression: true` on the passthrough `http.Transport` AND pass `preserveEncoding=true` in `copyForwardHeaders` (do not strip `Accept-Encoding`) and `stripEncoding=false` in `copyResponseHeaders` (do not strip `Content-Encoding`) so compressed/uncompressed bytes and headers pass through unmodified. (Explicitly gunzip in memory ONLY on the 1–3 augmented metadata endpoints when `Content-Encoding: gzip` is present.)
3. **Hop-by-hop header stripping (`cloudcode.go:837-850, 924-937`):**
   - Strip hop-by-hop headers on request forward: `host`, `connection`, `keep-alive`, `proxy-connection`, `content-length`, `transfer-encoding`, `upgrade`, `te` (`copyForwardHeaders` skips `te` per `cloudcode.go:840`, while Go's HTTP/2 `http.Transport` handles `te: trailers` natively for gRPC, verified in `grpc_tls_test.go:138`).
   - Strip on response copy: `connection`, `content-length`, `transfer-encoding`.
   - Loopback browser/CSRF guard (agy-byom `internal/server/browserguard.go:20-82`, agy-byom `internal/server/server.go:199-228`): requests carrying `Origin` or `Sec-Fetch-Site` must target a loopback `Host` and pass origin checks (`same-origin`, `vscode-file`, or `vscode-webview`); non-browser CLI/IDE/Electron clients sending neither header skip the `Host` check (important when clients connect with TLS SNI / `Host: googleapis.com`).
4. **Timeouts & Streaming Flush:**
   - Inbound `http.Server`: `WriteTimeout: 0` (`main.go:142-143`) so SSE streams and gRPC streams are never terminated; `ReadHeaderTimeout: 15s`, `IdleTimeout: 120s`.
   - Outbound `http.Client`: `Timeout: 0`, `Transport.ForceAttemptHTTP2: true`, `Transport.ResponseHeaderTimeout: 120s-300s` (`server.go:54-64`).
   - Streaming copy loop (`cloudcode.go:292-307`, `proxy.go:1050-1065`): `16 KiB` buffer calling `flusher.Flush()` immediately after every `w.Write(buf[:n])`.
5. **Dual HTTP + TLS Loopback Listener & Local CA Bundle (for `voice-rap` gRPC):**
   - Antigravity's voice channel (`google.internal.cloud.code.v1internal.VoiceService/StreamVoice` or `google.gca.aicode.v1alpha.*`, `Content-Type: application/grpc`) requires **HTTP/2 over TLS** on the same loopback port as plain HTTP (`tls.go:16-130`, `grpc_tls_test.go:20-179`).
   - `WrapDualListener`: accepts TCP connections and spawns `sniffAndDispatch` per connection (5s read deadline so slow clients do not stall `Accept`), reads 1 byte: if `0x16` (TLS ClientHello), wraps in `tls.Server(prefixedConn, tlsCfg)` with `MinVersion: tls.VersionTLS12` and `NextProtos: []string{"h2", "http/1.1"}`; otherwise returns `prefixedConn` as plain HTTP (`tls.go:78-130`).
   - `EnsureLocalCerts` (`localcerts.go:48-245`): generates ECDSA P-256 Root CA (`ca.crt`, `ca.key` `0600`, 10-year validity) + leaf cert (`server.crt`, `server.key` `0600`, 825-day validity, SANs `IP: 127.0.0.1`, `IP: ::1`, `DNS: localhost`) and builds `ca-bundle.pem` (`0644`) by concatenating the system CA bundle (checked from `SSL_CERT_FILE`, then `/etc/ssl/cert.pem` on macOS and standard Linux paths) + `ca.crt`. Export `SSL_CERT_FILE=<bundlePath>` to Antigravity so gRPC trusts both loopback TLS and real Google endpoints.
   - `handleGRPCUpstreamPassthrough` (`cloudcode.go:861-922`): clears per-stream deadlines via `http.NewResponseController(w).SetReadDeadline(time.Time{})` & `SetWriteDeadline(time.Time{})`, forwards `r.Body` directly with `req.ContentLength = -1` (never `io.ReadAll` — preserves full-duplex streaming!), flushes response frames immediately, and copies `resp.Trailer` (`Grpc-Status`, `Grpc-Message`) via `w.Header().Add(http.TrailerPrefix+k, v)`.
6. **`daily-cloudcode-pa` -> `cloudcode-pa` Per-Request Fallback (`cloudcode.go:52-72, 315-351`, `cloudcode_test.go:537-607`):**
   - CloudCode upstream slice is always `["https://daily-cloudcode-pa.googleapis.com", "https://cloudcode-pa.googleapis.com"]`.
   - Retry next upstream ONLY on network error or HTTP `401`, `403`, `404`, or `>= 500` (`cloudcode.go:333`).
   - **Never pin `cloudcode-pa` as preferred (`cloudcode.go:69-72`):** a fallback on one endpoint must never downgrade subsequent `/v1internal:fetchAvailableModels` calls to legacy prod catalogs.
   - Note: gRPC streaming passthrough (`cloudcode.go:871`) dials `upstreams[0]` only because live `r.Body` cannot be replayed on retry.
7. **Native Gemini Routing Guard (`proxy.go:61-69, 995-1027`):**
   - Requests targeting `/v1beta/models/...` for a model NOT in the gateway's DeepSeek config:
     - If carrying a real Google credential (`x-goog-api-key`, `?key=`, or `Authorization: Bearer ...` != `"agy-byom-local"`) -> passthrough byte-for-byte to `https://generativelanguage.googleapis.com`.
     - If model starts with `gemini-` and carries only `"agy-byom-local"` -> reject with `404 NOT_FOUND` Gemini error (`proxy.go:66-69, 995-1007`); never misroute native `gemini-*` names to DeepSeek.

### 4.4 Exact `thoughtSignature` Invariant
Sources: agy-byom `internal/protocol/gemini.go:9-37`, agy-byom `docs/ARCHITECTURE.md:85-92`, agy-byom `internal/protocol/translate_test.go:250-492`.

- **Required constant:**
  ```go
  const PlaceholderThoughtSignature = "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="
  ```
  This is `base64.StdEncoding.EncodeToString([]byte("skip_thought_signature_validator"))`.
- **Two non-negotiable rules:**
  1. **Emit `PlaceholderThoughtSignature` on every `functionCall` `Part`** returned from DeepSeek (both unary and streamed, e.g., agy-byom `internal/protocol/openai.go:398, 569`). Because Go protobuf / Antigravity unmarshals `Part.thoughtSignature` into `[]byte`, raw ASCII strings like `"skip_thought_signature_validator"` fail with `illegal base64 data` (`ARCHITECTURE.md:88`).
  2. **NEVER smuggle foreign blobs in `thoughtSignature`:** Do not encode DeepSeek, OpenAI, or Anthropic signatures/reasoning tokens inside `Part.thoughtSignature` (`ARCHITECTURE.md:86-89`). If Antigravity switches mid-session from DeepSeek back to a native Gemini model (e.g., Orchestrator/Executor handoff or user picker switch), Google rejects any foreign blob with `HTTP 400 INVALID_THOUGHT_SIGNATURE ("Corrupted thought signature.")`, whereas `PlaceholderThoughtSignature` decodes to Google's documented bypass string `"skip_thought_signature_validator"`.
  - Keep reasoning parts (`Part{Text: ..., Thought: true}`) without synthetic `thoughtSignature` (`openai.go:390, 497`).

### 4.5 macOS `/Applications/Antigravity 2.app` Launcher Env Vars & Child Terminal Scrubbing
Sources: `/Applications/Antigravity 2.app/Contents/Info.plist`, agy-byom `internal/antigravity/envhook.go:114-248, 309-379`, agy-byom `internal/antigravity/envhook_test.go:88-185`, agy-byom `cmd/agy-byom/main.go:512-517`.

- **Verified `/Applications/Antigravity 2.app` Bundle Metadata:**
  - `CFBundleIdentifier`: `com.google.antigravity`
  - `CFBundleName` / `CFBundleDisplayName`: `Antigravity`
  - `CFBundleShortVersionString`: `2.38.0`
  - `CFBundleExecutable`: `/Applications/Antigravity 2.app/Contents/MacOS/Antigravity`
  - `NSAppTransportSecurity`: `NSAllowsArbitraryLoads: true`, `NSAllowsLocalNetworking: true`, explicit HTTP exceptions for `127.0.0.1` and `localhost`
  - `NSMicrophoneUsageDescription`: `"Antigravity needs access to your microphone for Voice mode."`
- **Core Gateway Env Vars (for Desktop App 2.0):**
  - `CLOUD_CODE_URL=http://127.0.0.1:<port>`
  - `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:<port>`
  - `AICODE_ENDPOINT_URL=http://127.0.0.1:<port>`
  - `GEMINI_API_KEY=agy-byom-local` (placeholder only when unset or already `agy-byom-local`; never overwrite a user's real `GEMINI_API_KEY`)
  - `SSL_CERT_FILE=<configDir>/certs/ca-bundle.pem` (system CA + local CA bundle for `voice-rap` TLS)
- **Additional Shell-Hook & MCP Restore Env Vars (`envhook.go:184-241`):**
  - Launch-resolution detection: `ANTIGRAVITY_RESOLVING_ENVIRONMENT=1` (Desktop App) or `VSCODE_RESOLVING_ENVIRONMENT=1` with `"Antigravity IDE"` in `VSCODE_CODE_CACHE_PATH|VSCODE_NLS_CONFIG` (IDE 2.9+).
  - Fail-safe health gate: only export proxy vars if `curl -fsS --max-time 1 http://127.0.0.1:<port>/healthz` succeeds.
  - Child-process / MCP restoration vars set by `envhook.go`:
    - `AGY_BYOM_HOOK_ACTIVE=1`
    - `AGY_BYOM_ORIG_CLOUD_CODE_URL`, `AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL`, `AGY_BYOM_ORIG_AICODE_ENDPOINT_URL`, `AGY_BYOM_ORIG_SSL_CERT_FILE`
    - `JETSKI_MCP_ENV_RESTORE_PREFIX=AGY_BYOM_ORIG_`
    - `JETSKI_MCP_ENV_RESTORE_VARS=CLOUD_CODE_URL,GOOGLE_GEMINI_BASE_URL,AICODE_ENDPOINT_URL[,GEMINI_API_KEY][,SSL_CERT_FILE]`
- **Child Terminal Scrubbing Considerations:**
  - When Antigravity launches an integrated terminal, that shell inherits the app's resolved env (`CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `GEMINI_API_KEY=agy-byom-local`, `SSL_CERT_FILE`), **without** `ANTIGRAVITY_RESOLVING_ENVIRONMENT=1` (`envhook_test.go:159-185`).
  - **Option 1 (Shell RC hook with scrub block, `envhook.go`):** Login RC (`~/.zlogin`, `~/.bash_profile`, `~/.profile`, fish `conf.d`) exports the proxy vars only when `ANTIGRAVITY_RESOLVING_ENVIRONMENT=1` and `/healthz` is up; interactive RC (`~/.zshrc`, `~/.bashrc`) checks `$_agy_byom_resolving != 1 && $AGY_BYOM_HOOK_ACTIVE == 1`, restores any `AGY_BYOM_ORIG_*` values, unsets `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, placeholder `GEMINI_API_KEY`, and `SSL_CERT_FILE` (if equal to the gateway bundle). Enables Spotlight/Dock launch with clean child terminals, at the cost of a bounded user-approved RC marker block.
  - **Option 2 (Zero-host-modification wrapper script):** Launch `/Applications/Antigravity 2.app/Contents/MacOS/Antigravity` directly with those env vars in the wrapper's child environment. Requires zero edits to `~/.zshrc`/`~/.zlogin`, **but** integrated terminals spawned inside that Antigravity session will retain those env vars unless the user manually unsets them or configures shell scrubbing (or Antigravity's terminal spawns ignore them).
- **Other Antigravity Surfaces (reference only, if ever supported later):**
  - `agy` CLI (`cmd/agy-byom/main.go:512-517`, `settings.go:53-128`): reads the Antigravity CLI user settings file (`antigravity-cli/settings.json` inside the Antigravity home directory, `customModelsConfig.customModels`) and/or `GEMINI_API_KEY`, `GOOGLE_GEMINI_BASE_URL`, `GEMINI_API_BASE_URL`, `AGY_BYOM_ACTIVE=1`.
  - Antigravity IDE (`idesettings.go:15-41`): VS Code `settings.json` keys `jetski.cloudCodeUrl`, `codeiumDev.disableOneLS: true`, `codeiumDev.languageServerEnv` (`GEMINI_API_KEY`, `GOOGLE_GEMINI_BASE_URL`, `SSL_CERT_FILE`), plus the Antigravity hub settings file (`antigravity/settings.json` inside the Antigravity home directory, `hubSettingsPath` for `agy --hub`).

---

## 5. VERIFIED vs. ASSUMED / UNKNOWN Matrix

### VERIFIED (Directly Observed in Sources)
- Official Gemini `v1beta` protobuf message schemas, field numbers, enums, and HTTP bindings (`docs/specs/google-generative_service.proto`, `docs/specs/google-content.proto`).
- Live `v1beta` JSON camelCase schema additions (`ThinkingConfig.thinkingLevel`, `CONTINUATION` / `MISSING_THOUGHT_SIGNATURE`, 128-char function names, `serviceTier`) and Discovery `int64`-as-string / `bytes`-as-base64 rules (`generativelanguage.googleapis.com/$discovery/rest?version=v1beta`).
- `go-genai` SSE line framing (`data: <json>\n\n` with NO `[DONE]` sentinel), mid-stream `error` handling, `keepEmptyTextOnThoughtSignaturePart`, and `APIError` JSON shape (`googleapis/go-genai`).
- Official `"skip_thought_signature_validator"` bypass semantics and strict Gemini 3/4 `functionCall` signature validation (`aistudio.google.com/docs/thought-signatures.md?generate-content=true`).
- `agy-byom` CloudCode/AICode routing, `MODEL_PLACEHOLDER_M334..M365`, `groupedModels`, `agentModelSorts`, `40000` host compaction reserve, `daily-cloudcode-pa` non-pinning fallback, `WrapDualListener` + `EnsureLocalCerts`, `PlaceholderThoughtSignature` base64 requirement, and `envhook.go` variable names (`agy-byom` source and tests).
- Go `net/http.Transport.DisableCompression` behavior (`go doc net/http.Transport`).
- `/Applications/Antigravity 2.app` bundle version `2.38.0`, executable path, and `NSAppTransportSecurity` loopback allowances (`Info.plist`).

### ASSUMED / UNKNOWN (Must Be Smoke-Verified Against Live `/Applications/Antigravity 2.app` v2.38.0)
1. **Exact `Antigravity 2.app` v2.38.0 env var recognition:** Assumed from `agy-byom/internal/antigravity/envhook.go` that `Antigravity 2.app` (`2.38.0`) still resolves login shell env with `ANTIGRAVITY_RESOLVING_ENVIRONMENT=1` and honors `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `GEMINI_API_KEY`, `SSL_CERT_FILE`, and `JETSKI_MCP_ENV_RESTORE_*`. **Not yet tested against live `Antigravity 2.app` v2.38.0.**
2. **Exact `Antigravity 2.app` v2.38.0 catalog & compaction formula:** Assumed from `agy-byom/internal/server/cloudcode.go` that v2.38.0 still reads `MODEL_PLACEHOLDER_M334..M365`, `groupedModels`, `agentModelSorts`, `gemini-api://<id>@<effort>`, and compacts at `maxTokens - max(maxOutputTokens, 40000)`. **Requires live smoke test with `fetchAvailableModels` on v2.38.0.**
3. **Child terminal behavior under direct wrapper launch:** Unknown whether `Antigravity 2.app` v2.38.0 strips `CLOUD_CODE_URL` / `GOOGLE_GEMINI_BASE_URL` / `AICODE_ENDPOINT_URL` / `GEMINI_API_KEY` internally when spawning integrated terminals if no shell RC scrub hook is installed.
4. **Live Google CloudCode account Orchestrator entitlement:** Unknown whether the user's Google account already carries `orchestrator-model-roles` in `/v1internal:listExperiments` or `/v1alpha:fetchConfig` (Approach A will not bypass/unlock it if absent).
5. **Live non-SSE `:streamGenerateContent` JSON array formatting:** Confirmed via Google docs/SDK/reference implementation that omitting `?alt=sse` returns a JSON array (`[{...}, ...]`), while exact server whitespace formatting (`,\r\n` vs `,\n`) from `generativelanguage.googleapis.com` was not captured in a live wire trace here (both are equivalent valid JSON).
