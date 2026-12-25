---
id: tool-consent
tests: [TestConsentGrantedRuns, TestConsentDeniedReasons, TestConsentTimeout, TestConsentZeroTimeoutSkipsHook, TestConsentAbortWins, TestConfirmMarksCall, TestConsentGrantedAuditFailHalts, TestConsentNilDefensive, TestConsentBudgetNotRefunded, TestNewFSWriteNeedsConsent, TestNewConsentNeedsAudit, TestConfirmViaNew, TestFSWriteAuditHaltsByDefault, TestConsentHugeTimeout, TestConsentAbortBeforeAsk, TestFSExecConsentEveryCall, TestFSExecRejectedWithoutSandbox, TestConsentApprover, TestConsentApproverStaysInAudit, TestConsentLateApproverDropped, TestAuditFileWritesBy]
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
2. 呼叫 `Consent(ctx, ConsentRequest{Agent, Tool, Effects, Args})`，回 `(ConsentAnswer{OK, By}, error)`。`OK` 是同不同意，`By` 是誰決定的：使用者代號，或自動規則的名稱（例如 `auto:allow-tests`）。`Args` 是完整參數的深複本，不經 `AuditArgs` 過濾。
3. hook 在另一個 goroutine 執行，panic 當成 error。框架等三件事之一：hook 回答、`ConsentTimeoutMs` 到期、這一輪中止。hook 卡住不會拖住這一輪；被放棄的 hook 之後回來的結果丟掉。
4. 傳給 hook 的 ctx 帶 `ConsentTimeoutMs` 期限，框架不再等（逾時或中止）時取消。
5. 結果：

| 情況 | 結果 | `consent_denied` 的 `Reason` |
|---|---|---|
| `OK`，`By` 能用 | 寫 `consent_granted`（帶 `By`），繼續到 `tool` 稽核 | — |
| `OK`，`By` 是空的 | 拒絕 | `沒有核准者` |
| `OK`，`By` 不能用 | 拒絕，稽核不帶 `By` | `核准者名稱不能用` |
| 不 `OK` | 拒絕，`By` 能用才寫進稽核 | `使用者拒絕` |
| 回 error 或 panic（不看 `OK`，`By` 丟掉） | 拒絕 | `同意流程失敗`；hook 的 ctx 已到期時是 `等候同意逾時` |
| 逾時（到了期限才回答就算，跟同意同時發生也算；`By` 丟掉） | 拒絕 | `等候同意逾時` |
| 這一輪中止（問之前已中止也算，這時不看設定、不叫 hook） | 照中止流程，工具不執行；不寫 `consent_denied`、不發 `tool_blocked` | — |

6. `By` 能用，要同時符合：不是空的；是合法 UTF-8；最長 200 個 UTF-16 code unit；前後沒有空白；沒有控制字元、換行與看不見的字元（`unicode.IsGraphic` 不收的、預設可忽略字元、變體選擇符，以及畫成空白的 U+2800、U+13441、U+13442、U+1D159）；至少有一個字母或數字；機密遮蔽不會改到它。email 會被遮，所以不能用，改用帳號代號。框架只記 app 回報的值，不驗證身分。`By` 只寫進稽核：事件、給模型的文字、`Reason` 都不含它。
7. 拒絕時寫 `{Kind:"consent_denied", Tool, Agent, Args, Reason, By}`，發 `tool_blocked` 事件，模型收到的文字經過 `PublicReason`，跟 gate 擋下一樣。`consent_denied` 寫入失敗不影響結果。
8. 同意時寫 `{Kind:"consent_granted", Tool, Agent, Args, By}`。這筆寫不進去，**不管 `AuditFailure` 是什麼**都寫 `audit_halt` 並擋下，回給模型 `稽核寫入失敗`。同意了就一定有紀錄。自訂的 `AuditSink` 要連 `By` 一起存下來才能回 `true`，框架查不出 sink 漏存。
9. `Args` 依 `AuditArgs` 過濾。
10. 額度在 gate 已經預扣，拒絕不退還。
11. 同一輪的工具呼叫依序執行，但被放棄的 hook 可能還在跑時又呼叫 `Consent`，所以 `Consent` 必須能併發呼叫。
12. 一次同意只涵蓋這一次工具呼叫；`ToolCtx.Write` 在呼叫結束後撤銷（見 `tool-fs-write`），沙箱裡跑時呼叫結束就殺掉整個子 process 群組（見 `tool-sandbox`）。等候同意的時間算進這一輪的 `TurnTimeoutMs`。

## 原因

寫檔、在沙箱裡讀寫檔案與執行程式（`fs`、`exec`）與其他高風險動作，不該只靠模型判斷。被提示注入的模型會照著攻擊者的話叫工具動手，所以框架在執行前停下來，把決定交給 app：TUI 問人、Web 等使用者按鈕，或自動規則。

寫檔一律要問、開發者關不掉：這個 repo 的防護都不能關。沒人在旁的 agent 由 app 在 `Consent` 裡寫自動規則，決定一樣經過 app、一樣留紀錄。

任何失敗都當成拒絕（fail closed）：hook 沒設、回錯、panic、逾時，都不執行。hook 放在另一個 goroutine，是為了讓卡住的 hook 不會讓整輪連同中止一起卡死。

同意的紀錄寫不進去就不執行，沒寫明核准者也不執行：事後查不到「誰同意了這次寫檔」，等於沒有同意。會被遮蔽的名稱也擋下，否則稽核檔只剩 `[REDACTED:…]`，一樣查不到人。不為核准者開遮蔽的例外：它是執行期資料，不像工具名稱在 `New` 時就檢查過。
