---
id: session-token-limit
tests: [TestBudgetTokens, TestBudgetTokensRestore, TestSessionTokensRoundTrip, TestTurnTokenCap, TestTurnTokenCharge, TestTurnTokenAsk, TestTurnTokenOddMaxTokens, TestTurnTokenParallelAsk, TestTurnTokenQueuedAskCancelled, TestAgentTokenLimit, TestProviderFullUsage]
behaviors: [session-token-cap, session-token-count]
---
# 一個 session 用掉的 token 到了上限，就不再呼叫模型

## 義務

### 上限

- `Limits.TokensPerSession` 是一個 session 的 token 上限，輸入加輸出一起算。`nil`（預設）= 不限制；`0` = 不准呼叫模型；負數或大於 2^53-1 時 `New` 回錯。
- 每次呼叫模型之前檢查：已用的 token ≥ 上限就不送出，寫一筆 `Kind == "cap"`、`Reason` 為 `本次對話 token 已達上限(<上限>)` 的稽核，這輪以 `cap` 結束。對話紀錄保留，之後的 `Prompt` 同樣以 `cap` 結束。
- 驗證器的 `Ask` 也檢查，到上限時回錯，不送出，不寫 `cap` 稽核。內建的 `NumberVerifier` 在文字裡保留 `⚠未核對`，`Message.Unverified` 是 `false`；自訂驗證器把錯誤傳回來時，`Unverified` 才是 `true`（見 `output-number-verify`）。這次 `Ask` 已扣的複核次數不退。
- 設了上限時，一輪裡的模型呼叫一次只送一個，同時進行的 `Ask` 排隊等前一個結束；排隊時自己的 ctx 就結束的不送出，也不預扣。沒設上限時照舊同時送。
- 送出前不知道實際用量，所以最後一次呼叫可能超出上限，計數最多超出一次呼叫的用量。中止、逾時的呼叫拿不到實際用量，只算預扣的數字。
- 換 provider 不重算，本機模型也算。

### 計數

- 有沒有設上限都計數。`Agent.Budget().Tokens` 是目前已用的 token。
- 送出前先預扣「輸入估算 + 這次的輸出上限」，回來後改成實際用量：
  - provider 回報的輸入、輸出用量大於 0 時用回報的值，兩者分開看。
  - 正常結束但沒回報（或回報 0、負數）時，用請求與回答的文字估算。
  - 出錯、或 provider 沒送完成訊息時，輸出算「這次的輸出上限」與回報值中較大的；輸入照上面的規則。
  - 中止、逾時時預扣的不退。輪結束後才回來的 `Ask` 也不退。
- 這次的輸出上限是 `Limits.MaxOutputTokens` 與 provider 的 `MaxTokens` 中較小的；provider 的值是 0 或負數時用 `Limits.MaxOutputTokens`。送給 provider 的請求也用這個數字，有沒有設 token 上限都一樣。
- 估算是粗估：ASCII 字母與空白 4 個一個 token，數字、標點與非 ASCII 字元各一個，16 字以上的長串 1.5 個字元一個。
- 內建 provider 回報的輸入含快取讀寫的 token（Anthropic）與工具使用的提示（Google），輸出含思考的 token（Google）。收到用量之後才出錯的回應也帶用量。

### 存檔

- `BudgetState.Tokens` 是 `*int`，JSON 鍵 `tokens`。`nil`（JSON 沒有這個鍵）代表不知道用了多少，例如舊版的存檔。
- 不知道用量時：沒設上限照常使用，計數維持不知道；設了上限就當成已到上限。
- `tokens` 是 `null`、負數、小數、字串或大於 2^53-1 時，照 `budget-restore-fail-closed` 整個 session 額度用完。
- 額度用完（`Exhausted`）又設了 token 上限時，也不再呼叫模型。沒設上限時只擋工具與複核，跟以前一樣。
- 舊版不認得 `tokens` 鍵：新版的存檔拿到舊版還原會鎖死。

## 原因

每輪都重送整份對話紀錄，同樣的呼叫次數，用掉的 token 可以差上百倍（LLM10 無上限的資源消耗）。只限次數擋不住花費。

用量以 provider 回報為準，沒有回報時寧可多算：少算等於上限失效。中斷的呼叫照樣計費，但拿不到用量，所以預扣的不退。舊存檔缺 `tokens` 不能當成 0，否則刪掉這個鍵就能重新計算；也不能一律鎖死，否則沒設上限的人升級後存檔全壞。

擋不住的事：provider 謊報用量；拿舊的合法存檔還原（見 `session-restore`）。金額不換算，價格由開發者依模型計算。
