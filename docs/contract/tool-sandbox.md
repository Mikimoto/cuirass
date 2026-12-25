---
id: tool-sandbox
<<<<<<< HEAD
tests: [TestToolLimits, TestToolLimitsZero, TestDefaultLimitsSandbox, TestSandboxLimits, TestSandboxLimitsLeaderLeftGroup, TestSandboxLimitResultFirst, TestSandboxLimitsUnmeasurable, TestWatch, TestRest, TestMeter, TestSandboxLinuxOOMScore, TestSandboxLinuxForkedWorkers, TestMergeShared, TestSandboxLinuxForkChainMemory, TestMeterLinuxMainThreadExited, TestSandboxDarwinKillsForkChain, TestGroupPids, TestGroupEmpty, TestLandlockExecRuleNeedsRegularFile, TestSandboxCleanupLockedDir, TestSandboxCleanupTmpSwapped, TestSandboxOpenTempRejectsSwap, TestSandboxOpenTempRejectsFIFO, TestSandboxLinuxPrlimitParentBlocked, TestSandboxLinuxSchedParentBlocked, TestSandboxLinuxIPCBlocked, TestSandboxLinuxMetadataBlocked, TestSandboxLinuxObserveBlocked, TestSandboxLinuxExecCommonTools, TestSandboxToolCannotChmod, TestSandboxDirIdentityPinned, TestSandboxLinuxSelfReplaced, TestToolTimeout, TestToolTimeoutZero, TestWriteRevokedAfterTimeout, TestNoSandboxRunnerFactoryAudits, TestRunToolUsesRunner, TestAgentUsesRunnerFactory, TestTurnContinuesAfterToolTimeout, TestRunToolAbortBeforeTimeoutCtx, TestToolCtxDirs, TestIPCRoundTrip, TestIPCRejectsOversize, TestIPCRejectsGarbage, TestRegistry, TestSandboxResultKinds, TestSandboxChildMisbehaves, TestSandboxStdoutDiscarded, TestSandboxKillsLeftovers, TestSandboxAbortKillsChild, TestSandboxProxiesCaps, TestSandboxOversizeCapCalls, TestSandboxEnvMinimal, TestSandboxDoneCalledOnce, TestLockPreambleNotSwallowed, TestSandboxChildUnknownTool, TestSandboxSpawnFailed, TestSandboxGraceHonorsAbort, TestSandboxEscapedGroupStillKilled, TestSandboxBackgroundCannotWriteAfterCall, TestSandboxAbortDuringHostCall, TestSandboxRunTooLarge, TestSandboxNilDone, TestSandboxDarwinNewLocker, TestSandboxDarwinSelfReplaced, TestSandboxDarwinProfile, TestSandboxDarwinBlocksNetwork, TestSandboxDarwinBlocksUnixSocket, TestSandboxDarwinBlocksFS, TestSandboxDarwinExec, TestSandboxDarwinSymlinkDirs, TestSandboxDarwinKillsLeftovers, TestSandboxDarwinIPCCloexec, TestSandboxDarwinExecSystemReads, TestSandboxDarwinSelfCheck, TestSandboxDarwinTempReadable, TestSandboxLinuxNewLocker, TestSandboxLinuxRules, TestSandboxLinuxBlocksNetwork, TestSandboxLinuxBlocksFS, TestSandboxLinuxTempReadable, TestSandboxLinuxExec, TestSandboxLinuxMemfdBlocked, TestSandboxLinuxSetsidBlocked, TestSandboxLinuxInitLocked, TestSandboxLinuxSignalScoped, TestSandboxLinuxIPCCloexec, TestSandboxLinuxSelfCheck, TestLandlockRuleset, TestSeccompSyscallTable, TestSandboxLinuxLdsoRunsReadableELF, TestSandboxLinuxDropsCaps, TestSandboxLinuxNamespacesBlocked, TestCapDropAll, TestSandboxMainChildDispatch, TestSandboxMainRunsChild, TestPolicyExecValidation, TestNoToolsSkipsRunner, TestFSToolGetsReadAndWrite, TestSandboxMainRequired, TestSandboxMainUnregistered, TestSandboxMainMismatch, TestSandboxMainDuplicate, TestSandboxUsesRegisteredTool, TestSandboxNoToolsSkipsChecks, TestSandboxEndToEnd, TestCodingAgentRealFiles, TestCodingAgentSymlinkEscape, TestSandboxDarwinParentProcargsReadable, TestTestTagSandboxKeepsLock]
behaviors: [sandbox-all-tools, sandbox-machine-required, sandbox-fs-exec, sandbox-lifetime, sandbox-ipc-untrusted, tool-timeout, tool-resource-limits]
||||||| f619618
tests: [TestSandboxDarwinKillsForkChain, TestGroupPids, TestGroupEmpty, TestLandlockExecRuleNeedsRegularFile, TestSandboxCleanupLockedDir, TestSandboxCleanupTmpSwapped, TestSandboxOpenTempRejectsSwap, TestSandboxOpenTempRejectsFIFO, TestSandboxLinuxPrlimitParentBlocked, TestSandboxLinuxSchedParentBlocked, TestSandboxLinuxIPCBlocked, TestSandboxLinuxMetadataBlocked, TestSandboxLinuxObserveBlocked, TestSandboxLinuxExecCommonTools, TestSandboxToolCannotChmod, TestSandboxDirIdentityPinned, TestSandboxLinuxSelfReplaced, TestToolTimeout, TestToolTimeoutZero, TestWriteRevokedAfterTimeout, TestNoSandboxRunnerFactoryAudits, TestRunToolUsesRunner, TestAgentUsesRunnerFactory, TestTurnContinuesAfterToolTimeout, TestRunToolAbortBeforeTimeoutCtx, TestToolCtxDirs, TestIPCRoundTrip, TestIPCRejectsOversize, TestIPCRejectsGarbage, TestRegistry, TestSandboxResultKinds, TestSandboxChildMisbehaves, TestSandboxStdoutDiscarded, TestSandboxKillsLeftovers, TestSandboxAbortKillsChild, TestSandboxProxiesCaps, TestSandboxOversizeCapCalls, TestSandboxEnvMinimal, TestSandboxDoneCalledOnce, TestLockPreambleNotSwallowed, TestSandboxChildUnknownTool, TestSandboxSpawnFailed, TestSandboxGraceHonorsAbort, TestSandboxEscapedGroupStillKilled, TestSandboxBackgroundCannotWriteAfterCall, TestSandboxAbortDuringHostCall, TestSandboxRunTooLarge, TestSandboxNilDone, TestSandboxDarwinNewLocker, TestSandboxDarwinSelfReplaced, TestSandboxDarwinProfile, TestSandboxDarwinBlocksNetwork, TestSandboxDarwinBlocksUnixSocket, TestSandboxDarwinBlocksFS, TestSandboxDarwinExec, TestSandboxDarwinSymlinkDirs, TestSandboxDarwinKillsLeftovers, TestSandboxDarwinIPCCloexec, TestSandboxDarwinExecSystemReads, TestSandboxDarwinSelfCheck, TestSandboxDarwinTempReadable, TestSandboxLinuxNewLocker, TestSandboxLinuxRules, TestSandboxLinuxBlocksNetwork, TestSandboxLinuxBlocksFS, TestSandboxLinuxTempReadable, TestSandboxLinuxExec, TestSandboxLinuxMemfdBlocked, TestSandboxLinuxSetsidBlocked, TestSandboxLinuxInitLocked, TestSandboxLinuxSignalScoped, TestSandboxLinuxIPCCloexec, TestSandboxLinuxSelfCheck, TestLandlockRuleset, TestSeccompSyscallTable, TestSandboxLinuxLdsoRunsReadableELF, TestSandboxLinuxDropsCaps, TestSandboxLinuxNamespacesBlocked, TestCapDropAll, TestSandboxMainChildDispatch, TestSandboxMainRunsChild, TestPolicyExecValidation, TestNoToolsSkipsRunner, TestFSToolGetsReadAndWrite, TestSandboxMainRequired, TestSandboxMainUnregistered, TestSandboxMainMismatch, TestSandboxMainDuplicate, TestSandboxUsesRegisteredTool, TestSandboxNoToolsSkipsChecks, TestSandboxEndToEnd, TestCodingAgentRealFiles, TestCodingAgentSymlinkEscape, TestSandboxDarwinParentProcargsReadable, TestTestTagSandboxKeepsLock]
behaviors: [sandbox-all-tools, sandbox-machine-required, sandbox-fs-exec, sandbox-lifetime, sandbox-ipc-untrusted, tool-timeout]
=======
tests: [TestSandboxCleanupAuditLast, TestSandboxDarwinKillsForkChain, TestGroupPids, TestGroupEmpty, TestLandlockExecRuleNeedsRegularFile, TestSandboxCleanupLockedDir, TestSandboxCleanupTmpSwapped, TestSandboxOpenTempRejectsSwap, TestSandboxOpenTempRejectsFIFO, TestSandboxLinuxPrlimitParentBlocked, TestSandboxLinuxSchedParentBlocked, TestSandboxLinuxIPCBlocked, TestSandboxLinuxMetadataBlocked, TestSandboxLinuxObserveBlocked, TestSandboxLinuxExecCommonTools, TestSandboxToolCannotChmod, TestSandboxDirIdentityPinned, TestSandboxLinuxSelfReplaced, TestToolTimeout, TestToolTimeoutZero, TestWriteRevokedAfterTimeout, TestNoSandboxRunnerFactoryAudits, TestRunToolUsesRunner, TestAgentUsesRunnerFactory, TestTurnContinuesAfterToolTimeout, TestRunToolAbortBeforeTimeoutCtx, TestToolCtxDirs, TestIPCRoundTrip, TestIPCRejectsOversize, TestIPCRejectsGarbage, TestRegistry, TestSandboxResultKinds, TestSandboxChildMisbehaves, TestSandboxStdoutDiscarded, TestSandboxKillsLeftovers, TestSandboxAbortKillsChild, TestSandboxProxiesCaps, TestSandboxOversizeCapCalls, TestSandboxEnvMinimal, TestSandboxDoneCalledOnce, TestLockPreambleNotSwallowed, TestSandboxChildUnknownTool, TestSandboxSpawnFailed, TestSandboxGraceHonorsAbort, TestSandboxEscapedGroupStillKilled, TestSandboxBackgroundCannotWriteAfterCall, TestSandboxAbortDuringHostCall, TestSandboxRunTooLarge, TestSandboxNilDone, TestSandboxDarwinNewLocker, TestSandboxDarwinSelfReplaced, TestSandboxDarwinProfile, TestSandboxDarwinBlocksNetwork, TestSandboxDarwinBlocksUnixSocket, TestSandboxDarwinBlocksFS, TestSandboxDarwinExec, TestSandboxDarwinSymlinkDirs, TestSandboxDarwinKillsLeftovers, TestSandboxDarwinIPCCloexec, TestSandboxDarwinExecSystemReads, TestSandboxDarwinSelfCheck, TestSandboxDarwinTempReadable, TestSandboxLinuxNewLocker, TestSandboxLinuxRules, TestSandboxLinuxBlocksNetwork, TestSandboxLinuxBlocksFS, TestSandboxLinuxTempReadable, TestSandboxLinuxExec, TestSandboxLinuxMemfdBlocked, TestSandboxLinuxSetsidBlocked, TestSandboxLinuxInitLocked, TestSandboxLinuxSignalScoped, TestSandboxLinuxIPCCloexec, TestSandboxLinuxSelfCheck, TestLandlockRuleset, TestSeccompSyscallTable, TestSandboxLinuxLdsoRunsReadableELF, TestSandboxLinuxDropsCaps, TestSandboxLinuxNamespacesBlocked, TestCapDropAll, TestSandboxMainChildDispatch, TestSandboxMainRunsChild, TestPolicyExecValidation, TestNoToolsSkipsRunner, TestFSToolGetsReadAndWrite, TestSandboxMainRequired, TestSandboxMainUnregistered, TestSandboxMainMismatch, TestSandboxMainDuplicate, TestSandboxUsesRegisteredTool, TestSandboxNoToolsSkipsChecks, TestSandboxEndToEnd, TestCodingAgentRealFiles, TestCodingAgentSymlinkEscape, TestSandboxDarwinParentProcargsReadable, TestTestTagSandboxKeepsLock]
behaviors: [sandbox-all-tools, sandbox-machine-required, sandbox-fs-exec, sandbox-lifetime, sandbox-ipc-untrusted, tool-timeout]
>>>>>>> feature/darwin-kill-forks
---
# Linux、macOS 上每一個工具呼叫都在被作業系統鎖住的子 process 裡執行

