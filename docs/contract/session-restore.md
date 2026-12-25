---
id: session-restore
tests: [TestSessionNotRun, TestRulePastCallsAfterRestore, TestSessionRoundTrip, TestSessionTamper, TestSessionBadContent, TestSessionLockedRoundTrip, TestSessionEncodeRejectsInvalid, TestSessionEncodeAfterInf, TestSessionArgsStayFloat, TestSessionNullableFields, TestSessionKeysMatchTags, TestSessionArgsInvalidUTF8Keys, TestNewSessionConfig, TestSessionRestoreFailClosed, TestSessionAgentRoundTrip, TestSessionSaveAfterOverflowPrompt, TestSessionLockedRestoreNoAudit, TestSessionAuditPanic, TestSessionRestoreMasksRemote, TestSessionRestoreMaskFallback, TestSaveErrors, TestSessionKeyCopied, TestSessionViaNew]
behaviors: [session-save-signed, session-restore-fail-closed, session-config-required]
---
# session 存檔用 HMAC-SHA512 簽章，壞的存檔一律 fail closed

## 義務

### 存檔

- `Agent.Save()` 回一包不透明的 `[]byte`，內含對話紀錄（含每則訊息的 `Privacy`）、額度（`BudgetState`）、遮蔽集合 `MaskSet`、`NumberBook`（已知數字與最近工具資料）。
- 格式：`[1 byte 版本 = 1][payload][64 bytes HMAC-SHA512]`。HMAC 輸入是固定用途前綴 `cuirass-session\x00`、版本 byte、payload 原始位元組。前綴不寫進存檔。
- 沒有開始執行的工具呼叫，它的 toolResult 帶 `"notRun": true`；執行過的不寫這個鍵。規則的 `RuleCtx.Calls` 靠它分辨（見 `tool-call-gate`）。沒有這個鍵的舊存檔照常還原，每個有結果的呼叫都算執行過。不認得這個鍵的舊版把含 `notRun` 的存檔當成壞存檔。
- payload 是 JSON 物件，五個鍵 `messages`、`budget`、`mask`、`numbers`、`data` 都必填、都不能是 `null`、不准未知鍵。空集合寫成 `[]`。
- `Save` 簽章前先對自己的 payload 跑還原時的同一套驗證，不過就回錯。
- 下列情況 `Save` 回錯：沒有 `SessionKey`；一輪正在跑或排隊中（含排隊中的 provider 切換）；`Dispose` 之後。在 `turn_end` listener 裡呼叫一定回錯，要在 `Prompt` 返回後才存。

### 設定錯誤：`New` 回錯

- `SessionKey` 不是 `nil` 但短於 32 bytes（含長度 0，例如 `[]byte(os.Getenv("KEY"))` 沒設）。
- 給了 `Session` 但沒有 `SessionKey`。
- `Session` 和 `Restore` 同時給。
- 給了 `SessionKey` 但沒有 `Audit`。第一次啟動（還沒有存檔）就擋。
- `SessionKey` 會被複製，之後改呼叫端的 slice 不影響。

### 還原：壞的存檔 fail closed，`New` 不回錯

- 只有 `Session` 是 `nil` 時不還原。非 nil 的空 slice 算壞存檔。
- 解析順序：長度、驗章（常數時間比較）、版本、payload。版本 byte 在 HMAC 內，只改版本 byte 會被歸成簽章不符。
- 下列任一情況，`New` 照常回 agent，但對話紀錄為空、額度用完、`MaskSet` 與 `NumberBook` 為空，並嘗試寫一筆 `session_restore_failed` 稽核：
  - `format`：長度小於 65（含長度 0）。
  - `signature`：HMAC 不符（含金鑰不對、內容被改、被截斷）。
  - `version`：簽章正確但版本不認得。
  - `content`：簽章正確但 payload 有任何壞值：
    - 不是 JSON 物件、少鍵、多鍵、值是 `null`。
    - 額度照 `budget-restore-fail-closed` 的規則有任何壞值（見下方鎖死的例外）。
    - 訊息的 role 不是 `user`、`assistant`、`toolResult`；part 的 type 不是 `text`、`thinking`、`toolCall`；欄位型別錯（純量欄位是 `null` 也算，只有訊息的 `usage`、`content` 與 part 的 `args` 可以是 `null`）；有未知欄位（鍵名大小寫與欄位名稱不同也算，例如 `Usage`）；訊息、part、`usage` 物件裡有重複的鍵（跳脫還原後比較；`args` 裡面不檢查）。
    - `mask`、`numbers` 有元素不是有限的 JSON 數字；`data` 有元素不是字串。
