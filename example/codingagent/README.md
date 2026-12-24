# codingagent:用 cuirass 寫自己的 coding agent

這是教學範例。它示範怎麼用 cuirass 的公開 API 組一個小型 coding agent:工具在沙箱裡讀寫暫存工作區的真檔案。

## 內容

- `workspace.go`:放進暫存工作區的兩個範例 Go 檔(`add.go` 有個 bug)、路徑檢查、列檔與搜尋。
- `agent.go`:四個工具 `list_files`、`read_file`、`write_file`、`search`,以及 `NewAgent`。
- `main.go`:`main` 開頭呼叫 `cuirass.SandboxMain(Tools())`;建暫存工作區、問使用者同意、印出工具事件、最後回答與稽核。
- `agent_test.go`:用 stub provider 驗證行為;`TestMain` 也呼叫 `SandboxMain`。

## 執行

```sh
go run ./example/codingagent                        # 離線,stub 照劇本演:list、read、write、回答;同意自動給並印出
ANTHROPIC_API_KEY=sk-... go run ./example/codingagent  # 改用真的 Claude,每次工具呼叫在終端機問 y/N
go test -tags test ./example/...                    # 跑測試
```

## 防護層在哪裡起作用

- **沙箱**:Linux、macOS 上每個工具呼叫都在被作業系統鎖住的子 process 裡跑。工具宣告 `EffectsFS`,
  只能讀寫 `Policy.WriteDirs`(這裡只給暫存工作區),碰不到網路、不能執行程式。
  子 process 是同一個執行檔,所以 `main` 開頭一定要先呼叫 `cuirass.SandboxMain(Tools())`;
  子 process 從那裡進去跑工具,不會往下執行。工具的工作區從 `tc.WriteDirs[0]` 拿,不能靠 closure 帶進去。
- **使用者同意**:`EffectsFS` 的工具每次呼叫都要 `Consent` 回同意,而且同意要寫明是誰、寫進稽核,所以 `Consent`、`Audit` 都必填。
  這個範例的終端機提示有一個限制:提示印出之前就打好的 `y`,會被當成這次的同意。工具在跑的時候不要先打字;正式環境的介面要讓答案對得上是哪一次請求。
- **路徑檢查**:模型給的路徑先過 `filepath.IsLocal`(不收空字串、絕對路徑、跳出工作區的 `..`),再接到工作區底下。
  `IsLocal` 只看字面;工作區內的符號連結指到外面時,由沙箱擋住。單檔上限 8 KiB。
  工具失敗時回 `IsError: true` 的結果給模型,讓它自己修正,而不是回 Go error。
- **封閉 schema**:每個工具都是 `additionalProperties: false`。模型多塞參數(例如 `write_file` 加 `mode`),
  在工具執行前就被拒,工具不會跑。這是 cuirass 註冊工具的硬性要求。
- **工具白名單**:`Policy.Tools` 只列這四個,模型叫不動別的工具。
- **稽核最小化**:`AuditArgs` 只列 `path`、`query`;檔案內容 `content` 不會進稽核。
- **輸出處理**:工具結果會被遮蔽機密、截斷、標成不可信內容再交給模型(框架自動做)。