## 義務

哪些工具進沙箱（`sandbox-all-tools`）

- Linux、macOS 上，**每一個**工具呼叫（不分 `Effects`）都在自己的子 process 裡執行。子 process 先被作業系統鎖住，才執行工具的程式碼。子 process 不重用，每次呼叫開新的。
- 子 process 是同一個執行檔：Linux 用 `/proc/self/exe`，macOS 用 `/usr/bin/sandbox-exec` 包住 `os.Executable()` 的真實路徑。子 process 拿不到父 process 執行時的狀態（macOS 例外：父 process 啟動時的環境變數與 argv 讀得到，見下面的已知限制）；工具要用的東西從參數、`tc` 或主機呼叫（見 `host-call`）取得。
- 子 process 真正執行的是 `cuirass.SandboxMain(tools)` 傳入的那份 `ToolDef`。`AgentOptions.Tools` 只用來比對名稱、取 schema 與宣告。工具不能靠 closure 帶執行時設定。
- 執行請求帶上 `Policy.ReadDirs`、`Policy.WriteDirs`，工具從 `tc.ReadDirs`、`tc.WriteDirs` 拿到（深複本）。其他執行時設定走主機呼叫。
- `SandboxMain(tools)`：
  - 父 process（環境沒有子 process 標記）：記下工具集合後返回。第二次呼叫、或集合內名稱重複，錯誤先記下，`New` 時回：`SandboxMain 只能呼叫一次`、`SandboxMain 的工具名重複:<name>`。同一個程式的多個 agent 共用這份集合。
  - 子 process：標記是環境變數 `CUIRASS_SANDBOX`（Linux 第一段是 `1`、第二段是 `2`；macOS 只有 `2`），只由父 process 設定。工具名與參數走 pipe，不進 argv 與環境變數，模型的輸入影響不到標記。子 process 照標記找到工具、鎖住自己、做自我檢查、執行工具、送回結果，然後 `os.Exit`。找不到工具、上鎖失敗、自我檢查沒過 → 以非 0 結束，絕不執行未上鎖的工具；工具 panic → 以錯誤結果回報。
  - 沒有沙箱的平台看到標記 → stderr 印 `這個平台沒有沙箱` 後 `os.Exit(2)`，不執行工具。
  - 讓子 process 不上鎖的測試掛鉤（`CUIRASS_SANDBOX_TEST=nolock`）只在專案專用的 `cuirass_internal_test` build tag 下存在。只帶通用的 `test` tag 建置（下游專案常這樣跑自己的測試）時沒有這個分支，環境變數關不掉上鎖。
  - 子 process 會重跑套件的 `init` 與 `main` 開頭到 `SandboxMain` 為止（Linux 兩段各跑一次）。
