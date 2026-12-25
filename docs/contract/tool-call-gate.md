---
id: tool-call-gate
tests: [TestPastCalls, TestGatePastCalls, TestToolExecNotRun, TestPrepareRequestDropsNotRun, TestRuleSeesPastCalls, TestRulePastCallsAfterRestore, TestRulePastCallsFixed, TestProviderMessageNotShared, TestProviderArgsUncopyable, TestGate, TestGateRulePanicIsBlock, TestBudget, TestExecuteToolCall, TestToolExecPanicIsBlock, TestToolExecArgsCloned, TestToolExecPublicReasonPanicGeneric, TestAgentRestoreBudget, TestRunTurn, TestExtraArgRejectedBySchema, TestToolExecNotInAllowlist]
behaviors: [gate-tool-allowlist, gate-schema-check, gate-rules, gate-rules-past-calls, gate-call-limits]
---
# 每個工具呼叫都先過 schema、允許清單、額度、規則，任何一關擋下就不執行工具

## 義務

- 每個工具呼叫依固定順序檢查：schema，允許清單，額度，`Policy.Rules`，使用者同意（只有要問的呼叫，見 `tool-consent`），稽核。任何一關擋下，工具的 `Execute` 不會被呼叫，模型收到一則 `IsError` 的 toolResult。
- schema 關：
  - 工具名沒有註冊，或參數不符該工具的 `Parameters`，模型看到固定文字 `參數不符 schema`。
  - 工具的 `Parameters` 本身編譯失敗，也當成不符。
  - 這一關擋下的呼叫不計數、不寫稽核、不發 `tool_blocked` 事件。
  - `Parameters` 在註冊時必須是 `additionalProperties:false`，所以多餘的參數會在這一關被擋下，工具不會開始（不發 `tool_start`）。
- 允許清單關：工具已註冊，但名稱不在 `Policy.Tools`，擋下，原因是 `工具不在允許清單:<name>`。這種擋下不計入額度，`Cap` 為 false。
- 額度關（`Policy.Limits`，預設 `PerTurn` 20、`PerSession` 200）：
  - 計數發生在規則之前，被規則擋下的呼叫也計一次。
  - 依序檢查：session 用完，`PerSession`，`PerTurn`，`PerTool[tool]`。超過就擋下，`Cap` 為 true。
  - `PerSession` 超過的原因文字是 `本次對話工具呼叫已達上限(<PerSession> 次),請重啟`。
  - `PerTurn` 超過的原因文字是 `工具呼叫已達上限(<PerTurn> 次)`。
  - `PerTool` 超過的原因文字是 `<tool> 已達上限(<上限> 次)`，只影響該工具。
  - 單輪計數每輪開始清零；session 計數與「用完」狀態不清。
  - 還原的額度（`AgentOptions.Restore`）有任何壞值（零值、負數、非整數、null、缺欄位、未知欄位），整個 session 當成用完，之後每個呼叫都擋。
- 規則關：
  - `Policy.Rules` 依序執行，第一個回 `block=true` 的規則擋下。後面的規則不執行。
  - 規則回 `block=false` 就放行，不管 reason 寫什麼。
  - `block=true` 且 reason 為空字串，原因是 `規則擋下`。
  - 規則 panic、規則為 nil、或 gate 本身出錯，一律擋下，原因是 `規則檢查失敗`，不放行也不往外丟。
  - 規則拿到參數的深複本，改了也影響不到工具收到的參數與原本的 call。
  - 規則的 `RuleCtx.Privacy` 是這次呼叫當下的 provider 隱私；`RuleCtx.TurnCount(tool)` 回本輪該工具已計的次數，含這一次。
