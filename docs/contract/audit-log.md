---
id: audit-log
tests: [TestExecuteToolCall, TestEgressBlockAuditedViaRoot, TestRunTurn, TestResolveProviderPrivacy, TestCreateProviderLocalOverrideErrors, TestFileAudit, TestAuditFilePerms, TestAuditFileSymlinkRefused, TestAuditFileFiltersArgs, TestAuditFileNonFiniteNumbers, TestAuditFileOptionalFields, TestAuditFileWritesName, TestAuditFileRunFields, TestAuditFileKeepsNames, TestAuditFileWritesBy, TestAuditRunSeq, TestAuditSeqGapOnFailure, TestAuditTurnFollowsCall, TestAuditEveryRecordTagged, TestAuditAbandonedAskKeepsTurn, TestAuditSeqConcurrent, TestAuditTurnNumbering, TestAuditTurnReachesRunner, TestAgentName, TestAuditFileConcurrent, TestAuditFileFIFORefused, TestAuditFileFIFOWithReaderRefused, TestAuditFileWarnReentrant, TestAuditFileNoNofollowRefuses, TestAuditFileSurvivesChmod, TestAuditFileReopensReplaced, TestAuditFileWarnsAgainAfterRecovery, TestAuditFileSurvivesUnreachableDir, TestAuditFileRepairsModeOnOpen, TestAuditFileChmodRace, TestAuditFileRejectsHardlink, TestAuditFileClose, TestSealAuditLine, TestVerifyAuditClean, TestVerifyAuditTamper, TestVerifyAuditPredecessor, TestVerifyAuditKeys, TestVerifyAuditLimits, TestVerifyAuditInput, TestLastAuditRef, FuzzVerifyAudit, TestSignedAuditFile, TestSignedAuditRotation, TestSignedAuditRestart, TestSignedAuditReopenTorn, TestSignedAuditUnreadableTail, TestSignedAuditOtherSinkTorn, TestSignedAuditSharedFile, TestSignedAuditWriteFailure, TestSignedAuditLongFields, TestSignedAuditClose, TestSignedAuditKey, TestSignedAuditViaRoot, TestSandboxToolCannotChmod, TestFilterAuditArgs, TestAgent, TestAgentRegistrationChecks, TestAgentToolDefCopied, TestToolExecAbortBeforeExecute, TestToolExecAuditHaltEvent, TestFSReaderBlocksEscape, TestFSReadAuditDefaultHalt, TestFSReadViaRoot, TestBlockAuditPanicSink, TestPrivacyOverrideAuditPanicSink, TestFSWriterBlocksEscape, TestFSWriterValidity, TestFSWriterAuditsSuccess, TestConsentGrantedRuns, TestConsentDeniedReasons, TestConsentGrantedAuditFailHalts, TestFSWriteAuditHaltsByDefault]
behaviors: [audit-events, audit-correlation, audit-declared-args-only, audit-file-safe, audit-tamper-evident]
---
# 稽核記錄關鍵事件，只記工具宣告的參數，檔案稽核安全落地

## 義務

事件（`AgentOptions.Audit` 的 `AuditSink.Write`）