- 執行工具的內部 runner 有兩個實作：同一個 process 跑、沙箱跑。根套件只依編譯目標（Linux、macOS 用沙箱；其他用同一個 process）選，不是執行時的選項，不對外公開，所以不算旁路。只有 `internal/` 的測試能直接注入同一個 process 的實作；公開 API 沒有這個入口。
- 其他平台（Windows、js、plan9 等）：編譯目標沒有沙箱，工具照舊在同一個 process 跑，`fs`、`exec` 照樣拒絕註冊（見 `agent-new-fails-closed`）。有工具時 `New` 寫一筆 `{Kind:"sandbox_unavailable"}`；`Tools` 為空時不寫。

機器不能用沙箱時回錯（`sandbox-machine-required`）

- Linux、macOS 上 `AgentOptions.Tools` 非空時，下列情況 `New` 回 error，**不會**退回同一個 process 跑：
  - 沒呼叫過 `SandboxMain` → `有工具時要先在 main 開頭呼叫 cuirass.SandboxMain`。
  - `SandboxMain` 記下的錯誤原樣回。
  - 工具名不在 `SandboxMain` 的集合 → `工具 <name> 沒有用 SandboxMain 登記`。
  - 同名工具的 `Effects`、`HostCalls`、`HTTPAuth` 與 `SandboxMain` 那份不一致 → `工具 <name> 與 SandboxMain 登記的宣告不一致`。
  - Linux：landlock ABI 低於 3（核心低於 6.2），或 `landlock_create_ruleset` 不存在 → `這台機器不能用沙箱:landlock ABI 低於 3`。只有 `none` 工具的 agent 也一樣回錯。
  - Linux：架構不是 amd64、arm64（seccomp 只有這兩個的系統呼叫號碼表）→ `這台機器不能用沙箱:seccomp 不支援 <GOARCH>`。
  - macOS：`/usr/bin/sandbox-exec` 不存在、試跑失敗（含已在 App Sandbox 裡）→ `這台機器不能用沙箱:sandbox-exec 無法執行`。
- `Tools` 為空時不檢查 `SandboxMain`、landlock、`sandbox-exec`，也不建 runner，所以這時不合法的 `Policy.Exec` 不會讓 `New` 回錯。
- `Policy.Exec`（允許執行的程式）每一項必須是絕對路徑、`filepath.Clean(p) == p`、`filepath.EvalSymlinks` 後 `Lstat` 是存在的一般檔案；不合法 → `New` 回 error，訊息以 `policy.exec:` 開頭。只收檔案，不收資料夾。沒有沙箱的平台上 `Policy.Exec` 非空（且有工具）→ `policy.exec: 這個平台沒有沙箱`。

子 process 能碰什麼（`sandbox-fs-exec`）

