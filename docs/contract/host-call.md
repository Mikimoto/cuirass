---
id: host-call
tests: [TestHostCallDeclared, TestHostCallResultUndecodable, TestHostCallSchema, TestHostCallLimit, TestHostCallSequential, TestHostCallResultTooLarge, TestHostCallAudit, TestHostCallCanceledOnAbort, TestToolDoneCancelsHostCall, TestHostCallNewErrors, TestHostCallToolArgsCloneFails, TestToolDeclsCopied, TestRefundViaHostCall, TestRefundHostCallOrderMismatch, TestLookupOrderHostCallOrderMismatch, TestCreateTicketHostCallOrderMismatch]
behaviors: [host-call-declared, host-call-limits, host-call-cancel]
---
# 工具透過 `tc.Host` 只能呼叫自己宣告、開發者登記的主機呼叫，在父 process 執行

## 義務

設定

- `AgentOptions.HostCalls map[string]HostCall` 登記在父 process 執行的函式。`HostCall{Parameters Schema; Run func(ctx context.Context, call HostCallInfo, args map[string]any) (any, error)}`。
- `ToolDef.HostCalls []string` 宣告這個工具會用哪幾個主機呼叫。註冊時會被複製，之後改呼叫端的切片不影響主機呼叫的檢查。
- 下列情況 `New` 回 error：
  - `ToolDef.HostCalls` 有名稱不在 `AgentOptions.HostCalls` → `工具 <name> 宣告了未登記的主機呼叫:<hc>`。
  - `HostCall.Parameters` 不合法（規則同工具 schema：根層封閉 object、只用支援的關鍵字）→ `主機呼叫 <hc> 的 <schema 錯誤>`。
  - `Run` 是 nil → `主機呼叫 <hc> 缺少 Run`。
  - 主機呼叫名稱不符 `^[a-zA-Z0-9_-]{1,64}$` → `主機呼叫名不合法:<hc>`。

宣告與 schema（`host-call-declared`）

- 工具呼叫 `tc.Host(ctx, name, args)`：
  - `name` 不在這個工具的 `ToolDef.HostCalls`，或不在 `AgentOptions.HostCalls` → 回錯 `主機呼叫未宣告:<name>`，不執行。沒宣告任何主機呼叫的工具呼叫也一樣。
  - `args` 用 `Parameters` 的 schema 驗過才執行；不合 → 回錯 `主機呼叫參數不符 schema`，不執行。
- 准不准由父 process 依註冊時的宣告判斷，不看子 process 送來的任何能力欄位。
- `Run` 拿到的 `HostCallInfo{Agent, Tool, ToolArgs}`：`Agent`、`Tool` 由框架填入；`ToolArgs` 是這次工具呼叫**已通過 schema 與規則檢查**的參數的深複本。主機呼叫可以對照它，例如退款主機呼叫只退工具參數裡的那張訂單。
- 回給工具的值是 `Run` 結果經 JSON 來回後的值（沙箱裡跑與同一個 process 跑一致）。`Run` 回 error → 工具收到的錯誤訊息是 `err.Error()` 原文。`Run` panic → 工具收到 `主機呼叫失敗`。工具結果之後照常經機密遮蔽才到模型（見 `tool-result-untrusted`）。
- 每次主機呼叫寫一筆 `{Kind:"host_call", Tool, Agent, Name, Args, Reason}`：`Name` 是主機呼叫名稱（`AuditEvent.Name`）；`Args` 依這個工具的 `AuditArgs` 過濾（規則同 `audit-log`）；`Reason` 成功是 `""`，`Run` 回錯或 panic 是 `error`，中止、逾時、超過資源上限或工具呼叫已結束是 `aborted`。沒執行或結果丟棄時：
  - 宣告或 schema 不符 → 不執行，不寫。
  - 超過次數上限 → 不執行，不寫。
  - 結果轉成 JSON 超過 1 MiB、無法序列化或解不回（例如 `json.Number("1e400")`）→ 記 `error`。
  - 工具參數無法深複製 → 不執行 `Run`，工具收到 `主機呼叫失敗`，記 `error`。
  - 框架的 ctx（這次工具呼叫逾時、超過資源上限、已經結束，或這一輪中止）已結束才呼叫 → 不執行 `Run`，記 `aborted`。
  - 工具傳給 `tc.Host` 的 ctx：同一個 process 跑時不看；沙箱裡跑時，這個 ctx 已結束就回它的錯誤，請求不送出、不執行 `Run`、不寫稽核。
  - `Run` 已返回但框架的 ctx 同時結束 → 結果丟棄，記 `aborted`（副作用可能已發生）。
- 沒有沙箱的平台：工具在同一個 process 跑，`tc.Host` 直接呼叫同一個函式，宣告、schema、次數、稽核的規則相同。

上限與併發（`host-call-limits`）

- 每次工具呼叫裡的主機呼叫次數上限是 `Limits.HostCallsPerTool`（預設 32，檢查規則同其他 `Limits`）。超過 → 回錯 `主機呼叫次數超過上限`，不執行。
- 結果轉成 JSON 後超過 1 MiB → 回錯 `主機呼叫結果超過 1048576 bytes`。
- 主機呼叫的時間算進這次工具呼叫的 `ToolTimeoutMs`（見 `tool-sandbox`）。
- 同一次工具呼叫內的主機呼叫依序執行。`Run` 必須能併發：不同工具呼叫、不同 agent 會同時呼叫同一個 `Run`，被中止還沒返回的 `Run` 也可能跟下一輪重疊。

中止與逾時（`host-call-cancel`）

- `Run` 拿到的 `ctx` 在這次工具呼叫逾時、超過資源上限、已經結束，或這一輪中止時取消。
- ctx 結束時框架不等 `Run`：工具收到 ctx 的錯誤，稽核記 `aborted`，`Run` 之後回來的結果丟棄。結果丟棄，副作用可能已發生：`Run` 已經改了的狀態不會還原。

## 原因

所有工具都進沙箱之後，改動程式內狀態的工具（記憶體裡的 store）、連 HTTP 以外網路的工具（資料庫、Redis、gRPC）、要金鑰的工具會壞掉：子 process 改到的是複本，也開不了 socket。主機呼叫把這些東西留在父 process，工具只能經具名的函式存取。

這不是旁路：工具碰得到的只有開發者具名登記、這個工具有宣告、參數過 schema 的函式。但主機呼叫的程式碼本身不在沙箱裡，所以主機呼叫要保持窄小，不要做成通用的 shell 或檔案存取；工作全在主機呼叫裡的工具，沙箱隔離不到任何東西。

`HostCallInfo.ToolArgs` 給主機呼叫看已驗過的工具參數：`Policy.Rules` 檢查的是工具參數，主機呼叫比對它，才能確保被規則放行的那筆才是真正被處理的那筆。

中止時不等 `Run`：卡住的主機呼叫不能拖住中止。代價是副作用可能已發生，契約照實寫。
