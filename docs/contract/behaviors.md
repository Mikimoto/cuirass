# cuirass 對外行為清單

每個分組對應一份 Contract（`docs/contract/<id>.md`），細節與理由寫在 Contract 裡。

## 建立 agent（agent-new-fails-closed）

- `new-rejects-bad-tool`：工具名不符 `^[a-zA-Z0-9_-]{1,64}$`、重複、`Effects` 無法辨識、在沒有沙箱的平台宣告 fs/exec（`這個平台沒有沙箱，不支援 fs/exec 工具`）、宣告未登記的主機呼叫、沒設定 header 的 `HTTPAuth` 主機，或不是 `EffectsNetwork` 卻有 `HTTPAuth` 時，`New` 回 error；Linux、macOS 上 `Tools` 非空時，沒呼叫 `SandboxMain`、工具沒登記或宣告不一致、機器不能用沙箱也回 error（`fs-read`、`fs-write` 所有平台都可以註冊；consent／audit 必填的錯誤先於平台拒絕）
- `new-rejects-bad-units`：`NumberUnits` 的單位名稱不是 1 到 16 個 ASCII 英文字母、重複，或倍數不是大於 1 的有限值時，`New` 回 error
- `new-rejects-open-schema`：工具 schema 根層不是封閉的 object、用了不支援的關鍵字或值型別不對時，`New` 回 error
- `new-rejects-bad-policy`：`Policy.Tools` 含未註冊工具、`Limits` 是負數或超過 2^53-1、`AuditFailure` 不是 `""`/`halt`/`warn`、`ReadDirs` 不是存在的非根目錄絕對路徑（或沒 Clean 過）、`Policy.Exec` 不是 `EvalSymlinks` 後存在的一般檔案（`policy.exec:`）時，`New` 回 error
- `new-rejects-bad-provider`：沒有 provider、provider 是 nil 或重名、`InitialProvider` 找不到、`System` 是 nil 時，`New` 回 error

## 額度還原（budget-restore-fail-closed）

- `budget-restore-fail-closed`：還原的 `BudgetState` 有任何壞值，整個 session 額度直接用完，不從 0 重來

## session 的 token 上限（session-token-limit）

- `session-token-cap`：設了 `Limits.TokensPerSession` 時，已用的 token 到了上限就不再呼叫模型，寫 `cap` 稽核，這輪以 `cap` 結束；驗證器的 `Ask` 被擋時只回錯，不寫 `cap`，後續由驗證器決定（內建的 `NumberVerifier` 保留 `⚠未核對`）；最多超出一次呼叫；沒設定時不限制
- `session-token-count`：provider 沒回報用量、出錯、中止或逾時時寧可多算；舊存檔沒有 token 紀錄時，設了上限就當成已到上限

## session 存檔（session-restore）

- `session-save-signed`：`Agent.Save` 回 HMAC-SHA512 簽章的不透明存檔；一輪進行中、排隊中、`Dispose` 後、沒有 `SessionKey` 時回錯
- `session-restore-fail-closed`：`Session` 非 nil 且有任何問題（含長度 0、簽章不符、未知版本、內容壞值），紀錄清空、額度用完、嘗試寫 `session_restore_failed`（寫入失敗不影響結果），`New` 不回錯；簽章正確的鎖死狀態保留紀錄
- `session-config-required`：`SessionKey` 短於 32 bytes、有 `Session` 沒 `SessionKey`、`Session` 與 `Restore` 同時給、有 `SessionKey` 沒 `Audit` 時 `New` 回錯

## 一輪對話（turn-lifecycle）

- `prompt-queues`：`Prompt` 排隊，同一個 agent 同時只跑一輪；排隊中被取消或 agent 停用時不跑
- `abort-current-turn`：`Abort` 只中止目前這輪，排隊中的輪照跑，之後還能繼續問
- `set-provider-between-turns`：`SetProvider` 在輪與輪之間才生效，排在它前面的輪用舊 provider
- `system-reset-each-turn`：每輪開始才呼叫 `System()`，前面固定加 `SecurityPreamble`
- `turn-timeout`：本輪超過逾時就結束並寫 `timeout` 稽核；被放棄的工具與驗證器結果一律丟掉

## 送出管線與遮蔽（send-pipeline-masking）

- `single-send-pipeline`：所有送進 provider 的請求（含 `VerifyCtx.Ask`）都經過同一條送出管線，公開 API 沒有看到或改走請求的管道；測試用旁路只在 `cuirass_internal_test` tag 下存在
- `remote-masking`：`Details` 先 JSON 正規化再交給 `Masking.Collect`；有設 `Masking` 時，送到 remote provider 前遮掉 local 訊息的敏感數字（含歐式、空白、撇號、底線分組的數字，以及 toolCall 參數鍵名與 tool call ID 裡的數字）；local 訊息裡未宣告或含敏感數字的工具名稱換成 `masked_tool`；遮蔽失敗就丟掉 local 訊息並寫 `mask_fallback`