- 下列情況各寫一筆事件，`Kind` 如下：
  - 工具通過檢查、即將執行：`tool`（含 `Tool`、`Args`、`Agent`）。
  - 工具呼叫被規則、白名單或次數上限擋下：`block`；因次數上限擋下時另寫一筆 `cap`。
  - `ToolCtx.HTTP` 擋下連線：`egress_block`（`Host`、`Tool`、`Agent`）。
  - `ToolCtx.FS` 擋下讀檔：`fs_block`（`Tool`、`Agent`，不記路徑）。
  - `ToolCtx.Write` 擋下寫檔：`fs_block`（`Tool`、`Agent`、`Reason:"write"`，不記路徑）；撤銷後才呼叫：`fs_block`（`Reason:"revoked"`）。
  - `ToolCtx.Write` 每次成功寫入：`fs_write`（`Tool`、`Agent`，不記路徑）。
  - 使用者同意：`consent_granted`（`Tool`、`Args`、`Agent`、`By` 是誰同意）；拒絕：`consent_denied`（加 `Reason`；`By` 知道是誰才有）。見 `tool-consent`。
  - `egress_block`、`fs_block`、`fs_write` 的 `Tool` 是發出請求的工具名稱，`Agent` 是執行這個工具的 agent，都由框架在發 `ToolCtx` 時填入，工具改不掉。
  - 一輪逾時：`timeout`（`Reason` 是毫秒數，如 `20ms`），寫在 `turn_end` 之前。
  - 單次工具呼叫超過 `Limits.ToolTimeoutMs`：`tool_timeout`（`Tool`、`Agent`）。與 `timeout`、中止分開，見 `tool-sandbox`。
  - 單次工具呼叫超過 `Limits.ToolMemoryMB` 或 `Limits.ToolProcesses`：`tool_limit`（`Tool`、`Agent`、`Reason` 是 `memory`、`processes`，或量不到時的 `unmeasurable`；上限是 `0` 而沒執行時也寫），見 `tool-sandbox`。
  - 每次主機呼叫：`host_call`（`Tool`、`Agent`、`Name` 是主機呼叫名稱、`Args` 依工具的 `AuditArgs` 過濾、`Reason` 是 `""`/`error`/`aborted`），見 `host-call`。
  - 沙箱的子 process 起不來：`sandbox_spawn_failed`（`Tool`、`Agent`）。
  - 沙箱呼叫結束後暫存目錄刪不掉（把裡面的目錄改回 0700 再刪仍失敗），或 macOS 上 2 秒內不能確認 process 群組已清空（不代表一定還有活的）：`sandbox_cleanup_failed`（`Tool`、`Agent`），工具結果不變。
  - 沙箱的子 process 沒送結果就異常結束（含被沙箱擋下後死掉、通訊中斷、訊息壞掉或超過上限）：`sandbox_crash`（`Tool`、`Agent`）。
  - 沒有沙箱的平台在 `New` 時（有工具才寫）：`sandbox_unavailable`，表示工具不在沙箱裡跑。有 `fs`、`exec` 工具時，這筆在建 runner 時就寫，先於 `這個平台沒有沙箱，不支援 fs/exec 工具` 的拒絕，所以建不起來的 agent 也會留下這一筆（記下為何拒）。
  - 最終輸出被攔下：`output_block`。
  - 工具結果裡的機密被遮蔽：`redacted`（`Count` 是遮蔽個數，不記內容）。
  - `halt` 模式下稽核寫不進去、工具被擋：`audit_halt`。
- 每筆事件由框架填 `Run`、`Seq`、`Turn`、`Agent`，工具改不掉，自己塞進 ctx 的也會被蓋掉：
  - `Run`：執行編號，每次 `New` 隨機產生，16 個小寫十六進位字元，`Agent.RunID()` 取得。還原 session 後是新編號；要跟之前的接起來，由呼叫端把 `RunID` 跟存檔一起記。
  - `Seq`：同一個 `Run` 裡從 1 開始遞增、不重複。寫入失敗（回 `false` 或 panic）也用掉一個號碼，所以跳號代表那一筆沒寫進去、還沒寫完，或在輪替前的檔案裡。寫入時不上鎖，併發時到達 sink 的順序可能不照 `Seq`，要看順序就依 `Seq` 排序。尾端少掉的紀錄、整個 `Run` 被刪掉、被人改過的稽核檔，從 `Seq` 看不出來；要看得出來用簽章的檔案稽核。
  - `Turn`：同一個 `Run` 裡從 1 開始，只算真的開始跑的輪；排隊中被取消或 `Dispose` 擋下的 `Prompt` 不算；輪到之後 `TurnTimeout` hook panic 的那次用掉一個號碼。記的是發出這次呼叫的那一輪，逾時或中止後才寫的紀錄也一樣。
  - `Agent`：`AgentOptions.Name`，空白時是 `main`。名稱要符合 `^[a-zA-Z0-9_-]{1,64}$`，不符時 `New` 回錯。`ConsentRequest`、`HostCallInfo`、事件收到的 agent 也是這個名稱，`BudgetState.Turn` 也以它為鍵：改名後還原，舊名稱的每輪計數會留在 `Budget()` 裡，不影響額度。
  - 例外：`sandbox_unavailable`、`session_restore_failed` 在 `New` 時寫，沒有 `Turn`（0）。`New` 失敗時也可能留下一筆 `sandbox_unavailable`，那個 `Run` 沒有對應的 agent。`privacy_override` 在建立 provider 時寫，還沒有 agent，四個欄位都是空的。
