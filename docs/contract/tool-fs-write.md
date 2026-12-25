---
id: tool-fs-write
tests: [TestOpenDirRootHandleSurvivesSwap, TestOpenDirRootNoFdDir, TestOpenDirRootFIFOSwapped, TestFSWriterCreatesAndOverwrites, TestFSWriterBlocksEscape, TestFSWriterRejectsNonRegularTarget, TestFSWriterReadOnlyTarget, TestFSWriterSizeAndUTF8, TestFSWriterMissingParent, TestFSWriterFailureKeepsTarget, TestFSWriterValidity, TestFSWriterAuditsSuccess, TestFSWriterAfterClose, TestFSWriterBadDirs, TestFSWriterModes, TestFSWriterBlocksFIFOTarget, TestFSWriteViaNew, TestWriteRevokedAfterCall, TestWriteChecksTurnCtx, TestWriteRevokedAfterTurnEnds, TestWriteDeniedWithoutEffect, TestFSWriteToolGetsFS, TestValidityFrom, TestFSWriterParentSwapped, TestFSWriterBlocksFIFOParent, TestWriteRevokedInErrorMethod, TestFSWriterTempPrivate, TestFSWriterReadOnlyDir, TestSandboxToolCannotChmod, FuzzFSPath]
behaviors: [fs-write-allowlist]
---
# 宣告 `EffectsFSWrite` 的工具透過 `ToolCtx.Write` 只能寫 `Policy.WriteDirs` 裡的一般檔案

## 義務

設定

- `PolicyOptions.WriteDirs` 是允許寫的資料夾，每一項的規則與 `ReadDirs` 相同：絕對路徑、`filepath.Clean(dir) == dir`、不是根目錄、存在的資料夾，否則 `New` 回 error（訊息以 `policy.writeDirs` 開頭）。開啟的方式與 `ReadDirs` 相同（先確認是資料夾，Linux、macOS 從 `O_DIRECTORY|O_NONBLOCK` 開好的 handle 開 `os.Root`），確認與開啟之間被換成 FIFO 也立刻回錯；其他平台的限制與 `ReadDirs` 相同。`Dispose` 時關閉。js、plan9 上 `WriteDirs` 非空時 `New` 回 error。
- 有工具宣告 `EffectsFSWrite` 不要求一定有 `WriteDirs`；沒有就是什麼都寫不了，一律擋。

寫檔（`tc.Write(ctx, path, content)`，覆寫或新建整個檔案）

1. 先檢查這次寫入是否仍有效（見下方「有效期」）與 `ctx.Err()`。
2. 內容必須是合法 UTF-8，大小上限 2 MiB（與讀檔同一個上限），超過回錯 `檔案超過 2097152 bytes`，不合法回錯 `內容不是合法的 UTF-8`。在建立任何檔案之前檢查。
3. 路徑比對與 `tc.FS` 相同：對每個資料夾算 `filepath.Rel(dir, path)`，取第一個 `filepath.IsLocal` 且不是 `.` 的資料夾，由它的 `os.Root` 操作。相對路徑、資料夾本身、不在任何 `WriteDirs` 下，一律擋。
4. 目標已存在時：
   - 必須是一般檔案（`Root.Lstat`，不跟 symlink）。資料夾、symlink、FIFO、裝置檔一律擋。
   - 這個行程不能寫入目標（先以不截斷的方式開來寫試試；Unix 加 `O_NONBLOCK`），或擁有者沒有寫入權限（例如 0444，root 也擋）→ 回錯 `目標檔唯讀`，不蓋掉。只看權限位元不夠：別人的 0644 檔放在可寫的資料夾裡，`Rename` 照樣蓋得掉。工具不能先把目標改成可寫再呼叫 `tc.Write`：沙箱裡 `exec` 以外的工具改不了檔案權限（見 `tool-sandbox`）。
5. 上層資料夾必須已存在，不存在回錯 `寫檔失敗`；框架不建資料夾。上層路徑不是資料夾（例如 FIFO）回 `blocked path`；開啟方式與 `ReadDirs` 相同：Linux、macOS 上確認與開啟之間被換成 FIFO（例如 `exec` 工具在 `WriteDirs` 裡掉包）也回 `blocked path`，不會卡住；其他 Unix 或 Linux 沒掛 `/proc` 時，這段空檔仍可能讓這次寫入卡住。上層資料夾在寫入開始時釘住：之後的檢查、暫存檔、改名、清理都對著同一個資料夾。途中這個資料夾被搬走或換掉，寫入照樣進原本那個資料夾，不留暫存檔。
6. 原子寫入：在目標的同一個資料夾以 `O_CREATE|O_EXCL` 建立名稱以 `.cuirass-tmp-` 開頭的暫存檔。暫存檔一律以 0600 建立。寫入、`Sync` 之後再檢查一次有效期與 `ctx.Err()`，通過才對 handle 改成最終權限，再 `Close`，最後 `Root.Rename` 蓋過目標。最終權限：覆寫時是原檔的 `0777` 位元（不帶 setuid、setgid、sticky）；新檔是 0644 套用這個行程的 umask，做法是先建一個同樣以 `.cuirass-tmp-` 開頭的空探測檔看系統給的權限，看完就刪。
7. 第 6 步開始之後任何一步失敗都刪掉暫存檔、回錯，目標檔的內容與權限維持原樣。
8. 取消或逾時時回的錯誤 `errors.Is` 認得 `context.Canceled` / `context.DeadlineExceeded`。
9. 錯誤訊息不含請求路徑。寫入、`Sync`、`Close`、`Rename` 失敗回 `寫檔失敗`；查目標或建暫存檔時分不出原因的錯誤（例如資料夾唯讀、路徑中段是檔案）一律當擋下，回 `blocked path`。
10. agent `Dispose` 之後才呼叫回 `寫檔失敗`，不 panic，不記 `fs_block`。