- 規則看得到先前的呼叫：`RuleCtx.Calls()` 回這個對話裡先前執行過的工具呼叫（`[]PastCall{Tool, Args, Effects}`），依時間順序，跨輪、跨 `Save`／`Session` 還原都有效。有沒有執行的記號（`Message.NotRun`）只由框架設，不送給 provider。
  - 算：已經開始執行的呼叫，包括同一批裡排在前面的。開始後失敗、逾時、被中止的也算，結果被丟掉也算。
  - 不算：這一次呼叫；沒開始執行的呼叫（schema、允許清單、額度、規則、同意、稽核擋下，`ToolTimeoutMs` 是 0，執行前就中止，模型回應出錯或中止）。
  - 分不出有沒有執行時算執行過：沙箱的子 process 起不來也算；沒有 `notRun` 標記的舊存檔，裡面每個有結果的呼叫都算（含當時被擋下的）。
  - 內容固定在這次檢查當下。規則留著 `RuleCtx`，之後或在別的 goroutine 再呼叫 `Calls()`，仍是當時的內容，看不到後來的呼叫。provider 交出模型回應時，框架先複製再往下處理，provider 之後再改自己的資料也不影響；參數不能複製（不是 JSON 能表示的值）時，這次回應當成出錯，不執行工具。
  - `Args` 是深複本，改了不影響紀錄；沒有參數時是空 map。舊存檔的呼叫可能沒通過 schema，`Args` 的形狀不保證。
  - `Effects` 是目前註冊的同名工具的宣告；已經沒有這個工具時是空字串，代表不知道。`EffectsNone`、`EffectsNetwork` 不代表沒碰過資料：主機呼叫與 HTTP 回應也是資料來源。
  - 呼叫與結果照順序配對，名稱與 id 都要相同；不只看 id，因為有些 provider 每次回應都從頭編號。對不上時 `Calls()` 回 nil，這次呼叫一律擋下，原因 `規則檢查失敗`，不管規則回什麼、有沒有自己 `recover`。
  - 只用 `AgentOptions.Restore` 還原額度時沒有對話紀錄，`Calls()` 是空的。
- 擋下的呼叫，gate 這一關寫兩種稽核：`block`（含 `Tool`、依 `AuditArgs` 過濾的 `Args`、`Reason`、`Agent`）；額度擋下另外寫一筆 `cap`。同時發 `tool_blocked` 事件，事件的 `Reason` 是真原因。
- 模型看到的擋下文字：
  - 預設就是上面的原因文字。
  - `Policy.PublicReason(tool, reason, cap)` 有設，就用它的回傳值。
  - `PublicReason` panic，模型看到固定文字 `工具呼叫被擋下`。
- `Cap` 為 true 的擋下，讓這一輪以 `cap` 結束（`turn_end` 的原因是 `cap`）。同一批的其他工具呼叫仍各自得到一則 toolResult，不會少結果。
- 管線本身出乎意料地 panic，模型看到固定文字 `工具執行失敗`，不帶任何未處理的文字。

已知限制（`RuleCtx.Calls` 擋不住的）：

- 工具自己記住資料，之後不經模型帶出去；同一個工具又讀又送（見 `tool-egress-allowlist` 的已知限制）。
- 參數看不出讀了什麼的工具（執行程式、連網、主機呼叫）：只能用 `Effects` 或工具名稱判斷。
- 換一個 `Agent`，或不帶存檔重新開始：紀錄是空的。
- 讀完之後切到 remote provider：規則不管 `SetProvider`，由訊息的 `Privacy` 與遮蔽處理。
- 使用者自己貼進來的機密，以及規則漏寫的工具組合。

## 原因

模型輸出不可信，工具呼叫是它能影響外界的唯一出口。所以工具執行前先驗證：參數要符合開發者宣告的 schema，工具要在開發者開放的清單內，次數要在額度內，開發者自訂的規則也要放行。任何一關出錯都當成擋，不當成放行，因為 fail-open 的防護等於沒有防護。

先計數再跑規則，是為了讓被規則擋下的呼叫也吃額度。否則模型可以用大量會被擋的呼叫反覆試探規則。schema 失敗與找不到工具不計數、不寫稽核，因為這類呼叫通常是模型格式錯誤，沒有碰到任何受保護的資源；真正有意義的稽核事件留給通過 schema 之後的擋下。`PublicReason` 讓開發者決定模型看到多少細節，事件與稽核仍保留真原因。

每一步單獨看都合法時，只看這一次呼叫擋不住：先讀客戶資料，下一輪再寄信到外面。`RuleCtx.Calls` 讓規則能看整段經過。紀錄不確定時往「執行過」的方向算，規則頂多多擋。

還原的額度不可信（來自檔案或應用層）。壞值一律視為用完，避免「解碼失敗就從 0 開始」讓額度被繞過。