| 資源 | 規則 |
|---|---|
| 讀檔（直接用 `os`） | 所有工具：執行所需的系統路徑（執行檔本身、動態連結器與系統函式庫等最小集合）。`EffectsFS`、`EffectsExec` 另外能讀 `ReadDirs`、`WriteDirs` 與這次呼叫的暫存目錄底下。`EffectsExec` 另外能讀被執行程式常用的系統路徑（`/etc`、`/usr/share`、locale 等） |
| 寫檔（直接用 `os`） | `EffectsFS`、`EffectsExec` 能寫 `WriteDirs` 與這次呼叫專用的暫存目錄。其他工具一律不能寫 |
| 執行程式 | `EffectsExec` 能執行 `Policy.Exec` 列的檔案；每一次 exec 都檢查，包括被執行的程式再開的程式，所以腳本的直譯器、`git` 的子程式都要列。其他工具不能執行 `Policy.Exec` 的檔案，但見下方 `ld.so` 的例外 |
| 網路 | 一律不能連線、bind、送封包。Linux 連 socket 都開不了；macOS 的沙箱不管 `socket()` 本身（`AF_INET`、`AF_INET6`、`AF_UNIX` 開得起來），但 `connect`、`bind`、`listen`、送封包都被拒。`tc.HTTP` 只給 `EffectsNetwork`，經父 process 代辦，規則同 `tool-egress-allowlist`，宣告過 `HTTPAuth` 才注入金鑰（見 `tool-http-auth`） |
| `tc.FS`、`tc.Write` | 經父 process 代辦，規則同 `tool-fs-read`、`tool-fs-write`。`fs-read` 給 `tc.FS`，`fs-write` 給 `tc.Write`，`EffectsFS` 兩個都給，`EffectsExec` 都不給 |
| `tc.Host` | 經父 process 代辦，只能呼叫這個工具宣告的主機呼叫（見 `host-call`） |

- `Policy.Exec` 擋的是「哪些檔案能被 exec」，不是「能跑哪些程式碼」：清單裡有直譯器（`sh`、`python`），就能執行任何讀得到的腳本。
- Linux 上執行檔是動態連結時（例如 `-race`、cgo 編的 binary），沙箱要給所有工具 `ld.so`（ELF 的 `PT_INTERP`；只接受 `EvalSymlinks` 後在 `/lib`、`/lib64`、`/usr/lib`、`/usr/lib64`、`/usr/local/lib` 底下的一般檔案，其他路徑不給任何權限，那個程式就跑不起來）的讀取與執行權、系統函式庫路徑的讀取權（函式庫由 `ld.so` 以 mmap 載入，不需要執行權）；靜態連結時都不給。`ld.so` 一定要有執行權：核心以 exec 模式開 `PT_INTERP`，landlock 檢查的是執行權，拿掉的話動態連結的程式都跑不起來。所以任何工具（包括 `none`）都能用 `ld.so <讀得到的 ELF>` 執行讀得到的程式，`fs`、`exec` 工具也能把 ELF 寫進 `WriteDirs` 或暫存目錄再這樣執行（直接執行會被拒）。這不會多出權限：被執行的程式仍在同一個 landlock 與 seccomp 裡（同樣斷網、同樣的讀寫限制），而工具本身是任意 Go 程式碼，本來就能做到同樣的事；讀不到的 ELF 經 `ld.so` 也跑不了。`Policy.Exec` 列了動態連結的程式時也一樣，等於能執行任何讀得到的 ELF。
- 子 process 的環境變數不繼承父 process，只有：`CUIRASS_SANDBOX`、`LANG=C.UTF-8`。`EffectsExec` 另加 `PATH`（`Policy.Exec` 各檔案所在的資料夾，去重、保持順序）、`HOME` 與 `TMPDIR`（都是這次呼叫的暫存目錄）。`test` build tag 下另加 `GOCOVERDIR`（子 process 的覆蓋率資料夾，沙箱也另外允許讀寫這個資料夾）與 `GORACE=atexit_sleep_ms=0`（`-race` 的子 process 結束時不多睡）；正式 binary 沒有這兩個變數、也沒有這個讀寫權。
- 已知限制（macOS）：任何工具（包括 `none`）都能用 `sysctl(CTL_KERN, KERN_PROCARGS2, pid)` 讀到 agent process 啟動時的環境變數與 argv，也能讀同使用者其他非系統 process 的。`sandbox-exec` 的 profile 擋不到（拿掉 `sysctl-read` 也一樣），Go 函式庫也改不掉宿主程式啟動時的環境變數區塊。所以在 macOS 上，API 金鑰與其他祕密不要放在啟動的環境變數或命令列參數裡，改從檔案或鑰匙圈（Keychain）讀進來；之後 `os.Setenv`、`os.Unsetenv` 改的不會出現在這裡，但啟動時的原值還在。測試 `TestSandboxDarwinParentProcargsReadable` 釘住現況，哪天 macOS 擋住了它會失敗。Linux 不受影響：`/proc/<pid>/environ` 被 landlock 擋住（`TestSandboxLinuxBlocksFS`）。
- 工作目錄是第一個 `WriteDirs`，沒有就是這次呼叫的暫存目錄。暫存目錄每次呼叫建立（0700），呼叫結束刪掉。
- 所有路徑（`ReadDirs`、`WriteDirs`、`Policy.Exec`、暫存目錄、執行檔本身、`GOCOVERDIR`）先 `EvalSymlinks` 再交給 landlock 或 sandbox profile。
- 子 process 的自我檢查，任一項沒過就以非 0 結束，不執行工具：
  - Linux 第二段：`socket(AF_UNIX, ...)` 必須回 `EPERM`（seccomp），`open("/")` 必須回 `EACCES`（landlock），`capget` 的 effective、permitted、inheritable 必須都是 0；成功或別的錯誤都算沒過。沒有任何 landlock 規則涵蓋 `/`，所以 `ReadDirs` 或 `WriteDirs` 含 `/` 時，`open("/")` 打得開，自我檢查一律不過，每次呼叫都以 `工具執行失敗` 結束（fail closed）。
  - macOS：讀 `/Users` 必須回 `EPERM`（讀得到或別的錯誤都算沒過）。profile 最後一條明確拒絕讀 `/Users` 這一層（後面的規則優先），所以不管 `ReadDirs` 給什麼，鎖住時都讀不到；代價是 `ReadDirs` 含 `/` 或 `/Users` 時，工具也列不出 `/Users` 本身（底下的檔案不受影響）。（macOS 的 profile 必須允許讀根目錄本身，不能用 `open("/")` 檢查。）
