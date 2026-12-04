# DeepSeek V4 / V4.1 Official API Specification (Gateway Reference)

**Gateway Repository:** this repository (all paths below are repository-relative)  
**Gateway Scope:** Go local proxy translating Google Gemini `v1beta` SSE (`:streamGenerateContent?alt=sse`, `:generateContent`, `:countTokens`) ↔ DeepSeek API  
**Verification Date:** December 4, 2026 (documentation review); December 5, 2026 (live probes — see [§9.1](#91-live-verification-results-2026-12-05))  

> **Epistemic Tagging Convention:**  
> Every technical claim in this document is explicitly labeled:
> - **[VERIFIED]**: Directly observed in primary official DeepSeek documentation (`api-docs.deepseek.com` raw Markdown/OpenAPI pages) or official first-party repositories (`github.com/deepseek-ai/chat-demo`, `github.com/deepseek-ai/deepseek-harness`).
> - **[INFERRED]**: Logical conclusion derived from multiple verified specifications (always marked with reasoning).
> - **[UNKNOWN]**: Behavior not explicitly specified in official documentation; **must** be checked with a live smoke test once `DEEPSEEK_API_KEY` is supplied (see [Section 9](#9-live-smoke-test-verification-checklist)).

---

## 1. Primary Official Sources

All verified specifications in this document come directly from DeepSeek's live documentation endpoints and official repositories as of **2026-12-04**:

- OpenAI Chat Completions API Reference: `https://api-docs.deepseek.com/api/create-chat-completion` (`.md`)
- List Models API Reference: `https://api-docs.deepseek.com/api/list-models` (`.md`)
- Anthropic Messages API Reference: `https://api-docs.deepseek.com/api/create-message` (`.md`)
- OpenAI Responses API Reference: `https://api-docs.deepseek.com/api/create-response` (`.md`)
- Your First API Call: `https://api-docs.deepseek.com/quick_start/your_first_api_call` (`.md`)
- Models & Pricing: `https://api-docs.deepseek.com/quick_start/pricing` (`.md`)
- Error Codes: `https://api-docs.deepseek.com/quick_start/error_codes` (`.md`)
- Rate Limit & Isolation: `https://api-docs.deepseek.com/quick_start/rate_limit` (`.md`)
- Token & Token Usage: `https://api-docs.deepseek.com/quick_start/token_usage` (`.md`)
- Thinking Mode Guide: `https://api-docs.deepseek.com/guides/thinking_mode` (`.md`)
- Tool Calls Guide: `https://api-docs.deepseek.com/guides/tool_calls` (`.md`)
- Vision Guide: `https://api-docs.deepseek.com/guides/vision` (`.md`)
- JSON Output Guide: `https://api-docs.deepseek.com/guides/json_mode` (`.md`)
- Context Caching Guide: `https://api-docs.deepseek.com/guides/kv_cache` (`.md`)
- Files API Guide: `https://api-docs.deepseek.com/guides/files_api` (`.md`)
- Anthropic API Compatibility Guide: `https://api-docs.deepseek.com/guides/anthropic_api` (`.md`)
- Responses API Compatibility Guide: `https://api-docs.deepseek.com/guides/responses_api` (`.md`)
- Build a Chatbot / Ignored Parameters: `https://api-docs.deepseek.com/guides/build_a_chatbot` (`.md`)
- Web Tools & Generation Failures: `https://api-docs.deepseek.com/guides/web_tools` (`.md`)
- Model Content Safety: `https://api-docs.deepseek.com/guides/safety` (`.md`)
- Change Log & 2026 Release Notes: `https://api-docs.deepseek.com/updates` (`.md`), `/news/news260424.md`, `/news/news260813.md`, `/news/news260821.md`, `/news/news260910.md`, `/news/news261017.md`, `/news/news261113.md`
- WorkBuddy/CodeBuddy Integration Guide: `https://api-docs.deepseek.com/quick_start/agent_integrations/workbuddy` (`.md`)
- Official DeepSeek Client Codebases: `https://github.com/deepseek-ai/chat-demo` and `https://github.com/deepseek-ai/deepseek-harness`

---

## 2. Base URLs, Endpoints & Authentication

### 2.1 Base URLs & Paths

| Surface | URL / Path | Status | Source |
|---|---|---|---|
| Primary OpenAI-compatible base URL | `https://api.deepseek.com` | **[VERIFIED]** | `your_first_api_call.md`, `pricing.md`, `create-chat-completion.md` |
| Beta OpenAI-compatible base URL (required for `strict: true` tools & `prefix: true`) | `https://api.deepseek.com/beta` | **[VERIFIED]** | `guides/tool_calls.md`, `guides/chat_prefix_completion.md` |
| Chat Completions (canonical) | `POST https://api.deepseek.com/chat/completions` | **[VERIFIED]** | `api/create-chat-completion.md` L8-15 |
| Chat Completions (`/v1` prefix) | `POST https://api.deepseek.com/v1/chat/completions` | **[VERIFIED]** | `quick_start/agent_integrations/workbuddy.md` L40, L73 |
| Beta Chat Completions | `POST https://api.deepseek.com/beta/chat/completions` | **[VERIFIED]** | `guides/web_tools.md` L598 |
| List Models (canonical) | `GET https://api.deepseek.com/models` | **[VERIFIED]** | `api/list-models.md` L8-15; `chat-demo/src/services/api/client.ts` L102 |
| List Models (`/v1` prefix) | `GET https://api.deepseek.com/v1/models` | **[UNKNOWN]** | Not explicitly documented in `api/list-models.md` or `chat-demo`; verify live if needed, prefer `/models` |
| Files API | `POST/GET/DELETE https://api.deepseek.com/files` | **[VERIFIED]** | `guides/files_api.md` L14-135 |
| Responses API | `POST https://api.deepseek.com/responses` | **[VERIFIED]** | `guides/build_a_chatbot.md` L58 |
| Anthropic-compatible base URL | `https://api.deepseek.com/anthropic` (endpoint `POST /anthropic/v1/messages` or `/anthropic/messages`) | **[VERIFIED]** | `api/create-message.md` L5-14 |

### 2.2 Authentication Header

- **[VERIFIED]** OpenAI-compatible endpoints (`/chat/completions`, `/v1/chat/completions`, `/models`, `/files`, `/responses`) use HTTP Bearer authentication (`api/create-chat-completion.md` L17-28, `api/list-models.md` L17-28):
  ```http
  Authorization: Bearer <DEEPSEEK_API_KEY>
  Content-Type: application/json
  ```
- **[VERIFIED]** On `GET /models`, checking a key does not incur token charges (`chat-demo/src/services/api/client.ts` L100).
- **[VERIFIED]** Anthropic-compatible `/anthropic/v1/messages` accepts either `x-api-key: <DEEPSEEK_API_KEY>` or `Authorization: Bearer <DEEPSEEK_API_KEY>`; if both are supplied, `Authorization` takes precedence (`api/create-message.md` L7).

---

## 3. Current Model Catalog & Limits (December 2026)

### 3.1 Active Models, Aliases, and Retired Models

| Model ID (Request `model`) | Underlying Version / Architecture | Status (Dec 2026) | Context Window | Max Output (`max_tokens` cap) | Default Output (when `max_tokens` omitted) | Vision | Concurrency Limit | Source |
|---|---|---|---|---|---|---|---|---|
| `deepseek-flash` | `DeepSeek-V4.1-Flash-1017` (552B MoE; 8B active input / 16B active output causal encoder-decoder) | **[VERIFIED] Active (Canonical)** | `1,048,576` (1M) | `393,216` (384K) | 8K non-thinking / 64K thinking (`low`/`high`) / 128K thinking (`max`) | Yes (`["text", "image"]`) | 2,500 | `pricing.md`, `list-models.md`, `create-chat-completion.md`, `news260910.md`, `news261017.md` |
| `deepseek-v4-pro` | `DeepSeek-V4-Pro-0813` (1.6T total / 49B active params) | **[VERIFIED] Active (Canonical)** | `1,048,576` (1M) | `393,216` (384K) | 8K non-thinking / 64K thinking (`low`/`high`) / 128K thinking (`max`) | No (`["text"]`) | 500 | `pricing.md`, `list-models.md`, `create-chat-completion.md`, `news260424.md`, `news260813.md` |
| `deepseek-v4-flash` | Alias routed to `DeepSeek-V4.1-Flash-1017` | **[VERIFIED] Legacy Alias** (model retired; routed to V4.1-Flash & billed at Flash rate) | 1M | 384K | Same as `deepseek-flash` | — | — | `pricing.md` fn(1), `your_first_api_call.md` fn(1), `updates.md` L89 |
| `deepseek-v4-flash-vision-exp` | Alias routed to `DeepSeek-V4.1-Flash-1017` | **[VERIFIED] Legacy Alias** (model retired; routed to V4.1-Flash & billed at Flash rate) | 1M | 384K | Same as `deepseek-flash` | Yes | — | `pricing.md` fn(1), `guides/vision.md` L3, `updates.md` L89 |
| `deepseek-v4.1-flash-1017` / `DeepSeek-V4.1-Flash-1017` | Version identifier (and HuggingFace/ModelScope repo name `deepseek-ai/DeepSeek-V4.1-Flash-1017`) | **[UNKNOWN]** as wire `model` ID; **NOT** in `create-chat-completion.md` enum `["deepseek-flash","deepseek-v4-pro"]` or `list-models.md` | — | — | — | — | — | `pricing.md` fn(1) says *"Use `deepseek-flash` as the model name"*; `news261017.md` L59 |
| `deepseek-chat` | Legacy V3/V3.2 non-thinking ID; temporarily routed to V4-Flash Apr–Jul 2026 | **[VERIFIED] Retired / Discontinued** as of `2026-07-24 15:59 UTC` | — | — | — | — | — | `news260424.md` L66, `updates.md` L200 |
| `deepseek-reasoner` | Legacy R1/V3.2 thinking ID; temporarily routed to V4-Flash Apr–Jul 2026 | **[VERIFIED] Retired / Discontinued** as of `2026-07-24 15:59 UTC` | — | — | — | — | — | `news260424.md` L66, `updates.md` L200 |

**Important Historical Note on `deepseek-v4-pro`:**  
**[VERIFIED]** On 2026-09-10 (`news260910.md` L47), DeepSeek initially announced that `deepseek-v4-pro` requests would route to V4.1-Flash starting 2026-09-14 until V4.1-Pro launched. DeepSeek subsequently reversed this plan in `updates.md` L91 (*"In response to user demand, we have decided to continue providing API services for DeepSeek V4 Pro after September 14, 2026, with the billing method remaining unchanged"*). Both `list-models.md` and `pricing.md` list `deepseek-v4-pro` (`DeepSeek-V4-Pro-0813`) as an active, separately billed, text-only model.

**Gateway Rule:** Always send `"deepseek-flash"` or `"deepseek-v4-pro"` on the wire. Do **not** send `deepseek-chat`, `deepseek-reasoner`, or unverified snapshot strings like `deepseek-v4.1-flash-1017` without live `GET /models` confirmation.

### 3.2 `GET /models` Response Contract

**[VERIFIED]** (`api/list-models.md` L42-289):
```json
{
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
      "output_modalities": ["text"],
      "effort": {
        "supported_levels": ["low", "high", "max"],
        "default_level": "high"
      },
      "api_capabilities": {
        "anthropic_messages": {
          "system_prompt_update": "in-history",
          "tool_update": "addition-only"
        }
      }
    },
    {
      "id": "deepseek-v4-pro",
      "object": "model",
      "owned_by": "deepseek",
      "name": "DeepSeek-V4-Pro",
      "context_window": 1048576,
      "max_output_tokens": 393216,
      "input_modalities": ["text"],
      "output_modalities": ["text"],
      "effort": {
        "supported_levels": ["low", "high", "max"],
        "default_level": "high"
      },
      "api_capabilities": {
        "anthropic_messages": {
          "system_prompt_update": "leading-only",
          "tool_update": "leading-only"
        }
      }
    }
  ]
}
```
Note from schema (`api/list-models.md` L153, L235): `effort.supported_levels` lists only the levels valid when thinking mode is enabled (`"none"`, which disables thinking, is omitted from `supported_levels`).

### 3.3 Pricing & Peak/Off-Peak Windows (USD per 1M Tokens)

**[VERIFIED]** (`quick_start/pricing.md` L24-34):  
Peak hours are **01:00–04:00 UTC** and **06:00–10:00 UTC**, Monday–Friday (excluding Chinese public holidays). All other times (including weekends and full Chinese public holidays) are off-peak (50% discount).

| Model | Input Cache Hit (Off-Peak / Peak) | Input Cache Miss (Off-Peak / Peak) | Output (Off-Peak / Peak) |
|---|---|---|---|
| `deepseek-flash` | `$0.003` / `$0.006` | `$0.15` / `$0.30` | `$0.60` / `$1.20` |
| `deepseek-v4-pro` | `$0.022` / `$0.044` | `$0.66` / `$1.32` | `$1.98` / `$3.96` |

---

## 4. Thinking Mode & Reasoning Effort Contract

### 4.1 Default Mode & Effort

- **[VERIFIED]** For both `deepseek-flash` and `deepseek-v4-pro`, **thinking mode is enabled by default**, with default reasoning effort **`high`** (`guides/thinking_mode.md` L12; `api/create-chat-completion.md` L228, L248; `api/list-models.md` L57, L77).
- **[VERIFIED]** When `max_tokens` is omitted:
  - Non-thinking mode defaults to **8K (8,192)** output tokens (`api/create-chat-completion.md` L260).
  - Thinking mode defaults to **64K (65,536)** output tokens (`low` / `high`), or **128K (131,072)** when `reasoning_effort` is `max` (`api/create-chat-completion.md` L260).
  - Note: in thinking mode, `max_tokens` bounds the **combined** reasoning + final content + tool call output tokens (**[INFERRED]** from `create-chat-completion.md` L256 *"The maximum number of tokens that can be generated in the chat completion"* and `create-message.md` L259 *"The requested output token limit, including thinking tokens"*).

### 4.2 `reasoning_effort` Accepted Values & Alias Mapping

**[VERIFIED]** (`api/create-chat-completion.md` L246-253, `guides/thinking_mode.md` L6-24):
- Canonical OpenAPI enum for Chat Completions: `["none", "low", "high", "max"]`.
  - `"none"`: disables thinking mode.
  - `"low"`, `"high"`, `"max"`: enables thinking mode at that effort level.
- **Compatibility aliases (including `medium`) ARE ACCEPTED — NOT rejected:**
  - `minimal` → mapped to `low` (**[VERIFIED]**)
  - `medium` → mapped to `high` (**[VERIFIED]** — explicitly documented in both `guides/thinking_mode.md` L19 and `api/create-chat-completion.md` L248: *"For compatibility with existing software, `minimal` is accepted and mapped to `low`, and `medium` / `xhigh` are accepted and mapped to `high`."*)
  - `xhigh` → mapped to `high` (**[VERIFIED]**)
  - `ultra` → mapped to `max` (**[VERIFIED]** in `guides/thinking_mode.md` L23 and `api/create-message.md` L655; omitted from `api/create-chat-completion.md` L248 prose — **[UNKNOWN]** whether `ultra` works on `/chat/completions`, so gateway should always emit canonical `"none"`, `"low"`, `"high"`, or `"max"`).
- **[UNKNOWN]** Exact HTTP status (`400` vs `422`) returned for an unrecognized `reasoning_effort` value such as `"off"` or `"invalid"` on `/chat/completions`. (Note: `"off"` is only an internal UI ID in `deepseek-harness`, not a wire value.)

### 4.3 `thinking` Object & Conflict / Precedence Rules

**[VERIFIED]** (`api/create-chat-completion.md` L226-245):
```json
"thinking": { "type": "enabled" }
// or
"thinking": { "type": "disabled" }
```
- When `thinking` is omitted or `null`, the mode follows `reasoning_effort` (`none` → disabled; otherwise enabled). If both are omitted, thinking is enabled at `high`.
- **Conflict / Precedence Rule (`api/create-chat-completion.md` L228):**  
  > *"When this object is provided, `type` is required and takes precedence over `reasoning_effort` for selecting the mode."*
- **[VERIFIED]** Unlike Anthropic Messages (`"adaptive"` treated as `"enabled"`), Chat Completions `thinking.type` enum only lists `["enabled", "disabled"]` (`create-chat-completion.md` L244).
- **[UNKNOWN]** Exact behavior when sending conflicting combinations such as `{"thinking": {"type": "enabled"}, "reasoning_effort": "none"}` (whether it runs thinking at default `high` or returns `400`) or `{"thinking": {"type": "disabled"}, "reasoning_effort": "max"}` (whether `max_tokens` default uses 8K non-thinking).  
  **Gateway Best Practice:** Always send consistent pairs:
  - Thinking disabled: `{"thinking": {"type": "disabled"}, "reasoning_effort": "none"}` (or just `{"thinking": {"type": "disabled"}}`).
  - Thinking enabled: `{"thinking": {"type": "enabled"}, "reasoning_effort": "<low|high|max>"}`.

### 4.4 `reasoning_content` Multi-Turn & Tool Calling Rules

This is the single most error-prone part of the DeepSeek API contract for a gateway.

#### Rule A: Requests WITHOUT `tools`
**[VERIFIED]** (`guides/thinking_mode.md` L48, L52, L79, L117):
- `reasoning_content` from previous assistant messages **does NOT need** to be passed back.
- Even if `reasoning_content` is included on historical assistant messages when `tools` is absent, the API **ignores it and does NOT concatenate it** into the model context.

#### Rule B: Requests WITH `tools`
**[VERIFIED]** (`guides/thinking_mode.md` L47, L136, L256):
- `guides/thinking_mode.md` L47:
  > *"If the request **carries the `tools` parameter**: the `reasoning_content` of all previous turns should be passed back to the API and will be concatenated into the context."*
- `guides/thinking_mode.md` L136:
  > *"Please note that for requests carrying the `tools` parameter, the `reasoning_content` must be fully passed back to the API in all subsequent requests — even for turns where the model did not perform a tool call. If your code does not correctly pass back `reasoning_content`, the API will return a 400 error."*
- `guides/thinking_mode.md` L256 (Turn 2 — a brand-new user turn after Turn 1 finished with a non-tool assistant message):
  > *"Additionally, in the Turn 2 request, we still pass the `reasoning_content` generated in Turn 1 to the API."*

**CRITICAL COMPARISON vs Legacy DeepSeek-V3.2 (Dec 2025):**  
Earlier DeepSeek-V3.2 documentation instructed callers to strip `reasoning_content` once a new user turn began and only retain it across tool-result sub-turns within the same user turn. **As of the current Dec 2026 V4/V4.1 specification (`guides/thinking_mode.md` L47, L136, L256), when `tools` is present in the request, `reasoning_content` MUST be preserved on ALL prior assistant turns (both tool-calling sub-turns AND completed non-tool assistant turns across new user turns), or the API can return HTTP `400`.**

#### OpenAPI Schema Quirks & Unknown Edge Cases for Gateway Design
1. **[VERIFIED] OpenAPI Schema Omission (`api/create-chat-completion.md` L1344-1403):**  
   `ChatCompletionRequestAssistantMessage` in the Markdown OpenAPI reference lists `role`, `content`, `name`, `prefix`, `reasoning_content` (with a stale Beta prefix-completion comment), and `server_tool_calls`, and omits `tool_calls` from that schema block — even though `guides/thinking_mode.md` L248-253 and `guides/tool_calls.md` L57 explicitly pass `tool_calls` and `reasoning_content` on `role: "assistant"`. Use the `guides/thinking_mode.md` wire format:
   ```json
   {
     "role": "assistant",
     "content": "...",
     "reasoning_content": "...",
     "tool_calls": [...]
   }
   ```
   (Note: `content` in `ChatCompletionRequestAssistantMessage` is required by schema and `nullable: true`; when there is only `tool_calls` and no final text, DeepSeek returns `""` or `null`, so preserve `""` or `null`.)
2. **[UNKNOWN] Mixed History / Empty `reasoning_content` Edge Cases (MUST SMOKE TEST):**
   - What happens when `tools` is present and an earlier assistant turn was generated with thinking **disabled** (or imported from Gemini/Claude with no `thought` text), so `reasoning_content` is omitted, `null`, or `""`? Does `api.deepseek.com` return `400` if `reasoning_content` is omitted/`null` on a turn with `tool_calls`, or on *any* assistant turn, and does passing `"reasoning_content": ""` satisfy validation or break model behavior?
   - What happens when `tools` is present AND the *current* request disables thinking (`"thinking": {"type": "disabled"}`) after earlier thinking turns?
   - What happens when `tools` is passed alongside `"tool_choice": "none"`?
   - In Anthropic Messages (`guides/anthropic_api.md` L148, `api/create-message.md` L243), DeepSeek documents server-side recovery of omitted thinking content using `tool_call_id`s (failing with `400` if recovery fails). It is **[UNKNOWN]** whether `/chat/completions` performs any such `tool_call_id` recovery if `reasoning_content` is dropped by the client; do **not** rely on it — the gateway should always echo exact `reasoning_content` on every assistant message when `tools` is present (and cache/store it keyed by `tool_call_id` or turn if Antigravity drops thought text on tool turns).

### 4.5 Parameter Restrictions in Thinking Mode vs Non-Thinking Mode

| Parameter | Range / Type | `deepseek-flash` (Thinking) | `deepseek-flash` (Non-Thinking) | `deepseek-v4-pro` (Thinking) | `deepseek-v4-pro` (Non-Thinking) | Source |
|---|---|---|---|---|---|---|
| `temperature` | `number` `[0, 2]`, default `1` | **Ignored** (no error, no effect) | Effective | **Ignored** (no error, no effect) | Effective | `thinking_mode.md` L38, `create-chat-completion.md` L356-375 |
| `top_p` | `number` `(0, 1]`, default `1.0` | **Effective in `[0.95, 1.0]`**; values `< 0.95` clamped to `0.95` | **Fixed at `1.0`** (caller value ignored) | **Ignored**: fixed at `0.95` when tools enabled (`tool_choice != "none"`), else `1.0` | Effective (default `1.0`) | `thinking_mode.md` L40-43, `create-chat-completion.md` L377-401 |
| `presence_penalty` | deprecated | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | `create-chat-completion.md` L526-531 |
| `frequency_penalty` | deprecated | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | **No longer supported** (ignored, no error) | `create-chat-completion.md` L520-525 |
| `logprobs` / `top_logprobs` | `bool` / `int` `[0, 20]` | Supported (`logprobs` response object includes both `content` and `reasoning_content`); returns `400` if web tools declared | Supported (`400` if web tools declared) | Supported (`400` if web tools declared) | Supported (`400` if web tools declared) | `create-chat-completion.md` L476-505, L611, L719; `guides/web_tools.md` L769 |
| `stop` | `string` or `string[1..16]`, each non-empty `<= 512` UTF-8 bytes | Supported (ignored if `web_tools`/`safety_check=high`/`title` enabled) | Supported | Supported (ignored if `web_tools`/`safety_check=high`/`title` enabled) | Supported | `create-chat-completion.md` L303-340; `guides/build_a_chatbot.md` L206 |
| `response_format` | `{"type": "text" \| "json_object"}` | Supported (must instruct JSON in prompt; `json_schema` is NOT supported; non-JSON output replaced with `U+0020` spaces; returns `400` if web tools declared) | Supported | Supported | Supported | `create-chat-completion.md` L274-301; `guides/json_mode.md` L11-14; `guides/web_tools.md` L769 |
| `tool_choice` | `"none"`, `"auto"`, `"required"`, named function | `"none"`, `"auto"` supported; **`"required"` & named return `400`** | All supported | `"none"`, `"auto"` supported; **`"required"` & named return `400`** | All supported | `create-chat-completion.md` L900-931 |

### 4.6 Token Limit Parameter: `max_tokens` vs `max_completion_tokens`

- **[VERIFIED]** `max_tokens` (`integer`, `>= 1`, `<= 393216`, `nullable: true`) is the **only** output token limit field in the Chat Completions OpenAPI schema (`api/create-chat-completion.md` L254-272).
- **[VERIFIED]** Across all 45+ official `api-docs.deepseek.com` Markdown pages fetched on 2026-12-04, `max_completion_tokens` has **zero occurrences** (Responses API uses `max_output_tokens`; Chat Completions and Anthropic Messages use `max_tokens`).
- **[UNKNOWN]** Whether `api.deepseek.com/chat/completions` silently ignores, aliases, or rejects `max_completion_tokens` with `400`/`422`.  
  **Gateway Rule:** Always translate Gemini `generationConfig.maxOutputTokens` → DeepSeek **`max_tokens`** (clamped to `[1, 393216]` and also respecting `context_window - prompt_tokens`). Never send `max_completion_tokens`.

---

## 5. Tool / Function Calling Contract

### 5.1 Tool Definitions & JSON Schema Rules

**[VERIFIED]** (`api/create-chat-completion.md` L832-855, L1483-1516, L1635-1648; `guides/tool_calls.md` L293-544):
- Tool wrapper:
  ```json
  {
    "type": "function",
    "function": {
      "name": "get_weather",
      "description": "...",
      "parameters": { "type": "object", "properties": { ... }, "required": [...] },
      "strict": false
    }
  }
  ```
- `function.name`: required, must contain only `a-z`, `A-Z`, `0-9`, underscores (`_`), or dashes (`-`), max length **128** chars (`api/create-chat-completion.md` L1501). Tool names must be **unique** across `tools` (L406).
- Omitting `parameters` defines a function with an empty parameter list (`api/create-chat-completion.md` L1641).
- **Non-strict mode (standard endpoint `https://api.deepseek.com`):**
  - OpenAPI `FunctionParameters` is an arbitrary JSON Schema object (`type: object`, `additionalProperties: true`). No banned keyword list is documented for non-strict mode.
  - **[UNKNOWN]** Whether non-strict mode rejects or accepts Gemini-originated `parametersJsonSchema` features such as `$schema`, `$defs` (vs `$def`), `oneOf`, `allOf`, `nullable: true`, uppercase Gemini `Schema.Type` if un-normalized, or deeply nested schemas (reported in community threads at ~32 nesting levels, not in official docs). Test in live smoke tests; gateway should normalize Gemini `Schema` enums to lowercase JSON Schema types regardless.
- **`strict: true` mode (Beta endpoint `https://api.deepseek.com/beta` ONLY):**
  - Requires `base_url = "https://api.deepseek.com/beta"` and `"strict": true` on every function (`guides/tool_calls.md` L299-300). Server validates schemas up front and rejects invalid schemas. Supported in both thinking and non-thinking modes (L295).
  - Supported types/combinators (`guides/tool_calls.md` L329-544): `object`, `string`, `number`, `integer`, `boolean`, `array`, `enum`, `anyOf`, plus `$ref` / `$def` (note: official doc example L515-521 literally uses `"$def"` and `"$ref": "#/$def/..."`, not `"$defs"`!).
  - `object` rules: **all `properties` must be listed in `required`**, and **`additionalProperties` must be `false`**.
  - `string` supported: `pattern`, `format` (`email`, `hostname`, `ipv4`, `ipv6`, `uuid`). **Unsupported:** `minLength`, `maxLength`.
  - `number` / `integer` supported: `const`, `default`, `minimum`, `maximum`, `exclusiveMinimum`, `exclusiveMaximum`, `multipleOf`.
  - `array` **unsupported:** `minItems`, `maxItems`.
- **[UNKNOWN]** Maximum number of tools allowed in `tools[]` (not stated in current 2026 `create-chat-completion.md` or `tool_calls.md`).
- **[VERIFIED]** Deferred tool loading (`defer_loading` / `tool_search`) is **NOT supported** in Chat Completions (`guides/tool_calls.md` L87-89, L273).

### 5.2 `tool_choice` Contract

**[VERIFIED]** (`api/create-chat-completion.md` L900-931, L1517-1558):
- `"none"`: model will not call any tool. Also disables tool calling behavior for `deepseek-v4-pro` `top_p` even when `tools` is present (L385).
- `"auto"`: model may emit text or call one or more tools. Default when `tools` is present (`"none"` is default when `tools` is absent).
- `"required"`: model must call one or more tools.
- Named function: `{"type": "function", "function": {"name": "my_function"}}`.
- **CRITICAL THINKING MODE CONSTRAINT (`create-chat-completion.md` L916):**
  > *"`required` and named tool choices are not supported in thinking mode; the API returns a `400` error. Disable thinking mode first to use them."*
  - **Gateway Implication:** When translating Gemini `ToolConfig.functionCallingConfig.mode`:
    - `NONE` → `tool_choice: "none"` (safe in both modes)
    - `AUTO` → `tool_choice: "auto"` (safe in both modes)
    - `ANY` (`allowedFunctionNames` empty → `tool_choice: "required"`; 1 name → named `tool_choice`; >1 names → no DeepSeek multi-subset filter exists!) **CANNOT** be sent while thinking is enabled unless the gateway either disables thinking for that call or downgrades/rejects. Must document this trade-off clearly in the gateway design!

### 5.3 Parallel Tool Calls & `tool_call_id` Pairing

- **[VERIFIED]** Parallel tool calling is **always enabled** (`guides/responses_api.md` L134, `guides/anthropic_api.md` L140-142, `codex.md` L63 `"supports_parallel_tool_calls": true`). `guides/build_a_chatbot.md` L206 lists `parallel_tool_calls` as an ignored parameter when web tools/safety/title are active, and `create-chat-completion.md` does not expose `parallel_tool_calls` in its schema at all (**[UNKNOWN]** whether passing `parallel_tool_calls: false` on `/chat/completions` is silently ignored or rejected with `400`/`422`; do not send it).
- **[VERIFIED]** Tool-result pairing rules (`guides/tool_calls.md` L283, L289):
  - An `assistant` message with `tool_calls` **must** be followed immediately by one `role: "tool"` message per call, with matching `tool_call_id` values.
  - The API validates pairing and **rejects duplicate `tool_call_id`s** (and missing/unpaired results), though it does not check that calls were generated by the model or that called names exist in `tools`.
  - A `system` message **cannot** be placed between an `assistant` `tool_calls` message and its `tool` responses (L289).

### 5.4 Streaming `delta.tool_calls` Assembly

**[VERIFIED]** (`api/create-chat-completion.md` L1220-1228, L1571-1616):
```json
"delta": {
  "tool_calls": [
    {
      "index": 0,
      "id": "call_00_kw66qNnNto11bSfJVIdlV5Oo",
      "type": "function",
      "function": {
        "name": "get_weather",
        "arguments": "{\"location\":"
      }
    }
  ]
}
```
- `index` (`integer`) is always present and identifies which parallel call slot in the current choice is receiving a fragment.
- Official spec (L1222): *"The first chunk of each tool call carries the `id`, `type` and `function` fields; subsequent chunks only carry the function arguments."*
- `function.arguments` is streamed as partial raw JSON string fragments; concatenate fragments per `index` until the choice finishes (`finish_reason: "tool_calls"`), then parse JSON (handling malformed JSON defensively per L1613).
- **[UNKNOWN]** Whether a streaming tool call's `function.arguments` can ever arrive empty (`""`) for zero-arg functions (vs `"{}"` in non-streaming L264) or split across UTF-8 boundaries; buffer as string and treat empty accumulated arguments as `{}` on Gemini `FunctionCall.args`.

---

## 6. Vision / Multimodal Contract (`deepseek-flash`)

### 6.1 Support & Format Sniffing

- **[VERIFIED]** Supported on `deepseek-flash` (and legacy alias `deepseek-v4-flash-vision-exp`); **NOT supported** on `deepseek-v4-pro` (`guides/vision.md` L3, `quick_start/pricing.md` L23, `api/list-models.md` L53, L73).
- **[UNKNOWN]** What `POST /chat/completions` returns if an `image_url` block is sent to `deepseek-v4-pro` (on Anthropic `/messages`, `guides/anthropic_api.md` L168 states `deepseek-v4-pro` replaces images with literal text `[Unsupported Image]`, whereas `chat/completions` behavior is undocumented).
- **[VERIFIED]** Supported formats: **JPEG, PNG, GIF, and WebP** (`guides/vision.md` L5).
- **[VERIFIED]** DeepSeek detects the image format **from actual binary file magic bytes/content**, not from the filename or declared `data:image/<mime>;base64,...` MIME prefix (`guides/vision.md` L5). (Note: Gemini `InlineData.mimeType` can be e.g. `image/jpeg`, `image/png`, `image/webp`, `image/gif`; non-image MIME types like PDFs must not be sent as `image_url` — PDFs require Files API + `text_recognition`/`rich_layout_recognition`).

### 6.2 Chat Completions Request Wire Format

**[VERIFIED]** (`guides/vision.md` L13-135, `api/create-chat-completion.md` L1618-1801):  
`message.content` becomes an array of `ChatCompletionRequestContentPart` objects (`minItems: 1`):
1. **Text part:**
   ```json
   { "type": "text", "text": "What is in this image?" }
   ```
2. **Inline Base64 `image_url` part (primary path for Gemini `InlineData`):**
   ```json
   {
     "type": "image_url",
     "image_url": {
       "url": "data:image/jpeg;base64,<BASE64_DATA>",
       "detail": "auto"
     }
   }
   ```
3. **External HTTP(S) `image_url` part:**
   ```json
   {
     "type": "image_url",
     "image_url": {
       "url": "https://example.com/image.jpg",
       "detail": "low"
     }
   }
   ```
4. **Files API `file` part:**
   - By `file_id`: `{"type": "file", "file_id": "file-api-..."}` (cannot combine `filename` with `file_id`).
   - Inline `file_data`: `{"type": "file", "file_data": "data:image/jpeg;base64,<BASE64>", "filename": "image.jpg"}` (`file_id` and `file_data` are mutually exclusive → `400`).

**`detail` values (`guides/vision.md` L123-128, `create-chat-completion.md` L1757):**
- `"low"`: downscaled to `512×512` before inference (faster/cheaper).
- `"high"`, `"original"`, `"auto"`: all currently keep the original image (before standard model resizing).

### 6.3 Limits, Role Restrictions & Image Tokenization

**[VERIFIED]** (`guides/vision.md` L153-188):

| Limit / Rule | Exact Value |
|---|---|
| Supported formats | JPEG, PNG, GIF, WebP (binary-sniffed) |
| Max request HTTP body size | **48 MiB** (inline base64 counts toward this) |
| Max single image size (base64 / external URL) | **32 MiB** |
| Max single image size (Files API `file_id`) | **64 MiB** |
| External URL length & fetch timeout | **8,192 chars** max; **60 s** download timeout |
| Max images per request | **600** |
| Max total image size per request | **64 MiB** without `file_id`; **200 MiB** including `file_id` |
| Max image dimension | **8,192 px** per side; drops to **4,096 px** per side when **15 or more** images are in one request |
| Image resizing & token cap | Below ~`544×544` scaled up; above scaled down to ~`1300×1300` total pixels (aspect preserved); **max 1,024 tokens per image** |
| Allowed message roles | `user`, `system`, and `tool` (`guides/vision.md` L185). **Images in `assistant` messages return `400`** |

*(Schema discrepancy note: `api/create-chat-completion.md` L1278 types `ChatCompletionRequestSystemMessage.content` as `string`, whereas `guides/vision.md` L185 explicitly states images are supported in `user`, `system`, and `tool` messages; `user` and `tool` content arrays are typed in OpenAPI L1319/L1439. Test `system` image arrays via live smoke test if ever needed.)*

---

## 7. Streaming SSE, Usage, Keep-Alives & Error Contract

### 7.1 `stream` & `stream_options`

**[VERIFIED]** (`api/create-chat-completion.md` L81-121, L341-354, L804-831):
- Set `"stream": true` and `"stream_options": {"include_usage": true}`.
- **Constraint (L808):** `stream_options` **must** be paired with `"stream": true`; setting `stream_options` when `stream` is `false` or omitted returns HTTP **`400`**.
- **Exact Chunk Usage Behavior (`create-chat-completion.md` L820-822):**
  > *"If set to `true`, all chunks in the stream will include a `usage` field, whose value is `null` on every chunk except the last one. If omitted or set to `false`, the `usage` field is absent from all chunks except the last one. Either way, the last chunk before the `data: [DONE]` message carries the token usage statistics for the entire request in its `usage` field. Note that no separate usage-only chunk is emitted: the statistics ride on the last content chunk, whose `choices` array always contains exactly one element that carries no new content and a non-null `finish_reason`."*

### 7.2 SSE Framing, Chunk Structure & Keep-Alives

**[VERIFIED]** (`api/create-chat-completion.md` L95-121, L653-777, L1186-1261; `quick_start/rate_limit.md` L83-92):
- Wire format: `Content-Type: text/event-stream`, lines of `data: <JSON>\n\n`, terminated by `data: [DONE]\n\n`.
- **Keep-alive handling (`rate_limit.md` L85-92):**
  - During queueing/congestion or safety review (`guides/safety.md` L83), streaming responses emit SSE comment lines:
    ```text
    : keep-alive
    ```
    (Non-streaming responses emit empty lines before the JSON body.)
  - If inference has not started after **10 minutes**, the server closes the connection.
  - **Gateway Requirement:** The Go SSE scanner **must** ignore blank lines and lines starting with `:` (SSE comments) without erroring or terminating, and should use an HTTP client without a short `ResponseHeaderTimeout` / body-read timeout (or reset an idle watchdog on `: keep-alive` comments, as DeepSeek's own `chat-demo` and `deepseek-harness` do).
- **Chunk JSON schema (`CreateChatCompletionStreamResponse`):**
  ```json
  {
    "id": "071f229d-daa0-4557-a580-106a22e8df73",
    "object": "chat.completion.chunk",
    "created": 1793084907,
    "model": "deepseek-flash",
    "system_fingerprint": "e72d3c7f663d3e1383b00b3884cb4501",
    "choices": [
      {
        "index": 0,
        "delta": {
          "role": "assistant",
          "reasoning_content": "...",
          "content": "",
          "tool_calls": []
        },
        "logprobs": null,
        "finish_reason": null
      }
    ],
    "usage": null
  }
  ```
- **Streaming `delta` nuances:**
  - First chunk typically carries `delta: {"role": "assistant", "content": ""}` (or `reasoning_content`).
  - During thinking, `delta.reasoning_content` streams incremental CoT text while `delta.content` may be omitted, `null`, or `""` (`guides/thinking_mode.md` L111-114). When answer text starts, `delta.content` streams text while `delta.reasoning_content` is omitted or `null`.
  - When `safety_check` / `title` / web tools are enabled, the final chunk's `delta` may also carry `refusal`, `title`, `annotations`, `server_tool_calls`, and `choices[0].server_tool_event` (`api/create-chat-completion.md` L690, L1230-1260).

### 7.3 `finish_reason` Values

**[VERIFIED]** (`api/create-chat-completion.md` L566-575, L733-742):

| DeepSeek `finish_reason` | Meaning | Recommended Gemini `FinishReason` Mapping Notes |
|---|---|---|
| `"stop"` | Natural stop or matched `stop` sequence | `STOP` |
| `"length"` | Hit `max_tokens` or context limit | `MAX_TOKENS` |
| `"tool_calls"` | Model emitted one or more tool calls | `STOP` (in Gemini, function calls use `finishReason: "STOP"` + `functionCall` parts) |
| `"content_filter"` | Blocked/omitted by content filter or safety review (`content` may be `""`, optional `refusal`) | `SAFETY` |
| `"insufficient_system_resource"` | Upstream inference cluster resource shortage interrupted generation mid-stream | Map to retryable/upstream error or `OTHER` (do not falsely cache/commit as clean `STOP`) |
| `"aborted"` | Generation interrupted | `OTHER` or stream error |

### 7.4 `usage` Object Fields

**[VERIFIED]** (`api/create-chat-completion.md` L1076-1185):
```json
"usage": {
  "prompt_tokens": 100,
  "completion_tokens": 50,
  "total_tokens": 150,
  "prompt_tokens_details": {
    "cached_tokens": 64
  },
  "prompt_cache_hit_tokens": 64,
  "prompt_cache_miss_tokens": 36,
  "completion_tokens_details": {
    "reasoning_tokens": 30
  }
}
```
- `prompt_tokens` == `prompt_cache_hit_tokens + prompt_cache_miss_tokens` (L1096).
- `prompt_tokens_details.cached_tokens` == `prompt_cache_hit_tokens` (L1110).
- `completion_tokens` includes reasoning tokens (and `safety_tokens` if `safety_check: {"level": "high"}`, L1148).
- `completion_tokens_details.reasoning_tokens` (optional `integer`) reports CoT reasoning tokens (L1140) → maps cleanly to Gemini `UsageMetadata.thoughtsTokenCount`.
- Context caching (`guides/kv_cache.md`) is automatic on disk (`prompt_cache_hit_tokens` maps cleanly to Gemini `UsageMetadata.cachedContentTokenCount`).

### 7.5 Error Payloads (HTTP 4xx/5xx & Mid-Stream HTTP 200 Failures)

#### HTTP Pre-Stream Status Codes
**[VERIFIED]** (`quick_start/error_codes.md` L5-16):

| HTTP Status | Meaning | Retryable? |
|---|---|---|
| `400` | Invalid Format (malformed JSON, missing `reasoning_content` with `tools`, unsupported `tool_choice` in thinking mode, `Content Exists Risk`, etc.) | No |
| `401` | Authentication Fails (wrong/missing API key) | No |
| `402` | Insufficient Balance | No |
| `408` | Request Timeout | Yes |
| `413` | Request Too Large (exceeds upload / 48 MiB body limit) | No |
| `422` | Invalid Parameters | No |
| `429` | Rate Limit Reached (concurrency `2500`/`500` or QPS exceeded) | Yes (respect `Retry-After`) |
| `500` | Server Error | Yes |
| `503` | Server Overloaded | Yes |
| `504` | Gateway Timeout | Yes |

#### JSON Error Body Shape
- **[VERIFIED]** DeepSeek's OpenAI-format endpoints use the standard envelope (`guides/search.md` L204-214, `chat-demo/src/services/api/client.ts` L46-57):
  ```json
  {
    "error": {
      "message": "...",
      "type": "invalid_request_error",
      "param": null,
      "code": "invalid_request_error"
    }
  }
  ```
- **[UNKNOWN]** `api/create-chat-completion.md` does not publish an OpenAPI schema listing every exact `error.type` / `error.code` string per HTTP status on `/chat/completions` (unlike `/anthropic/v1/messages`, which explicitly maps statuses to `invalid_request_error`, `authentication_error`, `billing_error`, `rate_limit_error`, `overloaded_error`, `api_error`). Parse `error.message` defensively and classify primarily on HTTP status code (matching `chat-demo/src/services/api/errors.ts`).

#### Mid-Stream / Post-200 Generation Failures
- **[VERIFIED]** (`guides/web_tools.md` L650-665): When a failure occurs *after* HTTP `200` headers are sent (e.g., inference timeout/interruption):
  - **Streaming Chat Completions:** *"The last chunk carries `error` with empty `choices`, and no `[DONE]` follows"* (i.e., `data: {"error": {...}, "usage": {...}}` or `choices: []`, then EOF without `data: [DONE]`).
  - **Non-streaming Chat Completions:** HTTP `200` with JSON body `{"error": {...}, "usage": {...}}` (`choices` absent/empty).
- **Gateway Requirement:** On every SSE JSON frame, check `frame.Error != nil` **before** reading `frame.Choices[0]` (avoid index-out-of-bounds panic on `choices: []`), and treat stream EOF without `data: [DONE]` / `finish_reason` as an incomplete/failed upstream stream.

---

## 8. Anthropic-Compatible Endpoint (`/anthropic`) Verification Note

**[VERIFIED]** (`guides/anthropic_api.md`, `api/create-message.md`, `guides/json_mode.md`, `api/create-chat-completion.md`):

DeepSeek exposes `https://api.deepseek.com/anthropic` (`POST /anthropic/v1/messages`). While it does accept explicit `deepseek-flash` and `deepseek-v4-pro` IDs (in addition to `claude-opus*` → `deepseek-v4-pro` and other `claude*` → `deepseek-flash`), **OpenAI Chat Completions (`https://api.deepseek.com/chat/completions`) is strictly superior for a Gemini ↔ DeepSeek Go gateway** for seven verified reasons:

| Capability | OpenAI Chat Completions (`/chat/completions`) | Anthropic Messages (`/anthropic/v1/messages`) | Winner for Gemini Gateway |
|---|---|---|---|
| Strict `max_tokens` enforcement | Strictly honored (`[1, 393216]`) | **May override caller's `max_tokens` upward** for certain Claude Code / OpenCode main-agent thinking requests (`guides/anthropic_api.md` L109) | **Chat Completions** |
| JSON Output (`response_format`) | Supports `{"type": "json_object"}` (needed for Gemini `responseMimeType: "application/json"`) | **`output_config.format` is ignored** (`api/create-message.md` L641) | **Chat Completions** |
| `tool_choice` forcing (non-thinking) | `required` and named function work cleanly (`none`/`auto` in thinking) | Doc inconsistency: `create-message.md` L685 says `any` is treated as `auto`; `anthropic_api.md` L141 says `any` forces in non-thinking / `400` in thinking | **Chat Completions** |
| Strict tool schema mode | Supported on `/beta` (`strict: true`) | Not documented | **Chat Completions** |
| `logprobs` / `top_logprobs` | Supported (`0..20`, including reasoning tokens) | Not supported | **Chat Completions** |
| Thinking replay model | Plain string `reasoning_content` (1:1 with Gemini `thought: true` `Part.text`) | Requires `thinking` blocks with `signature` / `signature_delta` tracking | **Chat Completions** |
| Token cache & reasoning stats | `prompt_cache_hit_tokens` + `prompt_tokens` (total) + `completion_tokens_details.reasoning_tokens` | `cache_creation_input_tokens` hardcoded `0`; `input_tokens` excludes cache hits | **Chat Completions** |

*(The only Anthropic-only feature — `defer_loading` / `tool_addition` / `tool_reference` — is not used by Gemini `GenerateContentRequest` anyway.)*

---

## 9. Live Smoke Test Verification Checklist

Run these minimal probes with `DEEPSEEK_API_KEY` before finalizing the Go translator's edge-case handling. Every item below corresponds to an **[UNKNOWN]** behavior not covered by official docs:

1. **Model Catalog & `/v1` Aliases:**
   - `GET https://api.deepseek.com/models` vs `GET https://api.deepseek.com/v1/models` — record exact live JSON returned (`id`, `max_output_tokens`, `effort`, any newly added Dec 2026 IDs) and confirm whether `/v1/models` returns `200` or `404`.
   - Confirm whether `"model": "deepseek-v4.1-flash-1017"` is rejected (`400`/`404`) or aliased.
2. **Token Limit Alias (`max_completion_tokens`):**
   - `POST /chat/completions` with `"max_completion_tokens": 16` (and `"max_tokens"` omitted) — verify whether it is silently ignored (generates >16 tokens), honored, or rejected (`400`/`422`).
3. **Thinking Mode Parameter Conflicts & Invalid Effort:**
   - Send `{"thinking": {"type": "enabled"}, "reasoning_effort": "none"}` and `{"thinking": {"type": "disabled"}, "reasoning_effort": "max"}` — verify precedence and default `max_tokens` behavior.
   - Send `"reasoning_effort": "ultra"` and `"reasoning_effort": "invalid"` on `/chat/completions` — verify whether `ultra` maps to `max` and whether invalid strings return `400` or `422`.
4. **`reasoning_content` Multi-Turn Tool Replay Edge Cases:**
   - Send `tools` + `thinking: enabled` with a prior assistant message (both with `tool_calls` and without `tool_calls`) where `reasoning_content` is: (a) omitted, (b) `null`, (c) `""` (empty string) — record exact HTTP status and `error.message` for each.
   - Send `tools` + `thinking: disabled` after a prior thinking assistant message without `reasoning_content` — verify whether `400` still triggers or is skipped when thinking is disabled.
   - Send `tools` + `tool_choice: "none"` without `reasoning_content` — verify if `tools` presence alone triggers `reasoning_content` validation.
5. **Tool Schema & Parallel Controls (Non-Strict Mode):**
   - Send typical Gemini-converted `parametersJsonSchema` keywords (`$schema`, `$defs`, `oneOf`, `additionalProperties: false`, nested objects) in non-strict mode on `https://api.deepseek.com/chat/completions` — verify none return `400`/`422`.
   - Send `"parallel_tool_calls": false` — verify whether ignored or rejected (`400`/`422`).
6. **Vision Edge Cases:**
   - Send an `image_url` block inside a `role: "system"` message (to reconcile `guides/vision.md` L185 vs `create-chat-completion.md` L1278).
   - Send an `image_url` block to `deepseek-v4-pro` — verify whether it returns `400` or silently replaces with `[Unsupported Image]`.
7. **HTTP Error & Mid-Stream Chunk Shapes:**
   - Trigger a deterministic `400` (e.g., `tool_choice: "required"` in thinking mode) and verify exact `{"error": {"message", "type", "param", "code"}}` JSON fields.
   - Verify whether first SSE chunk with `reasoning_effort: "high"` sends `delta: {"role": "assistant", "reasoning_content": ""}` or `{"role": "assistant", "content": ""}` and whether `delta.tool_calls` ever emits `arguments: ""`.

### 9.1 Live Verification Results (2026-12-05)

Provenance: live `api.deepseek.com` probe run on **2026-12-05** using the probe shapes in this section (the same requests executed by `deepseek-agy smoke`, plus raw `POST /chat/completions` calls). Status codes below are exact. No API key, prompt text, or account identifier is reproduced in this document.

#### Model catalog and routing

| Probe | Observed result |
|---|---|
| `GET /models` | HTTP `200`, exactly **2** models. `deepseek-flash` → name `DeepSeek-V4.1-Flash`, `context_window: 1048576`, `max_output_tokens: 393216`, `input_modalities: ["text","image"]`, `effort.supported_levels: ["low","high","max"]`, `effort.default_level: "high"`. `deepseek-v4-pro` → name `DeepSeek-V4-Pro`, `context_window: 1048576`, `input_modalities: ["text"]`. |
| `GET /v1/models` | HTTP `200` — the `/v1` prefix is live, resolving the **[UNKNOWN]** in §2.1. |
| `POST /chat/completions` with `"model": "deepseek-v4.1-flash-1017"` | HTTP `400` — the snapshot/build identifier is **not** a wire model ID, confirming the §3.1 gateway rule. |

#### Parameter aliases and validation

| Probe | Observed result |
|---|---|
| `max_completion_tokens: 16` (no `max_tokens`) | HTTP `200` — accepted, not rejected. The gateway still canonically sends `max_tokens`, because only `max_tokens` is documented with a bounded `[1, 393216]` contract (§4.6). |
| `reasoning_effort: "ultra"` | HTTP `200` — `ultra` is accepted on `/chat/completions` (mapped to `max`), resolving the **[UNKNOWN]** in §4.2. |
| `reasoning_effort: "invalid"` | HTTP `422` (`Invalid Parameters`) — not `400`. |

#### `reasoning_content` replay with `tools` + `thinking: {"type":"enabled"}`

| History shape | Observed result |
|---|---|
| Assistant message **with** `tool_calls`, `reasoning_content` omitted | HTTP `400`, `error.type: "invalid_request_error"`, message: *"The `reasoning_content` in the thinking mode must be passed back to the API."* |
| Assistant message **without** `tool_calls` (plain text turn), `reasoning_content` omitted | HTTP `200` |

The rejection is therefore deterministic for tool-calling assistant turns, which is exactly why the gateway replays `reasoning_content` on every assistant turn with `tool_calls` (§4.4 Rule B, and the 3-tier replay cache in `internal/replay/cache.go`).

#### Tool forcing, schemas, and parallelism

| Probe | Observed result |
|---|---|
| `tool_choice: "required"` with `thinking: {"type":"enabled"}` | HTTP `200`, with `reasoning_content: ""` in the response — the API does not hard-fail here, contrary to the prose in §5.2. The gateway nonetheless forces non-thinking (`thinking: disabled`, `reasoning_effort: "none"`) on forced `ANY`/named choices, because that behavior is explicitly documented and therefore predictable. |
| Non-strict schema containing `$schema`, `$defs`, `oneOf`, `additionalProperties` | HTTP `200` — accepted on the standard endpoint, resolving the **[UNKNOWN]** in §5.1. |
| `parallel_tool_calls: false` | HTTP `200` — accepted (the API is still documented as always-parallel, so the gateway does not rely on the flag; see §5.3). |

#### Vision role restrictions

| Probe | Observed result |
|---|---|
| `image_url` part inside a `role: "system"` message on `deepseek-flash` | HTTP `200` |
| `image_url` part inside a `role: "tool"` message on `deepseek-flash` | HTTP `200` |

Both confirm the `guides/vision.md` role list over the narrower `create-chat-completion.md` schema note (§6.3).

#### Account surface

| Probe | Observed result |
|---|---|
| `GET /user/balance` | HTTP `200`, body `{"is_available": true, "balance_infos": [...]}` where each entry carries `currency`, `total_balance`, `granted_balance`, `topped_up_balance`. |

#### Still unverified

1. `deepseek-v4-pro` behavior when an `image_url` part is sent (§6.1) — not exercised.
2. Whether streamed `function.arguments` fragments can arrive empty or split mid-UTF-8 (§5.4) — not observed in the probes.
3. Exact wire behavior of `{"thinking": {"type": "enabled"}, "reasoning_effort": "none"}` precedence (§4.3) beyond the HTTP status recorded in Probe 3.
