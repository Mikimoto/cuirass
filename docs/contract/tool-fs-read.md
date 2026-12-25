---
id: tool-fs-read
tests: [TestOpenDirRootHandleSurvivesSwap, TestOpenDirRootNoFdDir, TestOpenDirRootFIFOSwapped, TestFSReaderReadsInsideDir, TestFSReaderBlocksEscape, TestFSReaderNestedDirs, TestFSReaderBlocksFIFO, TestFSReaderSizeLimit, TestFSReaderRejectsInvalidUTF8, TestFSReaderContextCanceled, TestFSReaderBadDirs, TestFSReaderErrorHidesPath, TestToolFSGatedByEffects, TestFSAfterDispose, TestFSReadViaRoot, TestFSReaderAfterClose, TestFSReaderDirSwapped, TestFSReaderBadDirFIFO, FuzzFSPath]
behaviors: [fs-read-allowlist]
---
# 宣告 `EffectsFSRead` 的工具透過 `ToolCtx.FS` 只能讀 `Policy.ReadDirs` 裡的一般檔案

## 義務

設定

- `PolicyOptions.ReadDirs` 是允許讀的資料夾。每一項必須是絕對路徑、`filepath.Clean(dir) == dir`、不是根目錄（`/` 或 Windows 的磁碟根）、而且是存在的資料夾，否則 `New` 回 error（訊息可含該資料夾，資料夾是開發者設定）。開啟前先確認是資料夾，填成 FIFO 等特殊檔時立刻回錯，不會卡住。Unix 上開啟時帶 `O_DIRECTORY|O_NONBLOCK`，再從這個 handle 開 `os.Root`（Linux 用 `/proc/self/fd/N`、macOS 用 `/dev/fd/N`），並確認是同一個資料夾：確認與開啟之間被換成 FIFO 也立刻回錯，不會卡住（`os.OpenRoot` 本身不帶這兩個旗標，直接用名稱開會卡在 FIFO 上）。其他 Unix、或 fd 目錄不存在（Linux 沒掛 `/proc`）時退回照名稱開：同一個資料夾的檢查還在，只剩確認之後被換成 FIFO 會卡住的空檔。要做到需要 `ReadDirs` 上層資料夾的寫入權限，有這個權限的人在 `New` 之前就能把路徑換成別的資料夾。Windows 沒有開 FIFO 卡住的問題，照名稱開。
- `New` 時把每一項開成 `os.Root`，把資料夾釘住；之後資料夾被改名或掉包不影響。`Dispose` 時關閉。`ReadDirs` 本身是 symlink 時，`OpenRoot` 跟過去，視為開發者的選擇。js、plan9 的 `os.Root` 依名稱追蹤資料夾、釘不住，在這兩個平台有 `ReadDirs` 時 `New` 回 error。
- 有工具宣告 `EffectsFSRead` 不要求一定有 `ReadDirs`；沒有就是什麼都讀不到，一律擋。

讀檔（`tc.FS(ctx, path)` 讀整個檔案回字串）

1. 只有宣告 `EffectsFSRead` 或 `EffectsFS` 的工具拿到能用的 `tc.FS`。其他工具拿到的 `tc.FS` 不是 nil，呼叫一律回錯 `工具未宣告 EffectsFSRead`。
2. 路徑比對：對每個資料夾算 `filepath.Rel(dir, path)`，取第一個成功、`filepath.IsLocal` 且不是 `.` 的資料夾，再由那個資料夾的 `os.Root` 開檔。字面比對只負責挑資料夾，真正擋跳出的是 `os.Root`。
   - 不對請求路徑做 `EvalSymlinks`。相對路徑、大小寫不同（Windows 比對路徑不分大小寫，不算）、macOS `/var` 與 `/private/var` 對不上，一律擋。
   - 請求路徑就是資料夾本身，擋。
   - 資料夾裡指向絕對路徑的 symlink 被 `os.Root` 擋，就算目標在資料夾裡也擋。
   - `ReadDirs` 互為上下層時，第一個符合的資料夾負責。