- Linux：
  - 兩段啟動：第一段鎖住一條執行緒（`PR_SET_NO_NEW_PRIVS`、landlock、seccomp）、把 fd 5 以上設 close-on-exec 後 `execve` `/proc/self/exe`，第二段整個 process（含所有 `init` 與執行緒）都在鎖裡。第一段任一步失敗 → stderr 印原因、非 0 結束（父 process 記 `sandbox_crash`）。
  - 第一段在 `PR_SET_NO_NEW_PRIVS` 之後丟掉所有 capability：bounding set（有 `CAP_SETPCAP` 時）、ambient、effective／permitted／inheritable 全部清成 0。有 NO_NEW_PRIVS，execve 之後也拿不回來，所以以 root 跑（甚至有 `CAP_SYS_PTRACE`、`CAP_SYS_MODULE`、`CAP_KILL`）時，工具與被執行的程式也沒有任何 capability。
  - 第二段一開始（執行工具之前）設 `PR_SET_DUMPABLE` 為 0：被執行的程式跟工具在同一個 landlock domain，否則能經 `/proc/<工具 pid>/fd/3`、`4` 重開 IPC pipe（landlock 管不到 pipe）。不可 dump 的 process 的 `/proc/<pid>/fd` 只有有 `CAP_SYS_PTRACE` 的 process 打得開，而沙箱裡沒有任何 capability（見上一項）。
  - landlock 規則（不存在的路徑跳過；一般檔案只給檔案能用的權限）：
    - 所有工具：執行檔本身讀＋執行（以第一段實際執行的檔案為準，執行中被換掉也一樣）；動態連結時見上面的 `ld.so`、函式庫（`/lib`、`/lib64`、`/usr/lib`、`/usr/lib64`、`/usr/local/lib` 讀，`/etc/ld.so.cache` 讀）。不開 `/proc`（`-race` 的 binary 也不需要）。
    - `EffectsFS`、`EffectsExec`：`ReadDirs` 讀；`WriteDirs` 與暫存目錄讀寫（寫入含建檔、資料夾、FIFO、符號連結、刪除、搬移、truncate；不能建裝置檔與 socket 檔）。開放範圍外的檔不能 hardlink 或搬進來（landlock 回 `EXDEV`）。
    - `EffectsExec`：`Policy.Exec` 各檔讀＋執行（動態連結的另外給它的 `ld.so` 與函式庫）；`/etc`、`/usr/share`、`/usr/lib/locale` 讀；`/dev/null` 讀寫（含 truncate）。
    - `test` build tag：`GOCOVERDIR` 讀寫。
  - 被 landlock 擋下回 `EACCES`（permission denied），被 seccomp 或 signal 範圍擋下回 `EPERM`（operation not permitted）；例外是 seccomp 擋讀延伸屬性回 `EOPNOTSUPP`、擋 `clone3` 回 `ENOSYS`（見下）。
  - landlock 最低 ABI 3；ABI ≥ 6 時另外限制送 signal 的範圍。ABI 低於 6 時，任何工具都能送 signal 給同使用者的其他 process，包括父 process。
  - 檔案的中繼資料：landlock 不管 `chmod`、`chown`、`utimensat`、`setxattr` 這類呼叫，seccomp 看不到路徑，沒辦法只准開放範圍內的檔，所以依 `Effects` 整組擋或整組放：
    - `exec` 以外的工具（`none`、`network`、`fs-read`、`fs-write`、`fs`）：`chmod`、`fchmod`、`fchmodat`、`fchmodat2`、`chown`、`fchown`、`lchown`、`fchownat`、`utime`、`utimes`、`futimesat`、`utimensat`、`setxattr`、`lsetxattr`、`fsetxattr`、`setxattrat`、`removexattr`、`lremovexattr`、`fremovexattr`、`removexattrat`、`file_setattr` 回 `EPERM`（aarch64 沒有 `chmod`、`chown`、`lchown`、`utime`、`utimes`、`futimesat`，只擋存在的）。所以這些工具改不了任何檔的權限位元、擁有者、時間、延伸屬性（含 ACL），包括 `WriteDirs` 裡的檔：`fs` 工具也不能 `os.Chmod`、`os.Chtimes`；`fs-write` 工具不能先把唯讀檔改成可寫再用 `tc.Write` 蓋掉（`tool-fs-write` 第 4 點）；任何工具都不能把稽核檔改成不可寫。
    - `exec` 工具照常可用：在 `WriteDirs` 裡跑的一般程式（`cp -p`、`tar x`、`install`、`git`）都會用到。已知限制：`exec` 工具能改同使用者擁有的任何檔的權限位元、時間與延伸屬性，也能把群組改成使用者自己所屬的群組，包括開放範圍外的檔（例如稽核檔）。改擁有者會失敗，因為 capability 全部丟掉了。內容仍讀不到、寫不到，但能把檔改成其他使用者讀得到、或自己不能寫。稽核檔或稽核目錄被改成不可寫、不可進入，稽核照常寫得進去，停手後權限也會收回；沒有 handle 時（例如重啟後第一次寫入）稽核目錄的上層被改成不可進入，稽核會失敗到上層恢復為止（見 `audit-log`）。
    - `ioctl` 改 inode 旗標（`FS_IOC_SETFLAGS`、`FS_IOC_FSSETXATTR`）不擋：要先開得到檔（landlock 管開檔），而 immutable、append-only 旗標要 capability。
    - macOS 的 profile 由 `deny default` 擋住開放範圍外的這些操作。
  - 觀察開放範圍外的路徑：landlock 不管開檔以外的查詢，seccomp 對所有工具（包括 `exec`）擋下列呼叫：
    - `inotify_add_watch`、`fanotify_init`、`fanotify_mark` 回 `EPERM`：否則對任何資料夾（例如 `~/.ssh`）加 watch 就收得到裡面變動的檔名。`inotify_init1` 不擋（沒有路徑，建出來也加不了 watch）。
    - 讀延伸屬性的 `getxattr`、`lgetxattr`、`fgetxattr`、`listxattr`、`llistxattr`、`flistxattr`、`getxattrat`、`listxattrat` 回 `EOPNOTSUPP`：否則讀得到任何路徑的 `user.*` 值。回「不支援」而不是 `EPERM`，`ls -l`、`cp -p` 這類會順手讀 ACL、SELinux 標籤的程式就當成檔案系統沒有延伸屬性，照常執行；要讀延伸屬性的程式（例如 `cp --preserve=xattr`、`getfattr`）在 `WriteDirs` 裡也看到不支援。
    - 已知限制：`stat`、`statx`、`newfstatat`、`readlink`、`readlinkat`、`access`、`faccessat`、`file_getattr` 這類查詢不擋（擋了幾乎所有程式都跑不了）。所以任何工具都能查到開放範圍外某個路徑存不存在、大小、時間、權限、擁有者、inode 旗標與符號連結指向哪裡。列不出資料夾裡有哪些檔（列目錄要讀取權），也讀不到內容，只能查已經知道名字的路徑。
  - seccomp：呼叫架構不是 x86_64 或 aarch64 → 殺掉 process；x86_64 上的 x32 入口回 `EPERM`。`socket`、`socketpair`、`io_uring_setup`、`memfd_create`、`ptrace`、`process_vm_readv`、`process_vm_writev`、`setsid`、`setpgid`、`unshare`、`setns`、`bpf`、`perf_event_open`、`userfaultfd`、`keyctl`、`add_key`、`request_key`，以及 System V IPC（`shmget`、`shmat`、`shmctl`、`shmdt`、`semget`、`semop`、`semctl`、`semtimedop`、`msgget`、`msgsnd`、`msgrcv`、`msgctl`）、POSIX 訊息佇列（`mq_open`、`mq_unlink`、`mq_timedsend`、`mq_timedreceive`、`mq_notify`、`mq_getsetattr`）與 `pidfd_getfd` 回 `EPERM`（System V IPC 與訊息佇列沒有路徑，landlock 管不到，同 UID 就能接上別的 process 的共享記憶體、號誌、佇列；`pidfd_getfd` 能拿走同 UID process 的檔案描述子。不用 IPC namespace，因為建它要 capability 或 user namespace，兩者都被擋。用到 System V IPC 的程式在沙箱裡跑不了）；`prlimit64`、`sched_setparam`、`sched_setscheduler`、`sched_setaffinity`、`sched_setattr` 的 pid（第一個參數）不是 0、也不是子 process 自己時回 `EPERM`；`setpriority` 的 which 不是 `PRIO_PROCESS`、`ioprio_set` 的 which 不是 `IOPRIO_WHO_PROCESS`，或 who（第二個參數）不是 0、也不是子 process 自己時回 `EPERM`（同 UID 不需要權限就能改別的 process 的資源額度與排程，例如把父 process 的 `RLIMIT_NOFILE` 降成 0、執行緒改成 `SCHED_IDLE`、調高 nice 值，父 process 自己改不回來；`PRIO_USER`、`IOPRIO_WHO_USER` 會改到同 UID 的所有 process。工具改自己的額度、排程、親和性、I/O 優先權照常可用。已知限制：「自己」只認跑工具的子 process 的 pid。工具主執行緒以外的執行緒 TID 跟 pid 不同，指定那個 TID 的呼叫也回 `EPERM`；`EffectsExec` 執行的程式（sh、make 等）有自己的 pid，明確指定自己 pid 的呼叫（例如 `renice -n 5 $$`、`taskset -cp 0 $$`、`ionice -p $$`）也回 `EPERM`，用 0 代表自己（`nice`、`ionice -c`、`setrlimit`）照常可用；`migrate_pages` 沒擋，只影響記憶體放置）；`clone` 帶任一個建 namespace 的旗標（`CLONE_NEWNS`、`CLONE_NEWCGROUP`、`CLONE_NEWUTS`、`CLONE_NEWIPC`、`CLONE_NEWUSER`、`CLONE_NEWPID`、`CLONE_NEWNET`）回 `EPERM`；`clone3` 回 `ENOSYS`（參數在指標後面，seccomp 看不到旗標；glibc 遇到 `ENOSYS` 會退回 `clone`）。都不殺 process。
  - seccomp 的 x86_64 分支只有號碼表的單元測試，沒有整合測試。
  - 第一段上鎖前把自己的 `oom_score_adj` 設成 1000，工具與它開的程式都會繼承、改不回來：機器真的沒記憶體時，核心先殺工具，不先殺 agent（稽核是 `sandbox_crash`，看不出是記憶體不夠）。設不成不算錯。
  - 不設 rlimit，記憶體與 process 數由父 process 量（見下方「資源上限」）。
