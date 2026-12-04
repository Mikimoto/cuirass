---
id: output-number-verify
tests: [TestNumberVerifier, TestVerifierTimeout, TestVerifierAskCtxCancel, TestVerifierRemoteMask, TestVerifierFailClosed, TestVerifierPrompt, TestNumberVerifierFullWidth, TestNumbers, TestRunTurn, TestTurnVerifierHangTimesOut, TestTurnHideResultNotInReview, TestNumberUnits, TestNumberVerifierUnits, TestTurnUserUnitNumbers, TestPureWrappersMatchEntity, TestPublicNumberFuncsRejectBadUnits, TestTurnUserNumbersDeduped, TestNewNumberUnits, TestNumberBookDropsNonFinite]
behaviors: [output-number-verify]
---
# NumberVerifier 標出對不到工具資料的數字，核對失敗時保留標記

## 義務

- `NumberVerifier(timeout)` 回傳一個 `Verifier`，放進 `AgentOptions.Verifiers` 使用。`timeout <= 0` 用預設 30 秒，不會無上限。
- 自訂單位（`NumberUnit{Name, Mult}`）設在 `AgentOptions.NumberUnits`，可以不設。NumberVerifier 從 `VerifyCtx.Units` 拿到同一份，遮蔽也用同一份（見 `send-pipeline-masking`）。單位不合法時 `New` 回 error（見 `agent-new-fails-closed`）：
  - `Name` 只能是 ASCII 英文字母，1 到 16 個字，分大小寫；不能重複。
  - `Mult` 必須是有限值且大於 1。
- 公開的 `ExtractNumbers`、`FindUnverified` 也帶 `units`，單位不合法時 panic。
- 自訂單位對整段對話所有工具的資料生效，工具資料放在第幾層都一樣。自訂單位不能改誤差上限、不能蓋掉內建單位。
- 它只在最終回答（不帶工具呼叫的那則）上跑。`error`、`aborted` 的訊息與帶工具呼叫的中間訊息不跑驗證器。
- 數字主張的抽取規則：
  - 帶小數點、帶單位，或整數部分大於等於 10 的數字才算。個位整數且無小數、無單位的不算，例如「近 5 日」。
  - 單位有 `%`、`％`、`億`、`萬`、`千元`。全形數字、小數點、逗號先轉半形。
  - 時間（`13:30`）與行首的清單編號（`1.`）不算數字。
  - 日期（`2026-08-23`、`2026年8月`、`10-20`、`10/20`）不算數字。用 `-` 或 `/` 寫的日期，後面接逗號或句點（含轉成半形的全形逗號）仍是日期；只有標點後面緊接數字時（`2026-08-23,5`）不算日期的結尾。用「年」「月」「日」寫的日期以那個字結尾，後面接什麼都不影響。
  - 自訂單位：數字後面沒有空白，或只隔同一行的空白（`\n`、`\r`、U+2028、U+2029 以外的空白），接著一整段 ASCII 英文字母，這段字母**整段等於**某個註冊的 `Name`，而且後面不是 ASCII 數字，才算帶這個單位。例：註冊 `K` 時，「1.5K」「1.5 K」是 1500；「1.5k」「12.5Kg」「15 March」「1.5」換行再接「K」都不算。內建單位先比。
  - 數字後面沒接合法的註冊單位時，抽取結果跟沒註冊單位時完全相同。
  - 自訂單位只用在回答這一側；工具資料裡的字串（例如 `"1.5 SOL"`）不套用。