- 找不到工具或參數不符 schema 的呼叫不寫稽核，也不計次數。
- `Audit` 為 nil 時用什麼都不記的 sink，永遠成功。
- sink 的 `Write` 回 `false` 或 panic 都算寫入失敗，不會讓呼叫端 panic。`egress_block`、`fs_block` 寫入失敗時照樣回 `blocked host`、`blocked path`；`fs_write` 寫入失敗不影響已完成的寫入。
- `Policy.AuditFailure` 只收 `""`、`"halt"`、`"warn"`，其他值讓 `New` 回錯（`policy.auditFailure 只能是 "halt" 或 "warn"(或不填)`）。
- `AuditEvent.Name` 目前只有 `host_call` 用；`AuditEvent.By` 只有 `consent_granted`、`consent_denied` 用。
- 工具呼叫寫 `tool` 稽核失敗時：`halt` 不執行工具，回給模型 `稽核寫入失敗`（工具不執行）；`warn` 照樣執行。`""` 時依工具的 `Effects`：`fs-read`、`fs-write`、`fs`、`exec` 當 `halt`，`none`、`network` 當 `warn`。
- `consent_granted` 寫入失敗時，不管 `AuditFailure` 是什麼都不執行工具，寫 `audit_halt`。
- 稽核寫入期間 context 被中止時，工具的 `Execute` 不會開始。

參數

- 事件的 `Args` 只含工具在 `ToolDef.AuditArgs` 列出的鍵。沒列的參數（例如 `secret`）不進稽核。`AuditArgs` 沒填就是空 map。
- 只收原始型別的值：字串、布林、數字。物件與陣列丟棄。
- 字串先機密遮蔽，再壓成單行（去控制字元），再截到 200 個 UTF-16 code unit。先遮蔽再截斷，所以跨在第 200 字上的 key 也不留片段。
- `FilterAuditArgs` 是公開函式，規則相同。
- 註冊工具時 `AuditArgs` 會被複製，之後改呼叫端的切片不影響稽核。

檔案稽核（`NewFileAudit(dir, warn)`）

