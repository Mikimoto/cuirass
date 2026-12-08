---
id: tool-consent
tests: [TestConsentGrantedRuns, TestConsentDeniedReasons, TestConsentTimeout, TestConsentZeroTimeoutSkipsHook, TestConsentAbortWins, TestConfirmMarksCall, TestConsentGrantedAuditFailHalts, TestConsentNilDefensive, TestConsentBudgetNotRefunded, TestNewFSWriteNeedsConsent, TestNewConsentNeedsAudit, TestConfirmViaNew, TestFSWriteAuditHaltsByDefault, TestConsentHugeTimeout, TestConsentAbortBeforeAsk, TestFSExecConsentEveryCall, TestFSExecRejectedWithoutSandbox]
behaviors: [tool-consent]
---
# 寫檔、`fs`、`exec` 與 `Policy.Confirm` 標記的工具呼叫，要先經 app 的 `Consent` 同意才執行

## 義務

誰要問

- 宣告 `EffectsFSWrite`、`EffectsFS`、`EffectsExec` 的工具：每次呼叫都要問，開發者關不掉。
- 其他工具：`Policy.Confirm(name, args)` 回 true 才問。`Confirm` 是 nil 不問。`Confirm` panic、或參數深複本失敗，當成要問。`Confirm` 拿參數的深複本，改了影響不到工具與 `Consent` 收到的參數。
- 需要同意（有 `EffectsFSWrite`、`EffectsFS`、`EffectsExec` 工具或 `Confirm` 有設）時，`AgentOptions.Consent` 與 `AgentOptions.Audit` 都必填，否則 `New` 回錯（見 `agent-new-fails-closed`）。執行時仍防禦性檢查：要問而 `Consent` 是 nil，拒絕，原因 `未設定同意流程`。

流程（在 gate 之後、`tool` 稽核之前；沙箱裡跑的工具，在父 process、開子 process 之前問）

1. `Limits.ConsentTimeoutMs` 是 0：不呼叫 hook，直接拒絕，原因 `等候同意逾時`。
2. 呼叫 `Consent(ctx, ConsentRequest{Agent, Tool, Effects, Args})`。`Args` 是完整參數的深複本，不經 `AuditArgs` 過濾。
3. hook 在另一個 goroutine 執行，panic 當成 error。框架等三件事之一：hook 回答、`ConsentTimeoutMs` 到期、這一輪中止。hook 卡住不會拖住這一輪；被放棄的 hook 之後回來的結果丟掉。
4. 傳給 hook 的 ctx 帶 `ConsentTimeoutMs` 期限，框架不再等（逾時或中止）時取消。
5. 結果：

| 情況 | 結果 | `consent_denied` 的 `Reason` |
|---|---|---|
| `(true, nil)` | 寫 `consent_granted`，繼續到 `tool` 稽核 | — |
| `(false, nil)` | 拒絕 | `使用者拒絕` |
| 回 error 或 panic | 拒絕 | `同意流程失敗`；hook 的 ctx 已到期時是 `等候同意逾時` |
| 逾時 | 拒絕 | `等候同意逾時` |
| 這一輪中止（問之前已中止也算，這時不看設定、不叫 hook） | 照中止流程，工具不執行；不寫 `consent_denied`、不發 `tool_blocked` | — |

6. 拒絕時寫 `{Kind:"consent_denied", Tool, Agent, Args, Reason}`，發 `tool_blocked` 事件，模型收到的文字經過 `PublicReason`，跟 gate 擋下一樣。`consent_denied` 寫入失敗不影響結果。
7. 同意時寫 `{Kind:"consent_granted", Tool, Agent, Args}`。這筆寫不進去，**不管 `AuditFailure` 是什麼**都寫 `audit_halt` 並擋下，回給模型 `稽核寫入失敗`。同意了就一定有紀錄。
8. `Args` 依 `AuditArgs` 過濾。
9. 額度在 gate 已經預扣，拒絕不退還。
10. 同一輪的工具呼叫依序執行，但被放棄的 hook 可能還在跑時又呼叫 `Consent`，所以 `Consent` 必須能併發呼叫。
11. 一次同意只涵蓋這一次工具呼叫；`ToolCtx.Write` 在呼叫結束後撤銷（見 `tool-fs-write`），沙箱裡跑時呼叫結束就殺掉整個子 process 群組（見 `tool-sandbox`）。等候同意的時間算進這一輪的 `TurnTimeoutMs`。

## 原因

寫檔、在沙箱裡讀寫檔案與執行程式（`fs`、`exec`）與其他高風險動作，不該只靠模型判斷。被提示注入的模型會照著攻擊者的話叫工具動手，所以框架在執行前停下來，把決定交給 app：TUI 問人、Web 等使用者按鈕，或自動規則。

寫檔一律要問、開發者關不掉：這個 repo 的防護都不能關。沒人在旁的 agent 由 app 在 `Consent` 裡寫自動規則，決定一樣經過 app、一樣留紀錄。

任何失敗都當成拒絕（fail closed）：hook 沒設、回錯、panic、逾時，都不執行。hook 放在另一個 goroutine，是為了讓卡住的 hook 不會讓整輪連同中止一起卡死。

同意的紀錄寫不進去就不執行：事後查不到「誰同意了這次寫檔」，等於沒有同意。