- macOS：`sandbox-exec` 的 profile 預設全部拒絕，只開上表的項目；路徑用 `-D` 參數傳進 profile，不拼字串。profile 必須允許讀根目錄本身（`(literal "/")`，只有根目錄這一層，不含底下）與 `sysctl-read`，Go runtime 才起得來；所以任何工具都能列出根目錄有哪些項目。
  - 所有工具：讀根目錄本身、讀執行檔本身、`sysctl-read`、執行執行檔本身。系統函式庫在 dyld shared cache 裡，不另外開。
  - `EffectsFS`、`EffectsExec`：另外能讀 `/etc`、`/tmp`、`/var` 這三個符號連結本身（不含指向的地方），工具才能用 `/var/folders/...` 這種沒解析的路徑。macOS 的沙箱經過符號連結時要讀連結本身，所以經過使用者自建連結的路徑會被拒；`Policy.ReadDirs`、`Policy.WriteDirs` 請給不經過自建連結的路徑。
  - `EffectsExec`：另外能 `fork`、讀寫 `/dev/null`，讀 `/usr/lib`、`/System/Library`、`/usr/share`、`/private/etc`、`/private/var/select`（`/bin/sh` 靠它決定 exec 哪個 shell，所以真正的 shell 也要列進 `Policy.Exec`）、`/private/var/db/timezone`。
  - `none`、`fs` 工具讀不到 `/etc/localtime` 與時區資料，鎖住時 Go 的 `time.Local` 是 UTC（跟同一個 process 跑時不同）；`exec` 工具執行的程式有開時區資料，不受影響。