3. 只讀一般檔案：以非阻塞方式開檔（Unix 加 `O_NONBLOCK`），對開好的 handle `Stat`，`Mode().IsRegular()` 才讀。資料夾、FIFO、裝置檔一律擋。FIFO 開檔不會卡住；裝置檔開檔會不會卡住要看驅動程式。
4. 大小上限 2 MiB：不信 `Stat` 的大小，最多讀 2 MiB + 1 byte，超過回錯 `檔案超過 2097152 bytes`，不回半截。剛好 2 MiB 放行。空檔案回 `""`。
5. 內容必須是合法 UTF-8，否則回錯。
6. 開檔前與讀完後檢查 `ctx.Err()`；取消或逾時時回的錯誤 `errors.Is` 認得 `context.Canceled` / `context.DeadlineExceeded`。
7. 錯誤訊息不含請求路徑，並先經機密遮蔽。
8. agent `Dispose` 之後才呼叫 `tc.FS`（例如被放棄的工具 goroutine）回錯，不 panic。

裝置檔

- 檔案類型在開檔之後才檢查。Unix 用非阻塞開檔，FIFO 不會卡住，但開啟裝置檔本身可能有副作用，也可能卡住（看驅動程式是否理會 `O_NONBLOCK`）。`ReadDirs` 裡不要放裝置檔。

擋下與稽核

- 路徑不在任何 `ReadDirs` 內、被 `os.Root` 擋、不是一般檔案，以及檔案不存在與 `Dispose` 之後以外的開檔錯誤（例如權限不足、路徑中段不是資料夾） → 回錯 `blocked path`，寫一筆稽核 `{Kind:"fs_block", Tool, Agent}`，不記路徑。`Tool`、`Agent` 是發出讀檔的工具與 agent，由框架填入，工具改不掉。
- 讀檔成功不另外寫稽核（工具呼叫的 `tool` 稽核已涵蓋）。
- `AuditFailure` 為 `""` 時，`fs-read` 工具跟 `fs`/`exec` 一樣預設 `halt`。

與既有流程的關係

- 讀出的字串放進工具結果後照舊：先遮機密、再依 `ToolResultBytes` 截斷、最後包成不可信資料。
- 寫檔走 `EffectsFSWrite`（見 `tool-fs-write`）。`EffectsFS`、`EffectsExec` 只在有沙箱的平台能註冊（見 `tool-sandbox`）；`EffectsFS` 的工具也拿到能用的 `tc.FS`，`EffectsExec` 的工具拿不到。
- 沙箱裡跑時，`tc.FS` 由父 process 代辦，規則與這份契約相同。

## 原因

工具常需要讀 log 這類本機檔案，但讀檔正是資料外流的管道：模型可能被提示注入，叫工具去讀 `~/.ssh` 或 `.env`。所以框架給一個跟 `tc.HTTP` 同等級的唯讀能力，只能讀開發者明列的資料夾。

唯讀單獨一個 effect（`fs-read`），不直接開放 `fs`：`fs` 聽起來含寫檔，而寫檔沒有任何保護。名字只說實際做到的事。寫檔後來另開 `fs-write`（見 `tool-fs-write`），加上可寫資料夾與使用者同意；`fs`、`exec` 等到有沙箱（見 `tool-sandbox`）才開放。

比對失敗一律擋（fail closed）。看起來擋了、其實放行的路徑比擋錯更糟，所以不幫請求路徑解 symlink，也不容許相對路徑；對不上就擋，讓開發者改成一致的路徑。真正的邊界交給 `os.Root`，它在開檔時逐層檢查，`..`、symlink 跳出都擋，而且資料夾在 `New` 時就釘住，事後掉包無效。

回字串不回 `[]byte`：`[]byte` 進工具結果會被 JSON 轉成 base64，機密遮蔽看不到裡面的 key。

只讀一般檔案：FIFO 或裝置檔一開就可能卡住，讓工具 goroutine 永遠不回來；先非阻塞開檔、再對同一個 handle `Stat`，也避開 stat 與 open 之間檔案被換掉。

上限照實際讀到的算：`/proc` 類檔案 `Stat` 報 0，log 也一直在長，信 `Stat` 的大小會讀進無上限的資料。

`tc.FS` 本身不是沙箱：這份契約只保證透過 `tc.FS` 的讀取受白名單限制。工具自己呼叫 `os.Open` 要靠沙箱擋（見 `tool-sandbox`：Linux、macOS 上 `fs-read` 工具直接讀不到 `ReadDirs`）；沒有沙箱的平台擋不到，就像 `tc.HTTP` 擋不到工具自己用 `net/http`。