- 建立時不碰檔案系統。每次 `Write` 在 `dir/audit.log` 尾端附加一行 JSON（JSON Lines），含 UTC 毫秒時間 `ts`（`2006-01-02T15:04:05.000Z`）與事件欄位，空值欄位不寫。
- 寫入端再做一次清理：所有字串欄位（`kind`、`run`、`tool`、`host`、`reason`、`from`、`to`、`agent`、`name`、`by`）先機密遮蔽再壓單行；`kind`、`run`、`tool`、`agent`、`name` 是識別名稱，值符合 `^[a-zA-Z0-9_-]{1,64}$` 時只跑機密遮蔽的一般規則，不套用 `authorization` 整行遮（否則名稱含這個字的工具查不到是哪一個），其他值照樣整行遮；`args` 再套一次上述的過濾規則。JSON 寫不出來的數字（NaN、±Inf）寫成 `null`，事件不丟。不轉義 `<`、`>`、`&`。
- 目錄權限 `0700`、檔案 `0600`。目錄或檔案已存在而權限太寬時，每次寫入都收回。
- 第一次寫入時開檔，之後重用同一個 `O_APPEND` 的 handle。每次寫入先建好目錄並收回 `0700`，再 `Lstat` 路徑（不跟 symlink）：
  - 路徑仍是 handle 開著的那個一般檔案 → 經 handle 收回 `0600` 再寫。所以檔案或目錄被改成不可寫、不可進入（例如 `exec` 工具 `chmod 0`），稽核照樣寫得進去。
  - 路徑不存在（含路徑中段不是資料夾）、換成別的檔、symlink 或非一般檔案 → 關掉舊 handle，照下面的規則重新開檔（外部輪替日誌後寫進新檔）。
  - 建目錄、改目錄權限或 `Lstat` 因其他原因失敗（例如上層目錄暫時不可進入）→ 不丟 handle，照樣經它寫。寫入或收回權限失敗也不丟 handle。
  - 沒有 handle 時開檔被拒（權限不足，例如 `audit.log` 被改成 `0`）：`audit.log` 是一般檔案就經 `os.Root` 改回 `0600`（不跟 symlink 走出稽核目錄；不是自己的檔改不了），再開一次。
  - 已知限制：沒有 handle 時（新的 sink、重啟後第一次寫入、輪替之後）稽核目錄的上層不可進入，寫入會失敗、照下面的規則 `warn`，`AuditFailure` 是 `halt` 的工具就不執行；上層恢復後的下一次寫入就恢復。沒有 handle 時稽核目錄本身被並行改成不可進入（改回權限與開檔之間），那一筆也會失敗、照規則 `warn`；拿到 handle 之後就不受影響。`Lstat` 失敗的期間確認不了路徑上還是同一個檔，資料寫進 handle 開著的那個檔（這段期間它被搬走的話，就寫進搬走的檔）。開檔時 `audit.log` 的 hardlink 數不是 1（可能是稽核目錄外某個檔的 hardlink）時，不改權限也不寫入，照下面的規則 `warn`。這是開檔當下的檢查：沒有 handle 時，`audit.log` 若是目錄外某個檔的 hardlink、在開檔之後與檢查之前被移除，hardlink 數變成 1，那一行會附加進那個檔。前提是有稽核目錄的寫入權（本來就能換掉 `audit.log`）；檢查之後再用 `Lstat` 確認也擋不住連結在確認之後才被移除，所以不加。修權限前先用 `O_DIRECTORY|O_NONBLOCK` 開稽核目錄，再從 fd 路徑（Linux 的 `/proc/self/fd`、macOS 的 `/dev/fd`）開，目錄被換成 FIFO 也不會卡住；沒有 fd 路徑時（FreeBSD 等其他 Unix、沒有 `/proc` 的 Linux）退回照名稱再開一次，兩次開啟之間目錄被換成沒有寫端的 FIFO（要有上層目錄的寫入權）仍會卡住，這時拿著稽核鎖，之後的寫入也會卡住。Linux 上改回權限是對同一個 `O_PATH` handle 檢查與 chmod，中間被換掉也改不到別的檔；沒有 `/proc` 時不修。其他 Unix 沒有 `O_PATH`，檢查與 chmod 之間 `audit.log` 被換成目錄外某個檔的 hardlink（要有稽核目錄的寫入權）時，那個檔的權限可能被改成 0600，但開檔時再檢查一次，不會寫進去。
- 以 `O_NOFOLLOW` 開檔：`audit.log` 是 symlink 時拒寫，`Write` 回 `false`，不寫到連結目標，也不改動目標權限。`audit.log` 不是一般檔案（如 FIFO）時立刻拒寫，不阻塞。
- 沒有 `O_NOFOLLOW` 的平台（非 unix，如 Windows）一律拒寫，`Write` 回 `false`。
- 寫入失敗時回 `false`，並呼叫 `warn`，訊息以 `audit 寫入失敗:` 開頭。連續的失敗只 `warn` 一次；成功寫入過一次之後再失敗，會再 `warn` 一次。`warn` 傳 `nil` 時寫到標準 log，前綴 `cuirass audit:`，不會沒聲音。`warn` panic 不外洩。`warn` 在鎖外呼叫，回頭寫同一個 sink 不會死鎖。
- 多個 goroutine 同時寫，每行完整不交錯。
- 回傳的 sink 實作 `io.Closer`：呼叫端以型別斷言 `sink.(io.Closer)` 取得 `Close()`，關掉重用的 handle。`Close` 之後的 `Write` 一律回 `false`，照上面的規則 `warn`（訊息含 `已關閉`），不會重新開檔；重複 `Close` 回 `nil`。`Close` 與 `Write` 用同一把鎖。`Agent.Dispose` 不關 sink：sink 可能被多個 agent 共用，由建立它的呼叫端負責關閉。沒呼叫 `Close` 時，handle 在 sink 被回收時由 runtime 關閉。
- 稽核目錄本身是不是 symlink、上層目錄有沒有被換掉，不檢查。

