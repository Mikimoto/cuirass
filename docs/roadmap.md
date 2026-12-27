# 待辦：從 agent-governance-toolkit 學到的改進

2026-12-16 比較 [microsoft/agent-governance-toolkit](https://github.com/microsoft/agent-governance-toolkit)（commit `9a34cb44`，以下簡稱 AGT）後整理。依序處理，每項一個 feature PR。做完就勾選並填 PR 編號。

路徑縮寫：`GOV/` = `agent-governance-python/agent-mesh/src/agentmesh/governance/`。標「只看過規格」的項目沒有對照 AGT 的實作。

## 先做

1. [x] **機密遮蔽的邊界**：`x_ghp_…`、`AKIA…_old`、`HTTP_AUTHORIZATION: …` 這類前後緊接底線的機密以前會漏。參考 AGT `agent-governance-python/agent-os/src/agent_os/credential_redactor.py:100-103`。
2. [x] **稽核串得起來**：每筆稽核有執行編號（每次 `New` 一個）、序號與輪次；agent 名稱可設定。參考 AGT `GOV/audit_backends.py:162-177`。
3. [x] **同意紀錄寫明誰同意**：`Consent` 要回報核准者，寫進 `consent_granted`、`consent_denied`，沒寫就不執行。參考 AGT `GOV/govern.py:749-760`。
4. [x] **fuzz 測試**：機密遮蔽、連結清理、檔案路徑、串流解析，用 `mise run fuzz` 跑。參考 AGT `agent-governance-python/fuzz/`。

## 之後

5. [x] **session 的 token 上限**：`Limits` 現在只限次數與單次輸出。參考 AGT `GOV/budget.py:32-125`。
6. [x] **規則看得到先前碰過的資料**：規則用 `RuleCtx.Calls()` 看先前執行過的呼叫，能擋「先讀機密、再往外送」；只有 `EffectsNetwork` 的工具能用 `tc.HTTP`。參考 AGT `policy-engine/spec/SPECIFICATION.md:252-264`（只看過規格）。
7. [x] **稽核防竄改**：`NewSignedFileAudit` 每行簽章並編號，`VerifyAudit` 檢查。沒有用 AGT 的雜湊鏈，原因見 `docs/contract/audit-log.md`。參考 AGT `GOV/audit_backends.py:152-190`、`:429-450`。
8. [x] **沙箱的資源上限**：父 process 定期量，限制工具的記憶體與 process 數（`tool-resource-limits`）。不做 CPU 上限：`ToolTimeoutMs` 已擋住跑太久，`RLIMIT_CPU` 在 macOS 對 Go 程式沒作用。參考 AGT `agent-governance-python/agent-sandbox/src/agent_sandbox/docker_provider/provider.py:1129-1152`。
9. [ ] **非同步核准**：有實際需求再做。參考 AGT `policy-engine/spec/SPECIFICATION.md:452-458`（只看過規格）。

## 機密遮蔽的後續

- [x] **`password: 值` 這類寫法**：`password: hunter2`、`db_password = "hunter2"`、`--password hunter2` 只遮值，不整行遮。
- [ ] **`client_secret: 值`、`api_key: 值`、`token = "值"`**：鍵名不是密碼的同類寫法還不遮，只有 `NAME=值`、JSON 鍵名與認得出格式的 token 有規則。`token`、`key` 在程式碼裡很常見，要先想好怎麼不誤遮。
- [x] **工具 HTTP 錯誤的長度上限**：連到的主機回傳很長又格式錯誤的轉址時，錯誤訊息可達數 MB。超過 64 KiB 換成固定文字，不進遮蔽，做法同 provider 錯誤。
- [ ] **JSON 包 JSON 時，帳號的字寫成 `\\u0062` 的 email**：只遮到跳脫後面的部分。
- [ ] **JSON 跳脫後面剛好拼成金鑰開頭**：`\u006A` 後面接 `Iza…`（或 `KIA…`）時，遮蔽會吃掉跳脫的 `A`，JSON 變得解析不了；金鑰沒有外洩。fuzz 測試找到的，極罕見。
- [ ] **長度固定的金鑰黏在一起**：`AIza…`、`AKIA…` 的規則只認固定長度，前面黏著不完整的一段（`AKIA0000AKIA…`）時，後面那個會露出尾巴。fuzz 測試找到的，要兩段直接黏著才會發生。

## 不做

- 影子模式、只記不擋、可關閉的稽核、失敗時放行：等於關閉防護的開關，違反守則。
- OPA、Cedar 政策後端：多出相依套件與新的對外連線。
- 身分與信任分數、MCP 閘道、Docker 後端：不同的問題，或 cuirass 已有更強的做法。