## 工具授權（tool-call-gate）

- `gate-tool-allowlist`：模型只能呼叫 `Policy.Tools` 開放的已註冊工具
- `gate-schema-check`：沒註冊的工具或參數不符 schema 時，工具不執行，模型看到 `參數不符 schema`
- `gate-rules`：`Policy.Rules` 第一個回 block 的規則擋下；規則 panic 也算擋下
- `gate-rules-past-calls`：規則用 `RuleCtx.Calls()` 看得到這個對話裡先前執行過的工具呼叫（名稱、參數、`Effects`），跨輪、跨存檔還原都有效；分不出有沒有執行時算執行過，紀錄對不上時擋下
- `gate-call-limits`：每 session、每輪、每個工具的呼叫次數有上限，超過擋下並讓這輪以 `cap` 結束

## 工具結果（tool-result-untrusted）

- `tool-result-redact`：工具結果與錯誤文字送進模型前先遮機密，命中時寫 `redacted` 稽核
- `tool-result-size-limit`：遮蔽之後依 `ToolResultBytes` 截斷，先遮再截，不留機密片段
- `tool-result-untrusted`：工具結果包成 `<untrusted-data>`，內容無法偽造標記

## 工具對外連線（tool-egress-allowlist）

- `egress-https-allowlist`：`ToolCtx.HTTP` 只連 https 且主機在 `Policy.Hosts`；不跟轉址，回應有大小與逾時上限，不讀 proxy 環境變數
- `egress-network-only`：只有宣告 `EffectsNetwork` 的工具能用 `ToolCtx.HTTP`；其他工具呼叫一律回錯，不送出請求

## 工具讀檔（tool-fs-read）

- `fs-read-allowlist`：宣告 `EffectsFSRead` 的工具透過 `ToolCtx.FS` 只能讀 `Policy.ReadDirs` 裡的一般檔案（`os.Root` 釘住），上限 2 MiB、必須是 UTF-8；擋下回 `blocked path` 並寫 `fs_block`；`EffectsFS` 也拿得到；其他工具呼叫 `tc.FS` 回錯

## 工具寫檔（tool-fs-write）

- `fs-write-allowlist`：宣告 `EffectsFSWrite` 的工具透過 `ToolCtx.Write` 只能原子地寫 `Policy.WriteDirs` 裡的一般檔案（`os.Root` 釘住），上限 2 MiB、必須是 UTF-8、唯讀目標不蓋；擋下回 `blocked path` 並寫 `fs_block`（`Reason:"write"`）；`EffectsFS` 也拿得到；`Write` 在這次呼叫結束後撤銷

## 沙箱（tool-sandbox）

- `sandbox-all-tools`：Linux、macOS 上每一個工具呼叫（不分 `Effects`）都在被作業系統鎖住的子 process 裡執行，執行的是 `SandboxMain` 登記的那份；runner 只依編譯目標選、不對外公開；其他平台在同一個 process 跑並寫 `sandbox_unavailable`
- `sandbox-machine-required`：Linux、macOS 上有工具時，沒呼叫 `SandboxMain`、工具沒登記或宣告不一致、Linux 架構不是 amd64/arm64、landlock ABI 低於 3、`sandbox-exec` 不能用，`New` 回 error，不退回同一個 process；`Tools` 為空時不檢查
- `sandbox-fs-exec`：子 process 一律碰不到網路（Linux 連 socket 都開不了；macOS 開得了 socket，但連線、bind、送封包都被拒）；只有 `fs`、`exec` 能直接讀 `ReadDirs`/`WriteDirs`、寫 `WriteDirs`，只有 `exec` 能執行 `Policy.Exec` 的檔案（Linux 動態連結 binary 下所有工具都能經 `ld.so` 執行讀得到的 ELF）；Linux 上 `exec` 以外的工具改不了檔案的權限、擁有者、時間與延伸屬性，所有工具都不能監看路徑（inotify、fanotify）或讀延伸屬性（`stat`、`readlink` 擋不了）；環境變數只給最小集合（macOS 上工具仍讀得到父 process 啟動時的環境變數與 argv，祕密不要放那裡）；啟動時自我檢查沒過就不執行工具
- `sandbox-lifetime`：每次工具呼叫結束（含逾時、中止）都殺掉整個子 process 群組與子 process 本身，收到結果後最多等 200ms；Linux 擋 `setsid`、`setpgid`，macOS 擋不到（子 process 本身換了群組也一定被殺）；macOS 重複殺到群組清空（正在 fork 的程式殺一次會漏），2 秒內不能確認清空時寫 `sandbox_cleanup_failed`
- `sandbox-ipc-untrusted`：父子經專用 pipe 傳長度前綴 JSON，單則上限 8 MiB；stdout、stderr 不進結果；准不准由父 process 依宣告判斷；子 process 起不來寫 `sandbox_spawn_failed`，沒送結果就結束或訊息壞掉寫 `sandbox_crash`，工具結果為 `工具執行失敗`
- `tool-timeout`：單次工具呼叫超過 `Limits.ToolTimeoutMs`（預設 60000，0 代表不執行）時結果為 `工具執行逾時` 並寫 `tool_timeout`，與一輪逾時、中止分開
- `tool-resource-limits`：Linux、macOS 上一次工具呼叫（整個 process 群組）的記憶體超過 `Limits.ToolMemoryMB`（預設 2048）或 process 數超過 `Limits.ToolProcesses`（預設 256）時停掉，寫一筆 `tool_limit`，這輪繼續；由父 process 定期量，會超過一段才停，不是硬上限；`0` 代表不執行；量不到時 `New` 回 error

