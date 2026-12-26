---
id: agent-new-fails-closed
tests: [TestAgent, TestAgentRegistrationChecks, TestAgentLimitsValidation, TestNewRejectsNilAndZeroProvider, TestSchemaRejectsAtCompile, TestSchemaRoot, TestNewNumberUnits, TestAgentReadDirsValidation, TestNewFSWriteNeedsConsent, TestNewConsentNeedsAudit, TestNewConsentTimeoutLimit, TestNewBadWriteDirs, TestNewAgentNeedsRunner, TestPolicyExecCopied, TestNewAgentNilRunner, TestFSExecRejectedWithoutSandbox, TestNewAgentClosesDirsOnRunnerFailure, TestNoToolsSkipsRunner, TestSandboxMainRequired, TestSandboxMainUnregistered, TestSandboxMainMismatch, TestSandboxMainDuplicate, TestSandboxNoToolsSkipsChecks]
behaviors: [new-rejects-bad-tool, new-rejects-open-schema, new-rejects-bad-policy, new-rejects-bad-provider, new-rejects-bad-units]
---
# 設定不合法時 `New` 回 error，不帶著壞設定跑

## 義務

- `cuirass.New(o)` 對下列任一情況回傳 `error`，不回傳 `*Agent`。錯誤訊息指出是哪個工具、哪個欄位或哪個 provider。
- 工具（`AgentOptions.Tools`）：
  - `Name` 不符 `^[a-zA-Z0-9_-]{1,64}$`（含空字串、65 字、含引號或空白）。
  - `Name` 與前面的工具重複。
  - `Effects` 是 `EffectsFS` 或 `EffectsExec`，而這個平台沒有沙箱（Linux、macOS 以外），訊息為「這個平台沒有沙箱，不支援 fs/exec 工具」。Linux、macOS 上可以註冊（見 `tool-sandbox`；順序見下方「錯誤的先後」）。`EffectsFSRead`（唯讀，見 `tool-fs-read`）與 `EffectsFSWrite`（見 `tool-fs-write`）所有平台都可以註冊。
  - `Effects` 不是 `EffectsNone`、`EffectsNetwork`、`EffectsFSRead`、`EffectsFSWrite`、`EffectsFS`、`EffectsExec`（例如空字串）。
  - `ToolDef.HostCalls` 有名稱不在 `AgentOptions.HostCalls`，或 `AgentOptions.HostCalls` 有不合法的項目（名稱、schema、`Run` 是 nil），見 `host-call`。
  - `ToolDef.HTTPAuth` 非空而 `Effects` 不是 `EffectsNetwork`，見 `tool-http-auth`。
  - `ToolDef.HTTPAuth` 的主機不在 `AgentOptions.HTTPHeaders`，或 `HTTPHeaders` 的主機不在 `Policy.Hosts`，見 `tool-http-auth`。
- 工具 schema（`ToolDef.Parameters`）：
  - 根層沒有 `additionalProperties: false`，回傳的錯誤可用 `errors.Is` 對到 `entity.ErrSchemaNotClosed`。
  - 根層 `type` 不是 `"object"`。
  - 任何層級出現不支援的關鍵字（例如 `$ref`、`oneOf`、`format`、`patternProperties`、`multipleOf`）。支援的關鍵字只有：`type`、`properties`、`required`、`additionalProperties`、`items`、`enum`、`const`、`anyOf`、`minimum`、`maximum`、`exclusiveMinimum`、`minLength`、`maxLength`、`minItems`、`maxItems`、`pattern`、`description`、`title`、`default`。
  - 關鍵字的值型別不對（例如 `type` 是未知字串或陣列、`minLength` 是小數或負數、`required` 不是字串陣列、`items` 是陣列、`anyOf` 是空陣列、`additionalProperties` 不是布林）。
  - schema 無法轉成 JSON（含 func、NaN）。
  - 這些檢查在建立時做完，不會留到執行時才發現。
- 政策（`AgentOptions.Policy`）：
  - `Policy.Tools` 含未註冊的工具名，訊息為「policy.tools 含未註冊的工具:<名稱>」。`Policy.Tools` 為 `nil` 表示全部已註冊工具，空切片表示一個都不開，兩者都不回錯。
  - `Policy.Limits` 任一欄位（`PerTurn`、`PerSession`、`TokensPerSession`、`TurnTimeoutMs`、`MaxOutputTokens`、`ToolResultBytes`、`MaxModelCallsPerTurn`、`ConsentTimeoutMs`、`ToolTimeoutMs`、`HostCallsPerTool`、`ToolMemoryMB`、`ToolProcesses`、`PerTool` 的每個值）是負數或大於 2^53-1，訊息為「policy.limits.<欄位> 必須是非負整數:<值>」。欄位為 `nil` 用預設值（`ConsentTimeoutMs` 預設 120000、`ToolTimeoutMs` 預設 60000、`HostCallsPerTool` 預設 32、`ToolMemoryMB` 預設 2048、`ToolProcesses` 預設 256），`0` 是有效值。
  - `Policy.AuditFailure` 不是 `""`、`"halt"`、`"warn"`（例如 `"Halt"`），不會悄悄當成 `"warn"`。
  - `Policy.ReadDirs` 任一項是相對路徑、沒有 Clean 過（例如結尾帶 `/`）、是根目錄、不存在或不是資料夾，訊息以「policy.readDirs:」開頭。
  - `Policy.WriteDirs` 的規則同 `ReadDirs`，訊息以「policy.writeDirs:」開頭。
  - `Policy.Exec` 任一項不是絕對路徑、沒有 Clean 過、`EvalSymlinks` 後不是存在的一般檔案（資料夾也不行），訊息以「policy.exec:」開頭；沒有沙箱的平台上 `Policy.Exec` 非空，訊息為「policy.exec: 這個平台沒有沙箱」。只在 `Tools` 非空時檢查（`Tools` 為空時不建 runner）。