- 已知數字來自本輪使用者訊息，以及整段對話中成功工具結果的 `details`（遞迴收，含字串裡的數字）。失敗的工具結果不收。`NumberBook` 上限 5000 個，超過丟最舊的。`NaN`、±Inf 不收（例如溢位的數字）。
- 使用者訊息另外收「數字後面緊接 ASCII 英文字母，或隔同一行空白接 ASCII 英文字母」的數字本體（不換算，個位整數也收），例如「1.5K」的 1.5、「5 SOL」的 5。前面接英數的（`TWD600`、`Q3`）不收。每個 text part 分開收。使用者訊息的數字去重後才加進 `NumberBook`，重複的值不會把其他數字擠出上限。這條不管有沒有註冊單位都生效。去重只處理同一則訊息裡的重複值；多收的數字仍會佔 `NumberBook` 的名額，對話很長時可能把較早的已知數字擠掉，讓原本對得上的數字被標記。
- 比對規則：依回答數字的小數位數四捨五入後相等，或相對誤差在 0.5% 以內，正負號不論。帶單位的另試原數與換算後的值（`億`、`萬`、`千元`），`%` 另試比率（除以 100）。
- 帶倍數的單位（內建 `億`、`萬`、`千元` 與自訂單位）另試單位尺度比對：已知數字先除以倍數，跟回答的數字本體比，依本體原文的小數位數（「2.0」是 1 位，上限 10 位）四捨五入相等，或相對誤差在 0.5% 以內。例：「1.5 SOL」（`SOL`=1e9）對得上 1,523,000,000；「1.5億」對得上 152,300,000。本體是 0 時不試。
- 內建單位另試除以 1000（千元資料）；自訂單位不試。
- 回答裡有對不到的數字時，final 階段先用 `VerifyCtx.Ask` 請模型複核一次，只認複核回覆裡以 JSON 字串陣列列出的數字原文。複核認可的不標記。
- 仍對不到的數字，在所在行尾加 ` ⚠未核對`，結尾補空行與 `有 N 個數字無法對到工具資料`。沒有未核對數字時，文字原樣不動。
- 複核失敗、額度用完、逾時（`timeout`）、取消、回覆不是 JSON 陣列、`Ask` panic，都保留標記，不放行。
- provider 是 remote 時：送去複核的工具資料與回答先套遮蔽。被遮掉的數字無法核對，不算錯，不標記也不送出。判斷哪些數字被遮掉時，用同一組自訂單位抽取。複核資料每段先遮再截，截斷處不會留下半個沒遮的數字。`hideResult` 的工具資料不進複核資料。
- 驗證器本身失敗或 panic（例如 `KnownNumbers` 失敗）時，`RunTurn` 保留原回答，把這則訊息的 `Message.Unverified` 設為 `true`，並寫稽核 `output_flag`，`Reason` 為 `驗證器失敗`。回答文字不加任何句子：模型寫得出同樣的句子，畫面分不出是誰寫的。`Unverified` 只有 cuirass 會設，app 照它在回答區外畫「這則回答未能完成核對」。
- 驗證器卡住時，這一輪不會被拖住。受本輪逾時管轄，逾時就中止。
- 這個標記只給畫面看，不影響其他防護。

## 原因

模型常把工具查到的數字算錯、記錯，或乾脆編一個（OWASP LLM09）。使用者看到有模有樣的數字就會信。把對不到工具資料的數字標出來，使用者才知道哪些要自己再確認。

數字對不到不一定是錯，可能是模型做了合理的四則運算或單位換算，所以先請模型複核一次，認可的才放過。

自訂單位是為了減少誤報：工具回 lamports、回答寫 SOL，或回答寫「1.5K」，原本會被標或根本沒被核對。照回答的位數在單位尺度上比對，是沒帶單位的數字本來就在用的規則。代價是整數本體的範圍會變寬：「3 K」對得上 2,500 到 3,499，「1億」對得上 50,000,000 到 149,999,999，內建單位也一樣；回答寫得越粗，能對上的範圍越大。0.5% 的誤差上限不變。使用者訊息多收數字，是為了回答照抄使用者寫的「1.5K」時不被誤標。複核失敗時保留標記而不放行，是因為「核對不了」不能當成「核對過了」。複核請求會把資料送出去，所以 remote 時一律先遮蔽，並且遮蔽要在截斷之前，否則截斷處剩下的半個數字會逃過遮罩。
