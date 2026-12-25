---
id: provider-error-redact
tests: [TestRedactFinalNoGrowth, TestProviderErrorRedactsHeaders, TestProviderErrorRedactsEncodedSecrets, TestAnthropicStreamErrorTruncated, TestProviderErrorBodyRedactsConfiguredKey, TestProviderErrorBodyRedactBeforeTruncate, TestProviderErrorTruncatedSecret, TestProviderErrorRedactsJSONEscapedSecret, TestProviderErrorRedactsOverlappingSecrets, TestProviderErrorTruncatedSecretRepeat, TestProviderErrorRedactsCombinedEscape, TestReadErrorBodyTrimBounded, TestRedactErrorTooLong, FuzzRedactWith]
behaviors: [provider-error-redact]
---
# provider 的錯誤訊息先遮掉設定裡的秘密與內建規則命中的機密，再截斷

## 義務

- 三家 provider（`anthropic-messages`、`openai-completions`、`google-generative-ai`）回傳的 `ErrorMessage`，不論來自 HTTP 錯誤本文、串流裡的錯誤事件或連線錯誤，都先遮蔽再截斷：
  - `APIKey` 與 `Headers` 的每個值換成 `[REDACTED]`；值是 `<scheme> <token>`（例如 `Bearer …`）時，至少 8 bytes 的 token 也另外比對。
  - `APIKey` 與每個 header 值（含 token）去掉頭尾空白後的形式也比對（送出時頭尾空白會被拿掉，伺服器回顯的是去掉後的值）；這些字串經 Go `%q` 跳脫、`encoding/json` 預設跳脫（`&`、`<`、`>` 換成 `\u0026` 等）、不跳脫 `&`、`<`、`>` 的 JSON 跳脫、JSON 把 `/` 跳脫成 `\/`（單獨，或跟前兩種 JSON 跳脫一起；PHP `json_encode` 預設兩個都做）、`url.QueryEscape`、`url.PathEscape` 後的形式也比對，換成 `[REDACTED]`。
  - 這些秘密的命中範圍與內建遮蔽規則都在原文上比對，命中範圍取聯集後一次換掉：先換掉一個秘密的話，包含它的另一個秘密（header 值是 `APIKey` 的一段）或規則（header 值剛好是 JSON 鍵名 `password`）會比對不到，留下前後片段或值。
- `APIKey` 或 header 值（去掉頭尾空白後）短於 8 字時不換：那不是可信的秘密（例如 `ollama`、`1`），換掉只會把錯誤訊息弄壞。
- 截斷照 UTF-16 code unit 算到 500；秘密跨過截斷點時不留半截。Anthropic 串流裡的 `error` 事件訊息也一樣截到 500 字。
- 錯誤送出前（`ErrorMessage`）三家都會再遮一次，網路、解碼這類沒經過前面遮蔽的錯誤靠這次遮。秘密是 `[REDACTED]` 標記的一段時（例如金鑰就是 `REDACTED`），再遮會讓已截好的訊息變長；最後這次遮完的長度不超過 500 與遮之前長度的較大者，超過就照 UTF-16 code unit 截掉（截的是遮完的文字，不會留下半截秘密）。
- HTTP 錯誤本文最多讀 64 KiB；讀滿上限時（可能被切掉），先去掉結尾那串不含空白的字，再反覆去掉跟任何 `APIKey`、header 值形式開頭相同的結尾，直到結尾不再變（去掉一個的開頭之後，前面完整秘密的後半可能變成新的結尾），才遮蔽。前面的內容遮完可能縮到 500 字內（整段私鑰換成一個標記、重複的秘密合併），切點上的半截秘密會落在留下的範圍裡。這只涵蓋設定裡的秘密；內建規則命中的機密在切點被切開時不保證遮到（例如引號包住、值裡有空白的 `PASSWORD="…"` 少了收尾引號就對不到規則；沒被切的本文少了收尾引號同樣遮不到）。讀滿上限、整段沒有空白的本文會被去成空字串，錯誤訊息只留狀態碼。去尾最多 64 輪（真正的半截秘密鏈只要幾輪），超過時整段捨棄、錯誤訊息只留狀態碼：秘密是前導空白加長 token、本文全是空白時每輪只去 1、2 個 byte，否則會跑上萬輪。
- 要遮的錯誤訊息超過 64 KiB 時（串流的錯誤事件可接近 8 MiB）不遮，整段換成固定文字 `provider 錯誤訊息過長,已略過`：遮蔽配置的記憶體是輸入的上百倍；換成固定文字不留原文，不會留下半截秘密。
- 串流裡不認得的 `stop_reason`、`finish_reason` 寫進錯誤訊息時也先遮再截。

## 原因

伺服器常在錯誤本文回顯收到的憑證，例如 `invalid key sk-…`。`APIKey` 不一定符合內建規則（自架服務的 key），`Headers` 常放 proxy 或閘道的憑證，同樣不符合規則。`ErrorMessage` 會進對話紀錄、畫面與 log，沒遮就外洩。先截再遮的話，秘密被切成短於規則門檻的半截，就遮不到了。
