---
id: provider-stream-error
tests: [TestOpenAIStreamError, TestGoogleProvider, TestOpenAIStreamIncomplete, TestGoogleStreamIncomplete, TestAnthropicToolCallTruncated, TestOpenAIToolCallTruncated, TestGoogleMaxTokensToolCall, TestAnthropicUnknownStopReasonToolCall, TestOpenAIUnknownFinishToolCall, TestGoogleToolCallNullArgs, FuzzProviderStream]
behaviors: [provider-stream-error, provider-stream-incomplete]
---
# provider 在串流中途回報錯誤或串流不完整時，這則回覆以 error 結束，不當成正常回答

## 義務

- OpenAI 相容 provider 的串流 chunk 帶頂層 `error`，或 `finish_reason` 是 `"error"` 時：
  - 回覆的 `StopReason` 是 `"error"`，不是 `"stop"`。
  - `ErrorMessage` 用 `error.message`；沒有就用 `error`。訊息先遮 API key，再截到 500 字（訊息超過 64 KiB 時不遮，整段換成固定文字 `provider 錯誤訊息過長,已略過`，見 `provider-error-redact`）。
  - 這則回覆不帶已收到的文字與工具呼叫，工具不執行。
- Google provider 的串流 chunk 帶頂層 `error` 物件時同樣以 `"error"` 結束，`ErrorMessage` 是 `<status>: <message>`（沒有 status 用 `error`），先遮再截到 500 字（訊息超過 64 KiB 時不遮，整段換成固定文字 `provider 錯誤訊息過長,已略過`，見 `provider-error-redact`）。`error` 不是物件也不是 `null` 時也以 `"error"` 結束；`"error":null` 當成沒有錯誤（很多 API 在正常事件送 `null`）。
- 串流不完整時以 `"error"` 結束，`ErrorMessage` 含 `串流提前結束`：
  - OpenAI 相容：沒收到非空的 `finish_reason`，也沒收到 `data: [DONE]`。只收到其中一個（有些相容服務只送一個）照常完成。這則回覆不帶已收到的文字與工具呼叫。
  - Google：沒收到 `finishReason`。
- OpenAI 相容：`finish_reason` 是 `length`，而某個工具呼叫的參數是空字串或解不開時，以 `"error"` 結束（`工具呼叫被 length 截斷`）。參數解不開或是 `null` 時不論 `finish_reason` 都是 `"error"`。
- 帶工具呼叫的回覆，結束原因不在認得的清單裡時以 `"error"` 結束，工具不執行：
  - Anthropic：`stop_reason` 不是 `end_turn`、`stop_sequence`、`tool_use`、`max_tokens`（例如 `model_context_window_exceeded`、`refusal`）。沒有工具呼叫時照舊當 `stop`。
  - OpenAI 相容：`finish_reason` 不是 `stop`、`tool_calls`、`function_call`、`length`（例如 `content_filter`）。只送 `[DONE]` 沒有 `finish_reason` 的照常；`stop` 加工具呼叫（相容服務常這樣送）照常。
- Google：`finishReason` 是 `MAX_TOKENS` 而回應帶 `functionCall` 時，以 `"error"` 結束（`工具呼叫被 MAX_TOKENS 截斷`）。`functionCall` 明確帶 `"args": null` 時以 `"error"` 結束（`工具呼叫參數是 null`），這個呼叫不放進內容；`args` 不是物件時同樣以 `"error"` 結束（`工具呼叫參數不是 JSON 物件`）。之前已收到的文字與工具呼叫照其他錯誤留在內容裡，工具一個都不執行（error 結束的訊息不跑工具）；沒送 `args` 或 `args` 是 `{}` 照常當成空物件。
- Anthropic 的 `tool_use` 區塊：
  - 累積的參數 JSON 解不開或不是物件時，以 `"error"` 結束（`工具呼叫的參數不完整或不是 JSON 物件`），不再留空物件交給工具。
  - `stop_reason` 是 `max_tokens`，而 `tool_use` 區塊還沒結束、或結束時沒收到任何參數時，以 `"error"` 結束（`工具呼叫被 max_tokens 截斷`）。
  - 正常結束（`tool_use` 等）時，參數是空字串或 `{}` 的沒有參數的工具照常完成。
- Google 的 `finishReason` 只有 `STOP`（`stop`，有工具呼叫時 `toolUse`）與 `MAX_TOKENS`（`length`）算正常結束；其他值（`SAFETY`、`MALFORMED_FUNCTION_CALL`、`OTHER`…）以 `"error"` 結束，`ErrorMessage` 含原值。
- 以 `"error"` 結束的回覆裡就算有工具呼叫，agent 也不執行。
- 已經中止（`ctx` 取消）時照舊以 `"aborted"` 結束。

## 原因

有些本機服務（例如 MTPLX）在 HTTP 200 的串流裡回報錯誤，例如記憶體不足。當成正常結束的話，agent 拿到一則空回答，開發者看不到錯誤，也無法重試。Anthropic provider 已經把串流裡的 `error` 事件當錯誤；OpenAI 相容 provider 要一致。

串流被切斷（斷線、proxy 截斷、伺服器當掉）時，斷點前收到的工具呼叫看起來完整，其實模型還沒說完。當成正常結束的話，agent 會執行一個模型沒打算送出的呼叫。Gemini 因安全過濾、呼叫格式錯誤等原因停下時也一樣，不是正常的回答。Anthropic 的工具參數被 `max_tokens` 截斷時，以前留空物件交給參數驗證，但沒有必填欄位的工具照樣會以 `{}` 執行。
