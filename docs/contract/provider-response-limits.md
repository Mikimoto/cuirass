---
id: provider-response-limits
tests: [TestParseSSELineLimit, TestParseSSETotalLimit, TestParseSSEOverLimitChunkNotDelivered, TestParseSSEOverLimitTrailingCR, TestProviderErrorBodyCapped, TestProviderStreamTooLarge, FuzzParseSSE]
behaviors: [provider-response-limits]
---
# provider 回應的讀取量有上限，超過就以 error 結束

## 義務

- HTTP 錯誤回應（4xx、5xx）的本文最多讀 64 KiB，之後的內容不讀。錯誤訊息照舊先遮再截到 500 字。
- 串流（SSE）一行最多約 8 MiB，超過時這則回覆以 `error` 結束，`ErrorMessage` 含 `SSE 單行超過`。
- 一則串流回應最多讀 64 MiB，超過時停止讀取，這則回覆以 `error` 結束，`ErrorMessage` 含 `SSE 回應超過`。不當成正常結束。跨過上限的那次讀取一個 byte 都不交出，裡面完整的事件（包括 `[DONE]` 這類結束事件）不會先送出再報錯。讀到上限之後，解析器先前留著的行（例如結尾 `data: [DONE]\r\r` 的最後一個 `\r`，要等下一個字元才知道是不是 `\r\n`）也不再處理。
- 三家 provider（`anthropic-messages`、`openai-completions`、`google-generative-ai`）行為相同。

## 原因

provider 回應是外部輸入。不設上限的話，壞掉或惡意的伺服器（或中間的 proxy）送一個 300 MiB 的回應，就能把 heap 推過 1 GB；一行不換行的資料會讓掃描 buffer 一直長。錯誤本文只用前 500 字，讀更多只是吃記憶體。超過上限要回明確的錯誤，不能像 `io.LimitReader` 那樣默默回 EOF，否則被截斷的回應看起來像正常結束。

上限取得寬：Gemini 把整個 functionCall 放在一行，寫檔工具的參數上限 2 MiB，JSON 跳脫後仍在 8 MiB 內；正常回應（含 thinking）遠小於 64 MiB。
