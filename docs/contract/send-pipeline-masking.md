---
id: send-pipeline-masking
tests: [TestPrepareRequest, TestMask, TestPublicAPINoDataTaps, TestCollectAPICatchesBypasses, TestTurnLateWritesRaceClean, TestE2EGolden, TestPrepareRequestNoMaskingNoMask, TestMaskUnits, TestNewNumberUnits, TestCollectGetsNormalizedDetails, TestMaskGroupedNumbers, TestMaskToolCallMeta, TestPrepareRequestMasksToolCallMeta, TestPrepareRequestRewriteKeepsToolPairing, TestAdversarialLinearTime, TestTestTagExportsNoBypass]
behaviors: [single-send-pipeline, remote-masking]
---
# 送進 provider 的請求只走一條送出管線，送 remote 前遮掉 local 輪的敏感數字

## 義務

- 框架送給 provider 的每一個請求都先經過送出管線，包含主對話與驗證器的 `VerifyCtx.Ask`。管線沒有第二個入口。
- 公開 API 沒有能看到或改走請求的管道。根套件匯出的欄位、參數與回傳值裡，型別是 func 或介面的，都要列在允許清單並寫理由。不得匯出 `LLMRequest`，不得有 `Stream` 方法，不得有 `net` 型別，不得有回傳訊息內容的函式（`Agent.Messages`、`Agent.Save` 例外：開發者讀、存自己的 session）。多一個少一個，`TestPublicAPINoDataTaps` 都失敗。
- 給框架自己測試用的旁路（`ToInternal`、`WrapProvider`，不經送出管線）只在專案專用的 `cuirass_internal_test` build tag 下存在。只帶通用的 `test` tag 建置（下游專案常這樣跑自己的測試）時，根套件沒有這些名稱。
- 管線依序做：
  - 複製訊息，之後的改動不影響呼叫端。
  - 套用 `AgentOptions.Rewrite`（有設才做）。
  - 對 remote provider 遮蔽。
  - 再複製一次，請求不持有外部參考。