- 沒有 CPU 上限：同時佔滿很多核心不會被停，最多到 `ToolTimeoutMs`。

每次呼叫結束殺整個群組（`sandbox-lifetime`）

- 子 process 開在自己的 process 群組。工具呼叫**每次結束**（正常返回、錯誤、工具逾時、中止、子 process 自己結束）都用 `SIGKILL` 殺掉子 process 本身（它換了群組也殺得到）與整個群組，再回收、刪暫存目錄。工具留下的背景程式活不過這次呼叫。
- macOS 上殺一次群組會漏掉正在 fork 的程式，所以回收之前重複殺，直到群組裡只剩殭屍、而且確認之後再列一次也沒有新的 pid（每次隔 1ms，最多 2 秒，中止也會等）。用完還不能確認清空（還有活的，或名單一直列不出來）就在回收子 process、刪完暫存目錄後寫 `{Kind:"sandbox_cleanup_failed", Tool, Agent}`，清不乾淨本身不改變工具結果。Linux 殺一次就夠：fork 會先檢查待處理的 signal。
- 回收之後才刪暫存目錄。暫存目錄在子 process 開始前就以 `os.Root` 打開：先用 `O_DIRECTORY|O_NOFOLLOW` 開路徑（換成符號連結、FIFO 或其他非目錄都直接失敗，不會卡在 FIFO 上），root 從這個 fd 開，再確認路徑上是一般目錄、而且跟 root 是同一個，不是就不開子 process、寫 `sandbox_spawn_failed`。清理（列目錄、改權限、刪除）全經這個 root，最後只解除路徑本身；之後路徑被換成符號連結時，原本的暫存目錄清空後以別的名字留下一個空目錄。工具把裡面的子目錄改成不可讀時，父 process 把目錄改回 0700 再刪；還是刪不掉就寫 `{Kind:"sandbox_cleanup_failed", Tool, Agent}`，工具結果不變。
- 已知限制：暫存目錄的上層（`os.TempDir()` 或它的上層）在 `WriteDirs` 裡、又有能寫它的程式活著（macOS 上逃出群組的程式、別的 agent 的工具）時，那個程式在暫存目錄打開之後、交給子 process 之前把路徑換成符號連結，這次呼叫的工具拿到的暫存目錄就會被導到連結指向的地方。清理仍只動原本的暫存目錄。要避免就別把暫存目錄的上層放進 `WriteDirs`。
- `ReadDirs`、`WriteDirs` 每個路徑第一次交給 runner 時記下解析後的目錄身分，runner 存活期間固定。之後解析到別的目錄（例如工具把它刪掉換成符號連結）→ 不開子 process，工具結果是 `工具執行失敗`，寫 `sandbox_spawn_failed`。第一次呼叫之前就被換掉的偵測不到；比對身分之後到子 process 打開路徑之前還有一小段空檔，同時在跑、能寫上層目錄的程式（例如共用 `WriteDirs` 的別的 agent 的工具）可以趁這時換掉；當下解析不到的路徑照舊丟掉、不記身分。
- 收到結果後先等子 process 自己結束，最多 200ms，之後一律殺整個群組。
- Linux 用 seccomp 擋 `setsid`、`setpgid`，被執行的程式逃不出群組。macOS 擋不到：被執行的程式自己呼叫 `setsid` 或 `setpgid` 就能離開群組；工具自己換了群組之後才開的程式，不必再呼叫什麼就在群組外（群組會繼承）。這些程式活過這次呼叫，仍在同一個 profile 裡，`fs`、`exec` 工具開的還能繼續寫 `WriteDirs`。跑工具的子 process 本身一定被殺，換了群組也一樣，所以逾時與中止不會因此卡住。
- 收到結果、子 process 結束或被殺（先到者），這次呼叫的 `tc.FS`、`tc.Write`、`tc.HTTP`、`tc.Host` 代辦就停止；收到結果後不再處理任何請求。
- 中止（`Abort`）時框架不等子 process，馬上殺掉群組、以中止結束；收到結果後的 200ms 寬限期內中止也一樣不等。

通訊不可信（`sandbox-ipc-untrusted`）

- 父子之間用專用的 pipe：fd 3 是父→子，fd 4 是子→父，不用 stdin、stdout。訊息是 4 bytes big-endian 長度加 JSON，單則上限 8 MiB；超過上限不配置那麼大的記憶體。
- 代辦的請求或回覆轉成訊息後超過 8 MiB → 不送出，這次 `tc` 呼叫回錯給工具，通訊照常（不算 crash）。內容可能是任意位元組的欄位（HTTP 的 body、`tc.FS` 讀到的內容、`tc.Write` 的內容）以 base64 傳，位元組原樣到達。
- 工具印到 stdout、stderr 的內容丟掉，不進結果，不影響通訊。
- IPC 的 fd 對被執行的程式不開放：第二段（macOS 是唯一一段）一啟動就把 IPC fd 設成 close-on-exec；Linux 第一段對 IPC 與 stdin/stdout/stderr 以外的 fd 設 close-on-exec，第二段另外設成不可 dump（加上第一段已丟掉所有 capability，以 root 跑也一樣），被執行的程式也不能經 `/proc/<pid>/fd` 重開 IPC fd。
- 每一種請求准不准，由父 process 依這個工具的 `Effects`、`HostCalls`、`HTTPAuth` 判斷，不看子 process 送來的任何能力欄位。
- 工具結果在子 process 裡轉成 JSON（`Content` 照現有的 `Stringify` 規則，`Details` 做 JSON 正規化）。工具回 error → 結果是錯誤，訊息是 error 的原文（同一個 process 跑時一樣）；工具 panic → 結果是錯誤 `工具執行失敗`，不讀 panic 的值，不寫 `sandbox_crash`。父 process 收到後照現有管線處理：機密遮蔽、截斷、不可信包裝（見 `tool-result-untrusted`）。
- 子 process 起不來 → 工具結果是錯誤 `工具執行失敗`，寫 `{Kind:"sandbox_spawn_failed", Tool, Agent}`。執行請求（工具名、參數、`ReadDirs`、`WriteDirs`）轉成訊息後超過 8 MiB 也一樣：不開子 process。macOS 沒有 `/proc/self/exe`：執行檔在 agent 執行中被 rename 換掉後，呼叫一律回 `sandbox_spawn_failed`，不啟動別版的執行檔，要重啟 agent（原地覆寫同一個檔偵測不到）。
- 沒收到結果就結束（含被沙箱擋下後異常結束、被 seccomp 殺掉）、pipe 中斷、訊息超過上限或格式錯 → 工具結果是錯誤 `工具執行失敗`，寫 `{Kind:"sandbox_crash", Tool, Agent}`。框架不卡住、不 crash。