## 主機呼叫（host-call）

- `host-call-declared`：`tc.Host` 只能呼叫工具在 `ToolDef.HostCalls` 宣告、`AgentOptions.HostCalls` 有登記、參數過 schema 的主機呼叫，在父 process 執行並拿到已驗過的工具參數；每次寫 `host_call` 稽核
- `host-call-limits`：每次工具呼叫的主機呼叫次數上限 `Limits.HostCallsPerTool`（預設 32），結果 JSON 上限 1 MiB；同一次工具呼叫內依序執行，`Run` 必須能併發
- `host-call-cancel`：工具逾時或中止時 `Run` 的 ctx 取消，框架不等 `Run`，結果丟棄，副作用可能已發生，稽核記 `aborted`

## HTTP 金鑰注入（tool-http-auth）

- `http-auth-inject`：`HTTPHeaders` 的 header 只在宣告了該主機 `HTTPAuth` 的工具經 `tc.HTTP` 連到那個主機時由父 process 注入，同名 header 以設定為準；主機不在 `Policy.Hosts`、宣告的主機沒設定，或不是 `EffectsNetwork` 的工具設了 `HTTPAuth` 時 `New` 回 error
- `http-auth-redact`：`HTTPHeaders` 的每個值都當金鑰加進機密遮蔽，`<scheme> <token>` 形式另外比對至少 8 bytes 的 token（依原值切出、量長度）；回應 header、body 與連線錯誤裡另外比對兩者經 Go `%q` 跳脫後的形式，工具結果裡另外比對兩者 JSON 跳脫後的形式；回應 header 與 body 裡的金鑰值在交給工具前換成 `[REDACTED]`，名稱含金鑰的回應 header 整個丟掉；工具結果與連線錯誤裡，金鑰與遮蔽規則都依原文判斷，金鑰是鍵名的一段時依鍵名的規則仍生效

## 使用者同意（tool-consent）

- `tool-consent`：`EffectsFSWrite`、`EffectsFS`、`EffectsExec` 的工具每次呼叫、`Policy.Confirm` 回 true 的呼叫，要 `AgentOptions.Consent` 同意並寫明核准者（`ConsentAnswer{OK, By}`）才執行；沒寫核准者、名稱不能用（例如會被遮蔽）、hook 沒設、回錯、panic、逾時、拒絕都不執行，寫 `consent_denied`；同意寫 `consent_granted`（核准者在 `by`），寫不進去一律 halt

## local provider（local-provider-loopback-only）

- `local-provider-loopback-only`：`Privacy: local` 的 provider 只能連 loopback，`CreateProvider` 與撥號時都檢查；privacy 值無法辨識一律當 remote；沒明填時有自訂 `Headers` 或 `APIKey` 一律當 remote

## provider 串流錯誤（provider-stream-error）

- `provider-stream-error`：OpenAI 相容串流中途回報錯誤（頂層 `error` 或 `finish_reason: "error"`）時，回覆以 `error` 結束並帶錯誤訊息，不當成空的正常回答
- `provider-stream-incomplete`：串流不完整（OpenAI 相容沒收到 `finish_reason` 也沒收到 `[DONE]`；Google 沒收到 `finishReason`、串流裡有 `error`、結束原因不是 `STOP`/`MAX_TOKENS`；Anthropic 的工具參數 JSON 解不開或不是物件、`max_tokens` 時工具區塊沒結束或沒收到參數；OpenAI 相容 `length` 時工具參數是空字串或解不開；Google `MAX_TOKENS` 時帶 `functionCall`、`functionCall` 明確帶 `"args": null`；帶工具呼叫而結束原因不認得）時，回覆以 `error` 結束，工具呼叫不執行

## provider 錯誤訊息（provider-error-redact）