有效期

- 框架發給工具的 `Write` 只在這次工具呼叫期間有效。呼叫結束（`Execute` 一返回或 panic，在框架讀它回的 error、panic 值之前；或中止、逾時時框架放棄等待）就撤銷。沙箱裡跑時，`tc.Write` 由父 process 代辦，收到結果、子 process 結束或被殺（先到者）就撤銷（見 `tool-sandbox`）。
- 宣告 `EffectsFS` 的工具也拿到能用的 `tc.Write`，規則同上；`EffectsExec` 的工具拿不到。
- 撤銷後呼叫（例如工具把 `tc.Write` 存進背景 goroutine 或留到下一輪）→ 回 `寫檔失敗`，不寫任何東西，寫一筆 `{Kind:"fs_block", Tool, Agent, Reason:"revoked"}`。
- 這一輪的 ctx 已中止時，不管工具傳進來的是哪個 ctx（包括 `context.Background()`）都不寫，回取消錯誤（第 8 點），不記 `revoked`。中止時框架也會撤銷，但呼叫是因中止結束的，之後的寫入都回取消錯誤；呼叫正常返回後才寫（就算 turn 之後結束、ctx 已取消）一律算撤銷後呼叫，記 `revoked`。
- 殘留空檔：最後一次檢查通過之後、`Rename` 完成之前才撤銷或中止，這次寫入仍會完成。

擋下與稽核

- 擋下（不在任何 `WriteDirs` 內、被 `os.Root` 擋、目標不是一般檔案、第 9 點分不出原因的錯誤）→ 回錯 `blocked path`，寫一筆 `{Kind:"fs_block", Tool, Agent, Reason:"write"}`，不記路徑。`Reason:"write"` 用來跟讀檔的 `fs_block` 區分。
- 每次成功寫入寫一筆 `{Kind:"fs_write", Tool, Agent}`，不記路徑。這筆寫失敗不影響已完成的寫入。
- `Tool`、`Agent` 由框架填入，工具改不掉。
- `AuditFailure` 為 `""` 時，`fs-write` 工具預設 `halt`。

殘留與平台

- 行程在寫入途中被砍時，暫存檔（`.cuirass-tmp-` 開頭）會留在資料夾裡。
- 覆寫是改名蓋過，不是就地寫入：目標換成新的 inode，擁有者變成這個行程，原本的 hard link 仍指向舊內容。只保留權限位元（第 6 點）。
- Unix 上 `Lstat` 與 `Rename` 之間目標被換掉的風險低：`rename` 不跟 symlink，蓋資料夾會失敗。
- 唯讀檢查（第 4 點）看的是檢查當下的目標。Unix 上，檢查之後、`Rename` 之前別的行程把目標改成唯讀，這次寫入仍會蓋掉它，並套用檢查時記下的權限：`rename` 不看目標檔的權限位元，也沒有「目標沒變才換」的形式，這個空檔關不掉。能把目標改成唯讀的是擁有者或有特權的行程，它們本來就能讓自己有寫入權、直接改寫目標。Windows 上 `Rename` 不蓋有唯讀屬性的目標，這種情況回 `寫檔失敗`、目標不動（沒有測試覆蓋）。
- Windows 上蓋掉被占用的檔案會失敗，回 `寫檔失敗`。repo 在 Windows 只建置、不跑測試，這部分沒有測試覆蓋。

## 原因

寫檔是比讀檔更直接的破壞管道：被提示注入的模型可能叫工具覆寫設定檔或程式碼。所以寫檔跟讀檔一樣只透過框架給的函式、只能寫開發者明列的資料夾，而且每次呼叫都要先經使用者同意（見 `tool-consent`）。

`Write` 呼叫結束就撤銷：同意只涵蓋那一次呼叫。工具若能把 `Write` 留下來，之後就能不經同意寫檔。

原子寫入：寫到一半失敗或被中止時，不能留下半個檔案；目標要嘛是舊內容，要嘛是完整的新內容。

不沿用 setuid 等位元：模型寫的內容不該繼承原檔的特權。暫存檔一律先用 0600 建立，改名前才改成最終權限：寫到一半被取消時，暫存檔刪掉之前其他使用者也讀不到內容。新檔要套用 umask，但 `syscall.Umask` 會短暫改到整個行程的 umask，所以改用空探測檔問系統。

`tc.Write` 本身不是沙箱：這份契約只保證透過 `tc.Write` 的寫入受白名單與同意限制。工具自己呼叫 `os.WriteFile` 要靠沙箱擋（見 `tool-sandbox`：Linux、macOS 上 `fs-write` 工具不能直接寫任何檔案）；沒有沙箱的平台擋不到。