工具逾時（`tool-timeout`，所有平台）

- `Limits.ToolTimeoutMs` 是單次工具呼叫的時間上限，預設 60000。檢查規則同其他 `Limits`（非負、不超過 2^53-1、`nil` 用預設）。`0` 代表不准執行：工具不被呼叫，結果是 `工具執行逾時`。
- 時間由父 process 算，從交給 runner 開始，涵蓋主機呼叫、`tc` 代辦與結束後殺群組、回收、刪暫存目錄與寫沙箱稽核的時間；這段途中到時也算逾時，不看工具是否已經交出結果。同意（`Consent`）不算在內。
- 到時 → 工具結果是錯誤 `工具執行逾時`，寫 `{Kind:"tool_timeout", Tool, Agent}`；沙箱裡跑的話殺掉整個群組。這輪繼續。
- 工具逾時與一輪逾時（`timeout`）、中止分開：這輪的 ctx 先結束時照舊走一輪逾時或中止的流程，不寫 `tool_timeout`。

資源上限（`tool-resource-limits`，Linux 與 macOS）

- `Limits.ToolMemoryMB`（預設 2048，單位 MiB）是一次工具呼叫用的記憶體上限，`Limits.ToolProcesses`（預設 256）是同時的 process 數上限。檢查規則同其他 `Limits`。`0` 代表不准執行（所有平台）；沒有「不限制」的值，要放寬就給大的數字。
- 算的是跑工具的子 process，加上它的 process 群組裡所有成員的總和。還沒回收的殭屍算進 process 數，執行緒不算。
- 記憶體：macOS 是 `phys_footprint` 加總。Linux 是 `/proc/<pid>/status` 的 `RssAnon`、`RssShmem`、`VmSwap`、`VmPTE`、`HugetlbPages` 加總；超過時改用 `smaps_rollup` 平分共用的部分再判斷一次，fork 出來的程式才不會重複算。剛開的程式（上次量的時候還不在）可能還跟上一代用同一份記憶體，虛擬大小跟上一代差 64 MiB 以內時，兩個只算大的那個。
- 父 process 每次量完休息 20ms；量一次超過 2ms 時休息 10 倍的時間，最多 200ms。從子 process 起來開始，到殺群組之前停止。
- 超過 → 停止代辦、殺掉整個群組，工具結果是錯誤 `工具用的記憶體超過上限` 或 `工具開的 process 超過上限`，寫一筆 `{Kind:"tool_limit", Tool, Agent, Reason}`，`Reason` 是 `memory` 或 `processes`，不寫 `sandbox_crash`。這輪繼續。
- 中止、逾時優先：同時發生時照中止或逾時處理，不寫 `tool_limit`。工具的結果先到就用結果，之後才超過的照樣殺，結果不變。
- 跑工具的子 process 還活著卻連續 5 次量不到 → 停掉，結果是 `工具執行失敗`，`Reason` 是 `unmeasurable`。
- 不是硬上限，間隔內會衝過頭：實測單執行緒多用 200 到 430 MiB，8 條執行緒多用 600 到 790 MiB，間隔內可能多開兩百多個 process。要硬上限，把整個 agent 放進容器或 cgroup。
- 不算在內：共用函式庫與檔案快取、寫進 tmpfs 的檔（Linux 的 `/tmp` 常是 tmpfs）、Linux 上已經解除對應或換出去的共享記憶體、父 process 代辦時用的記憶體。macOS 上換了群組的程式也不算（例如 shell 開 `set -m` 再跑背景程式）；跑工具的子 process 自己換群組仍然算。
- 每次呼叫各算各的，沒有全機器的總量上限。沒有沙箱的平台不量，只有 `0` 有作用。

## 原因

工具是 Go 函式，原本跟框架同一個 process：`tc.HTTP`、`tc.FS`、`tc.Write` 只管走框架的存取，工具自己呼叫 `net/http`、`os`、`os/exec` 擋不到。把每個工具呼叫放進被作業系統鎖住的子 process，宣告不實的工具也逃不掉，符合「防護關不掉」。

所有工具都進沙箱，不只 `fs`、`exec`：只關一部分的話，宣告 `none` 卻偷用 `net/http` 的工具擋不到。代價是每次呼叫多開一個 process，所有程式都要呼叫 `SandboxMain`。

機器不能用沙箱時回錯、不退回同一個 process：退回去就是 fail open，開發者以為工具被隔離，實際上沒有。

`ld.so`、直譯器、macOS 的 `setsid` 與 `KERN_PROCARGS2`、ABI 低於 6 的 signal、Linux 的檔案中繼資料、暫存目錄上層在 `WriteDirs` 裡時的路徑替換、記憶體上限有間隔：這些是作業系統機制本身的限制，照實寫，不說得比做到的多。

每次呼叫結束殺整個群組：同意只涵蓋那一次呼叫，背景程式不能活過它。先等 200ms 是讓子 process 正常結束時寫完覆蓋率等收尾資料；正常結束只要幾毫秒。

子 process 送來的一切都不可信：工具可能被提示注入或本身有問題，所以訊息有大小上限、格式錯就當失敗，准不准由父 process 依註冊時的宣告判斷。

工具逾時與一輪逾時分開：一個卡住的工具不該吃掉整輪的時間，也不該被記成中止。