簽章的檔案稽核（`NewSignedFileAudit(dir, key, warn)`）

- 寫檔規則與 `NewFileAudit` 相同，另外每行簽章，之後用 `VerifyAudit` 看得出被改、被刪、被插入。只做到看得出來，擋不住刪改。拿得到金鑰、或控制得了 agent process 的人不在防護範圍。`NewFileAudit` 的輸出不變、不簽章。
- `key` 至少 32 bytes，太短回錯；會被複製。
- 每行最後多這些欄位，由 sink 填：
  - `chain`：每個 sink 隨機產生一個，16 個小寫十六進位字元。輪替後重新開檔不換。
  - `n`：同一個 `chain` 裡從 1 遞增，整行（不含換行）寫進檔案才用掉。寫入失敗不留空號，所以 `n` 跳號代表檔案少了東西；`seq` 跳號而 `n` 連續，代表當時沒寫成功。
  - `after`：只在 `n` 是 1 時有。開檔時檔尾最後一筆簽章正確的紀錄，寫成 `chain:n`；空檔寫 `new`；檔尾 64 KiB 內沒有這樣的紀錄或讀不到，寫 `unknown`，照樣寫稽核。
  - `end`：`true` 代表這是 `Close` 寫的最後一筆（`kind` 是 `audit_close`）。`kind` 是呼叫端給的，所以不拿它判斷。
  - `mac`：固定是最後一個欄位，128 個小寫十六進位字元。HMAC-SHA512，輸入是 `cuirass-audit\x00` 加上這一行在 `,"mac":"` 之前的原始位元組。
- 每次寫入前看檔尾：最後一個字元不是換行（自己或另一個 sink 寫到一半、上次斷電）或讀不到時，先補換行，這一筆才不會黏在已經有的半行上。看完檔尾到寫入之間，另一個 sink 剛好留下半行，還是會黏上去：這一筆變成 `bad-line`，黏到的是 `Close` 那一筆時還有 `open-end`。多個 agent 共用同一個 sink 就沒有這個問題。可能多補出空行。
- 字串欄位截到 1024 個 UTF-16 code unit（先遮蔽再截）；`args` 裡超過 200 字元的 `json.Number` 換成截短的字串。整行仍超過 1 MiB 算寫入失敗。
- `Close` 在寫過至少一筆時先寫 `end` 那一筆；寫不進去照樣關檔並回錯。
- 檔案內容有沒有被動過，寫入端不檢查，照樣寫。

驗證（`VerifyAudit(keys, files...)`）

- 依序讀 `files`（舊的在前），回 `AuditReport`：`Records` 是簽章正確的行數，`Chains` 是看到的 `chain`（用第幾把金鑰、最大的 `n`、有沒有正常關閉），`Problems` 是問題。沒給金鑰、任一金鑰短於 32 bytes、沒給檔案、檔案是 nil、讀檔失敗都回錯。
- 先驗簽章再解析。驗不過的行不看內容。
- `Problems` 的 `Kind`：
  - `bad-line`：簽章不符、格式不對、沒有簽章、單行超過 1 MiB。連續的併成一筆（`Line` 到 `LastLine`）。空行略過，不算問題。無辜原因：寫到一半斷電、啟用簽章前的舊紀錄、少給了金鑰。
  - `missing`：編號 `From` 到 `To` 不見了，含 `chain` 第一次出現就大於 1，以及 `after` 指到的編號比那個 `chain` 看到的最大值還大。無辜原因：沒把輪替出去的檔一起給、檔案順序給反、`copytruncate` 在複製與截斷之間寫的、兩個 sink 剛好同時寫、其中一筆黏在另一個的半行上變成 `bad-line`。
  - `out-of-order`：編號重複或倒退。無辜原因：同一個檔給了兩次、檔案順序給反。
  - `no-predecessor`：`after` 指的 `chain` 不在前面的內容裡。無辜原因：更舊的檔已經刪掉、檔案順序給反。
  - `unknown-predecessor`：`after` 是 `unknown`。無辜原因：從沒有簽章的檔接著寫、換了金鑰、上一筆本身超過 64 KiB、檔案裡只有寫到一半的半行。
  - `open-end`：`chain` 的最後一筆不是 `Close` 寫的，每個 `chain` 報一次。無辜原因：還在寫、process 被強制結束、沒呼叫 `Close`。