- 使用者同意（見 `tool-consent`）：
  - 需要同意時，`AgentOptions.Consent` 是 `nil` → 回錯，訊息為「有 fs-write、fs、exec 工具或 policy.confirm 時,consent 必填」。「需要同意」指有工具宣告 `EffectsFSWrite`、`EffectsFS`、`EffectsExec`，或 `Policy.Confirm` 不是 `nil`。
  - 需要同意時，`AgentOptions.Audit` 是 `nil` → 回錯，訊息為「有 fs-write、fs、exec 工具或 policy.confirm 時,audit 必填(同意要留紀錄)」。`nil` 會變成永遠回成功的 `NullAudit`，同意就沒有紀錄。
- 沙箱（見 `tool-sandbox`，Linux、macOS 上 `Tools` 非空時才檢查）：
  - 沒呼叫過 `SandboxMain`、`SandboxMain` 記下的錯誤（呼叫兩次、工具名重複）、工具名沒有用 `SandboxMain` 登記、同名工具的 `Effects`/`HostCalls`/`HTTPAuth` 與 `SandboxMain` 那份不一致。
  - 這台機器不能用沙箱：Linux 的架構不是 amd64、arm64（seccomp 不支援），Linux 的 landlock ABI 低於 3，macOS 的 `sandbox-exec` 不存在或無法執行（含已在 App Sandbox 裡），或量不到 process 用的資源（例如 Linux 的 `/proc` 掛了 `hidepid`；agent 自己是 PID 1 時看不出來，見 `tool-sandbox`）。訊息以「這台機器不能用沙箱:」開頭並說明原因，不退回同一個 process 跑。
  - `Tools` 為空時不檢查 `SandboxMain` 與機器能不能用沙箱。
- 錯誤的先後：工具名稱、schema 檢查最先；其次 consent／audit 必填；再其次平台拒絕 fs/exec 與沙箱錯誤。所以沒有沙箱的平台上，有 fs/exec 工具卻沒設 `Consent` 時，回的是 consent 必填。
- 建執行工具的 runner（含 `Policy.Exec` 檢查、試跑 `sandbox-exec`、查 landlock）排在其他所有檢查之後；這一步或平台拒絕 fs/exec 失敗時，`New` 關掉已開的 `ReadDirs`、`WriteDirs` 資料夾，不留下開著的檔案。
- provider 與 system：
  - `Providers` 為空或 `nil`，訊息為「至少要有一個 provider」。
  - `Providers` 含 `nil`，或含零值 `*cuirass.Provider`，訊息為「providers[<索引>] 是 nil」。
  - `Providers` 有兩個同名，訊息為「provider 名稱重複:<名稱>」。
  - `InitialProvider` 不是空字串，且找不到同名 provider，訊息為「找不到 provider:<名稱>」。
  - `System` 是 `nil`，訊息為「system 必填」。
- 自訂單位（`AgentOptions.NumberUnits`）：任一個 `Name` 不是 1 到 16 個 ASCII 英文字母、`Name` 重複，或 `Mult` 不是大於 1 的有限值，訊息以「number_units:」開頭並指出是哪一個。
- 合法的設定照常建立：`AuditFailure` 為 `""`、`"halt"`、`"warn"`，`Limits` 為 `0` 或 2^53-1。
- 這份 contract 不涵蓋 `LeakAllow` 太短的檢查，見 `output-prompt-leak`。

## 原因

框架的防護靠設定撐起來：工具白名單、封閉 schema、次數上限、稽核失敗策略。設定壞掉時，最危險的結果是靜默退化。負數上限會讓「次數 > 上限」的比較永遠不成立，等於沒有上限。`AuditFailure` 打錯字若變成 `warn`，稽核寫失敗就不會停下。沒封閉的 schema 讓模型可以夾帶任意參數。所以每一項都在 `New` 就失敗（fail closed），不留到執行時。

schema 不支援的關鍵字也一樣拒絕，不略過。若略過，開發者以為 `format`、`oneOf` 在擋輸入，實際上沒有。`fs`、`exec` 工具要在沙箱裡才能安全執行：有沙箱的平台（Linux、macOS）才能註冊，沒有沙箱的平台直接拒絕，比註冊了卻沒有隔離好。同理，Linux、macOS 上機器不能用沙箱時回錯，不悄悄退回不隔離的跑法。