- `provider-error-redact`：provider 的 `ErrorMessage` 先遮 `APIKey`、每個 `Headers` 值（含 `<scheme> <token>` 的 token、常見編碼形式）與內建規則（在原文上取聯集），再截到 500 字；超過 64 KiB 的訊息整段換成固定文字；短於 8 字的值不換

## provider 回應上限（provider-response-limits）

- `provider-response-limits`：HTTP 錯誤本文最多讀 64 KiB；SSE 單行超過約 8 MiB、整則串流超過 64 MiB 時停止讀取，回覆以 `error` 結束並帶明確訊息

## Apple fm 工具參數（provider-applefm-schema）

- `provider-applefm-schema`：`Compat.AppleFM` 送出的工具參數每個欄位都有型別；可空欄位取非 null 的型別，參數驗證仍用原 schema

## 系統提示詞外洩（output-prompt-leak）

- `output-prompt-leak-block`：訊息（含工具名稱與參數鍵名）含系統提示詞的連續 20 字片段時整則攔下，工具呼叫不執行，這輪以 `blocked` 結束
- `new-rejects-short-leak-allow`：`LeakAllow` 有正規化後短於 20 字的句子時，`New` 回 error

## 不安全連結（output-unsafe-links）

- `output-unsafe-links`：每則進對話紀錄與畫面的訊息拿掉非 https 連結（網址先解開跳脫與 HTML entity，含參考式定義與 autolink），markdown 圖片（各種寫法與 `<img>`）一律拿掉，其他原始 HTML 標籤的 `<` 換成 `&lt;`

## 數字核對（output-number-verify）

- `output-number-verify`：`NumberVerifier` 在最終回答標出對不到工具資料的數字，可在 `AgentOptions.NumberUnits` 註冊自訂單位（遮蔽共用同一份）；驗證器失敗時設 `Message.Unverified` 並寫 `output_flag`

## 稽核（audit-log）

<<<<<<< HEAD
- `audit-events`：工具呼叫（`tool`）、擋下（`block`、`cap`）、出口擋下（`egress_block`）、讀檔擋下（`fs_block`）、逾時（`timeout`）、工具逾時（`tool_timeout`）、工具超過資源上限（`tool_limit`）、主機呼叫（`host_call`，名稱在 `name`）、沙箱子 process 起不來（`sandbox_spawn_failed`）或異常結束（`sandbox_crash`）、暫存目錄刪不掉（`sandbox_cleanup_failed`）、沒有沙箱的平台（`sandbox_unavailable`）、輸出攔截（`output_block`）、遮蔽（`redacted`）、稽核中止（`audit_halt`）各寫一筆
||||||| f619618
- `audit-events`：工具呼叫（`tool`）、擋下（`block`、`cap`）、出口擋下（`egress_block`）、讀檔擋下（`fs_block`）、逾時（`timeout`）、工具逾時（`tool_timeout`）、主機呼叫（`host_call`，名稱在 `name`）、沙箱子 process 起不來（`sandbox_spawn_failed`）或異常結束（`sandbox_crash`）、暫存目錄刪不掉（`sandbox_cleanup_failed`）、沒有沙箱的平台（`sandbox_unavailable`）、輸出攔截（`output_block`）、遮蔽（`redacted`）、稽核中止（`audit_halt`）各寫一筆
=======
- `audit-events`：工具呼叫（`tool`）、擋下（`block`、`cap`）、出口擋下（`egress_block`）、讀檔擋下（`fs_block`）、逾時（`timeout`）、工具逾時（`tool_timeout`）、主機呼叫（`host_call`，名稱在 `name`）、沙箱子 process 起不來（`sandbox_spawn_failed`）或異常結束（`sandbox_crash`）、暫存目錄刪不掉或不能確認群組清空（`sandbox_cleanup_failed`）、沒有沙箱的平台（`sandbox_unavailable`）、輸出攔截（`output_block`）、遮蔽（`redacted`）、稽核中止（`audit_halt`）各寫一筆
>>>>>>> feature/darwin-kill-forks
- `audit-correlation`：agent 寫的每筆稽核帶執行編號（`run`）、序號（`seq`）、輪次（`turn`，建立時寫的沒有）與 agent 名稱（`AgentOptions.Name`），由框架填，工具改不掉
- `audit-declared-args-only`：稽核只記工具 `AuditArgs` 列出的原始型別參數，字串先遮再截
- `audit-file-safe`：`NewFileAudit` 寫 JSON Lines，檔案 0600，symlink、非一般檔案與 hardlink 數不是 1 的檔案拒寫，檔案或目錄被改成不可寫照樣寫得進去，寫入失敗會警告（恢復後再失敗會再警告），可經 `io.Closer` 關閉
- `audit-tamper-evident`：`NewSignedFileAudit` 每行用 HMAC-SHA512 簽章並編號，`VerifyAudit` 列出被改、被刪、被插入、順序不對的地方；整段執行被刪與尾端被截的限制寫在契約