- 稽核的 `Reason` 只會是 `format`、`signature`、`version`、`content` 之一，不含存檔內容。稽核寫入回錯或 panic 都不改變結果。
- 不做部分還原。
- `Budget().Exhausted` 為 `true` 加上 `Messages()` 為空，代表 agent 處於鎖死狀態，不能證明這次還原失敗：簽章正確、紀錄為空的合法鎖死存檔（例如還原失敗後沒對話就 `Save`）還原後看起來一樣。

### 合法的鎖死狀態

- 簽章正確、額度的 `session` 剛好是 `null`、其餘欄位（`turn` 的結構與計數、`tokens`）完全合法時，算合法的鎖死狀態：保留紀錄、`MaskSet`、`NumberBook`、`turn` 計數與 `tokens`，額度維持用完，不寫失敗稽核。
- 這個狀態來自一次還原失敗後 agent 繼續使用並再 `Save`。它會沿著存檔延續，失敗稽核只在第一次還原失敗時出現。
- 正常用完（`Session` 大於 `PerSession`，`Exhausted` 為 `false`）是合法計數，照原樣還原，之後的工具呼叫照樣被擋。

### 還原之後

- 訊息的 `Privacy` 照存檔的值用；缺少或不認得時照送出管線當 local。
- 還原的訊息走原本的送出管線：送 remote provider 前用還原的 `MaskSet` 遮蔽；遮蔽失敗丟掉所有 local 訊息並寫 `mask_fallback`。
- `Masking.Snapshot` 必須回完整的敏感數字集合，重啟後也一樣，不能只回本行程記憶體裡的狀態。`Collect` 或輪末 `Snapshot` 失敗被忽略時，靠送出時的 `Snapshot` 補回，重啟後這個前提不變。
- `NumberBook` 上限沿用 5000，存檔裡超過時丟最舊的；工具資料照順序重新加入，沿用 8000 字的截斷。
- 目前選用的 provider 不存，還原後用 `InitialProvider`。

### 開發者要注意

- 金鑰自己保管。agent 處於鎖死狀態時，不要用新的存檔覆寫原存檔，要另存（例如金鑰設錯時，原存檔其實是好的）。稽核寫入可能失敗，不能只靠有沒有 `session_restore_failed` 決定要不要保留原存檔。
- 存檔沒有加密，裡面的對話原文、敏感數字集合（`mask`）與工具資料（`data`）都是明文，存放位置的權限由開發者負責。

## 原因

存檔來自檔案或資料庫，不可信（LLM04）。只檢查值合不合法擋不住竄改：把訊息的 `Privacy` 從 `local` 改成 `remote`、刪掉 `MaskSet` 的數字，值都還合法，但 local 內容就會沒遮送到雲端。`MaskSet` 的數字來自 `Masking.Collect` 讀工具原始資料，這些資料不在訊息裡，無法重算。所以存檔要簽章，由開發者提供金鑰。

壞的存檔不回錯，理由同 `budget-restore-fail-closed`：回錯的話，開發者常會改成不帶存檔重開，額度就洗回 0。同樣的理由，空的存檔不能等於沒給，`Audit` 也要在第一次啟動就必填，不能等到第二次啟動才報錯讓人想拿掉存檔。

擋不住的事：

- 金鑰外洩。拿到金鑰就能自己簽存檔。
- 同一把金鑰簽的存檔可以互換（例如 A 使用者的存檔拿到 B 那裡還原）。要隔開就用不同金鑰。固定前綴只隔開「這是 cuirass session 存檔」這個用途。
- 拿一份舊的、簽章正確的存檔還原（rollback），額度會回到舊值。要擋得在外部存只增不減的計數器。`Restore` 也有同樣限制。
- 存檔不加密，保密由開發者負責；存檔大小由開發者控制。驗章在解析之前，不會解析未驗證的內容。

HMAC 是對稱式演算法，不需要換成 PQC：NIST IR 8547 §4.1.3 指出古典強度至少 128 bits 的對稱式演算法都達到 PQC 安全等級 Category 1 以上。用 SHA512 是額外餘裕，也對齊 CNSA 2.0。
