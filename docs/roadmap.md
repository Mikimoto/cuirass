# 待辦：從 agent-governance-toolkit 學到的改進

2026-12-16 比較 [microsoft/agent-governance-toolkit](https://github.com/microsoft/agent-governance-toolkit)（commit `9a34cb44`，以下簡稱 AGT）後整理。依序處理，每項一個 feature PR。做完就勾選並填 PR 編號。

路徑縮寫：`GOV/` = `agent-governance-python/agent-mesh/src/agentmesh/governance/`。標「只看過規格」的項目沒有對照 AGT 的實作。

## 先做

1. [x] **機密遮蔽的邊界**：`x_ghp_…`、`AKIA…_old`、`HTTP_AUTHORIZATION: …` 這類前後緊接底線的機密以前會漏。參考 AGT `agent-governance-python/agent-os/src/agent_os/credential_redactor.py:100-103`。
2. [ ] **稽核串得起來**：每筆稽核加序號、輪次與 session 編號；agent 名稱可設定，現在寫死 `main`（`internal/usecase/agent.go`）。參考 AGT `GOV/audit_backends.py:162-177`。
3. [ ] **同意紀錄寫明誰同意**：`Consent` 能回報核准者，寫進 `consent_granted`、`consent_denied`。`docs/contract/tool-consent.md` 的原因段要求查得到，現在查不到。參考 AGT `GOV/govern.py:749-760`。
4. [ ] **fuzz 測試**：從機密遮蔽、連結清理、路徑檢查、串流解析開始，現在是 0 個。參考 AGT `agent-governance-python/fuzz/`。

## 之後

5. [ ] **session 的 token 上限**：`Limits` 現在只限次數與單次輸出。參考 AGT `GOV/budget.py:32-125`。
6. [ ] **規則看得到先前碰過的資料**：讓規則能擋「先讀機密、再往外送」。參考 AGT `policy-engine/spec/SPECIFICATION.md:252-264`（只看過規格）。
7. [ ] **稽核防竄改**：雜湊鏈加 HMAC。要先想清楚檔案輪替、多個 agent 共用一個 sink、尾端被截斷，以及金鑰放哪裡。參考 AGT `GOV/audit_backends.py:152-190`、`:429-450`。依賴第 2 項的序號。
8. [ ] **沙箱的資源上限**：限制工具的記憶體、CPU 與 process 數。`docs/contract/tool-sandbox.md` 已寫明現在不設 rlimit。參考 AGT `agent-governance-python/agent-sandbox/src/agent_sandbox/docker_provider/provider.py:1129-1152`。
9. [ ] **非同步核准**：有實際需求再做。參考 AGT `policy-engine/spec/SPECIFICATION.md:452-458`（只看過規格）。

## 機密遮蔽的後續

- [ ] **`password: 值` 這類寫法**：`password: hunter2`、`db_password = "hunter2"`、`--password hunter2` 現在不遮，只有 `NAME=值` 與 JSON 鍵名有規則。只遮值，不整行遮。
- [ ] **工具 HTTP 錯誤的長度上限**：連到的主機回傳很長又格式錯誤的轉址時，錯誤訊息可達數 MB，沒先限制長度就進遮蔽（`internal/repository/http.go` 的 `httpErr`）。provider 錯誤已有 64 KiB 上限。
- [ ] **JSON 包 JSON 時，帳號的字寫成 `\\u0062` 的 email**：只遮到跳脫後面的部分。

## 不做

- 影子模式、只記不擋、可關閉的稽核、失敗時放行：等於關閉防護的開關，違反守則。
- OPA、Cedar 政策後端：多出相依套件與新的對外連線。
- 身分與信任分數、MCP 閘道、Docker 後端：不同的問題，或 cuirass 已有更強的做法。