- `Rewrite` 只拿到 content 的副本。它改不到 `role`、`privacy`、`ts`、`id`。它回 `error`、panic 或回 `nil` 切片時，該則用原內容。回非 `nil` 的空切片代表內容清空。
- `Rewrite` 改動了 `privacy` 為 remote 的訊息時，該則降為 local，讓它被遮。遮蔽在 `Rewrite` 之後，`Rewrite` 塞回去的原數字仍被遮。
- 只有 provider 的 `Privacy` 明確是 `local` 才不遮。`remote`、空值、打錯字都當 remote 遮。
- 工具結果的 `Details` 先做 JSON 正規化（轉成 `map[string]any`、`[]any`、`float64`、`string`、`bool`、`nil`），再交給 `Masking.Collect`；所有平台都一樣，沙箱裡跑與同一個 process 跑的行為一致。`Collect` 拿到的不是工具回的原始 Go 型別。
- 遮蔽時先呼叫 `Masking.Snapshot`，回傳的數字併進遮蔽集合，再遮：
  - 遮蔽集合裡的數字，在 local 訊息的 text、thinking、toolCall 參數（字串、數字與鍵名）與 `ErrorMessage` 裡換成 `▇▇`。鍵名遮完撞名時，依原鍵名排序，後面的加上 `_2`、`_3`…，值不互蓋。
  - local 訊息裡的工具名稱（toolCall 的 `Name` 與 toolResult 的 `ToolName`）只有在這次請求宣告的工具裡、而且不含遮蔽集合的數字時才原樣送出，否則換成 `masked_tool`。同一個名稱也出現在 remote 訊息時不換：remote 那則照樣原樣送出，換了 call 與 result 的名稱就對不上（Gemini 靠名稱配對）。`Masking.HideResult` 拿到的是原名。
  - local 訊息裡的 tool call ID（toolCall 的 `ID` 與 toolResult 的 `ToolCallID`）含遮蔽集合的數字、或配對的工具名稱被換掉時，換成 `masked_call_N`。同一個 ID 在整個請求裡換成同一個代號，代號不和請求裡現有的 ID 重複，所以 toolCall 與 toolResult 的配對不變。同一個 ID 也出現在 remote 訊息時不換：remote 那則照樣原樣送出，換了反而配不起來。
  - `privacy` 為 remote 的訊息不遮。沒有隱私標記的訊息當 local，會被遮。
  - `Masking.HideResult(tool)` 回 `ok` 時，該工具的 local 結果整則換成它回的那一行。
  - local 訊息用欄位白名單重建，多餘欄位不外帶。無法辨識的 part 與 role 丟掉。
  - 命中不看格式：千分位、全形數字、小數取整後的值都會遮。個位整數只在集合裡剛好有它時才遮。
  - 接在 `.` 或「數字,」後面的數字（`v.1234`、`5,1234`）照樣比對。
  - 用 `.`、`,`、`'`、`’`、`_`、空白（含 U+00A0、U+2009、U+202F）接起來的一整串數字（`1.234.567,89`、`1 234 567`、`1'234'567`、`1_234_567`），先整串比對：去掉分隔符號後的整數，或把最後一個 `.`、`,` 當小數點的值，任一個命中集合，整串換成一個 `▇▇`。整串沒命中時（例如整串把隔一個分隔符號的鄰近數字也接進來，像 `Q3 1 234 567`、`1.234.567,89 1.000,00`），再從每一段開始比對格式正確的分組子串：第一段 1 到 3 位，後面每段剛好 3 位、分隔符號一致，最多 6 段，可再接一個不同於分組符號的 `.` 或 `,` 與小數段；單一段接 `.` 或 `,` 與小數段（`1,5`）也算。每個起點取命中的最長子串，各起點命中的範圍重疊時合併成一個 `▇▇`（命中的數字可能把下一個數字的第一段當成小數接走，像 `1.234.567,2.345.678`，下一個數字剩下的段仍要比對）。整串後面（可隔空白）接單位（`K`、`M`、`萬`、自訂單位等）時，整串與接到最後一段的子串也乘上倍數比對（集合有 `1234567000` 時，`1 234 567K`、`1.234.567K` 換成 `▇▇K`）。其餘各段數字照一般規則比對。一般規則與帶倍數的寬鬆比對各做兩次，一次在原文上，一次在前面比對命中的字換掉之後的文字上，所有命中範圍取聯集後一次換掉：分組子串命中不會擋住整串帶倍數的金額（集合有 `1234` 與 `1234567890000` 時，`1,234,567,890K` 換成 `▇▇K`），前面命中換掉後才分開的數字也遮得到（集合有 `48` 與 `711000` 時，`48,711K` 換成 `▇▇,▇▇K`）。寧可多遮：例如集合有 `35` 時，`3.5` 也會被遮。
  - 帶倍數的寫法也遮：數字後面直接接，或隔同一行的空白接 `K`、`M`、`B`（大小寫都算，後面不能再接英文字母）、`AgentOptions.NumberUnits` 註冊的單位（整段英文字母等於 `Name`）、`萬`、`億`、`千元`，以及 `十`、`百`、`千` 接 `萬` 或 `億`（例如「5千萬」）。註冊了同名的 `K`、`M`、`B` 時，自訂倍數與內建倍數都試，註冊不會讓原本會遮的數字不遮。換算後的值命中集合，或集合裡的數字除以倍數後照數字本體的位數比對得上（同 `output-number-verify` 的單位尺度比對），數字本體就換成 `▇▇`。
  - NumberVerifier 對得上集合的數字（用同一份單位，含內建單位另試除以 1000、`%` 另試比率），遮蔽一定遮。
- 遮蔽任何一步失敗（`Snapshot` 回 error 或 panic、`HideResult` panic、遮蔽本身 panic），fail-closed：丟掉所有 local 訊息，只送 remote 訊息，並寫一筆 `Kind == "mask_fallback"` 的稽核。稽核寫不進去（含 panic）也照樣不送未遮的內容。
- 訊息裡有無法序列化的值時，`PrepareRequest` 回 error，不送請求。
- 沒設 `Masking`（`Snapshot`、`Collect`、`HideResult` 都是 `nil`）時，遮蔽集合是空的，不遮任何數字。框架不會自己猜哪些數字敏感。未宣告的工具名稱不看遮蔽集合，照樣換成 `masked_tool`。
- `System()` 回傳的提示詞與 `VerifyCtx.Ask` 的 `system` 參數不經遮蔽，原樣送出。
- provider 是 local 時，所有訊息都不遮。

## 原因

OWASP LLM 防護的核心是：local 輪看過的敏感資料，切到雲端 provider 之後不能跟著出去。要守住這點，只能有一條出口，而且遮蔽放在最後面。如果 `Rewrite` 之後還有別的 hook 能碰內容，或公開 API 讓開發者拿得到請求，任何一個疏忽都會繞過遮蔽。所以管線在遮蔽之後不碰內容，公開 API 也不交出請求，由 `TestPublicAPINoDataTaps` 逐一列舉鎖住。

遮蔽是 fail-closed：寧可丟掉 local 訊息，讓模型少看一點上下文，也不送出未遮的資料。`Masking` 由開發者決定要遮什麼，框架不內建敏感判斷，所以沒設就不遮。`System()` 是開發者自己寫的提示詞，不是 local 輪產生的資料，不在遮蔽範圍。