- 一個 `chain` 只認第一行驗過的那把金鑰，其他金鑰簽的同名行是 `bad-line`。
- 逐行讀，不把整個檔讀進記憶體。`Problems` 最多 1000 筆，超過時 `Truncated` 是 `true`。
- `Problems` 是空的而且 `Records` 大於 0，才算沒看到刪改。
- 看不出來的：
  - 整個 `chain` 被刪，而且後面沒有紀錄的 `after` 指到它：刪掉最後一次執行、多個 sink 共用一個檔時刪掉其中一個的整段、刪掉整個檔。
  - 尾端被截掉：只有 `open-end`，跟還在寫、被強制結束分不出來。重啟之後才去截上一次執行的尾端，會報 `missing`。
  - 執行中換掉檔案、刪掉檔案開頭：報得出 `missing` 或 `no-predecessor`，但跟舊檔依保存期限刪掉一樣。
  - 對調不同 `chain` 的行、每個 `chain` 內的順序沒變（例外：`n` 是 1 的那一筆移到它的 `after` 所指 `chain` 的第一筆之前，會報 `no-predecessor`）；同一把金鑰簽的另一個稽核目錄整段搬過來；增減空行、拿掉檔案最後的換行。
  - 要看得出來，就把 `Chains` 定期存到別台機器比對：最大的 `n` 變小、`chain` 不見，就是被刪。
- 金鑰跟 `SessionKey` 分開，每個稽核目錄一把，放在工具讀不到的地方；macOS 不要放啟動的環境變數（見 `tool-sandbox`）。

## 原因

稽核是事後追責的唯一憑據，所以要記到足以回答「誰在哪一輪呼叫了什麼、什麼被擋了」，又不能自己變成洩漏管道。工具參數常帶使用者資料與機密，預設全不記，只記工具作者明確宣告安全的欄位，且只收簡單型別，避免整個物件被倒進檔案。字串再遮蔽、壓單行、截斷：遮蔽防 key 外流，壓單行防有人塞換行偽造一整條稽核記錄（log injection），截斷防單筆事件過大。寫入端重做一次，是因為 `AuditSink` 的呼叫端不一定先過濾。

稽核寫不進去時要有人知道。具副作用的工具（`fs`、`exec`、寫檔的 `fs-write`）與讀檔工具（`fs-read`，讀檔正是資料外流的管道）預設 `halt`：寧可不執行，也不要做了無法追責的事；唯讀的工具預設 `warn`，不因為磁碟問題讓整個 agent 停擺。`AuditFailure` 打錯字會在建立時回錯，不會悄悄降成 `warn`。

檔案層面，稽核檔是攻擊者想竄改或轉向的目標。`0600` 避免其他使用者讀到，`O_NOFOLLOW` 避免有人把 `audit.log` 換成指向別處的 symlink 而讓我們覆寫或附加到不該碰的檔案。不支援 `O_NOFOLLOW` 的平台寧可拒寫。稽核目錄與上層路徑不檢查，所以目錄要放在只有執行者可寫的位置，不要放 `/tmp` 這類共用可寫處。

簽章用每行各自的 HMAC 加簽進去的編號，不用雜湊鏈：沒有金鑰的人兩種擋得一樣多，但各自簽章時，壞一行不影響下一行的判斷，多個 process 也能寫同一個檔。雜湊鏈多出的好處是另存最後的簽章後，金鑰外洩也改不了舊紀錄；會另存的人，直接把整筆紀錄送到別台機器更有用。每個問題都附無辜原因，因為斷電、刪舊檔與竄改留下的樣子常常一樣，由人判斷。
