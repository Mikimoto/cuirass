---
id: tool-http-auth
tests: [TestHTTPAuthInjectsDeclared, TestCheckHTTPHeadersTrimsValue, TestHTTPAuthOverridesToolHeader, TestHTTPAuthRedactsEcho, TestHTTPAuthRedactsBareToken, TestSecretReplacerBareToken, TestSecretReplacerOverlap, TestHTTPErrorRedactsGoQuotedKey, TestSecretReplacerGoQuoted, TestHTTPAuthDropsKeyInHeaderName, TestHTTPAuthNoEncodingOrRange, TestHTTPAuthNewErrors, TestHTTPAuthToolResultRedacted, TestHTTPAuthToolResultRedactsBareToken, TestToolResultRedactsEscapedBareToken, TestRedactWith, TestToolResultKeyInsideKeyName, TestToolDeclsCopied]
behaviors: [http-auth-inject, http-auth-redact]
---
# 宣告 `HTTPAuth` 的工具經 `tc.HTTP` 連到該主機時，父 process 注入金鑰，工具經 `tc.HTTP` 看不到值（macOS 的限制見「注入」）

## 義務

設定

- `AgentOptions.HTTPHeaders map[string]map[string]string`：以主機名稱為鍵，值是要加的 header（形狀同 `HTTPOptions.Headers`）。
- `ToolDef.HTTPAuth []string`：這個工具要用哪些主機的金鑰。註冊時會被複製，之後改呼叫端的切片不影響金鑰注入。
- 主機鍵照 `Policy.Hosts` 的方式正規化（小寫）後比對。下列情況 `New` 回 error：
  - `HTTPHeaders` 的鍵不在 `Policy.Hosts` → `httpHeaders 的主機不在 policy.hosts:<h>`。
  - `HTTPAuth` 非空，但工具不是 `EffectsNetwork`（用不了 `tc.HTTP`，見 `tool-egress-allowlist`）→ `工具 <name> 有 httpAuth,effects 必須是 network`。這項比下一項先檢查。
  - `ToolDef.HTTPAuth` 的主機不在 `HTTPHeaders` → `工具 <name> 的 httpAuth 主機沒有設定 header:<h>`。
  - 兩個主機鍵正規化後相同 → `httpHeaders 的主機重複:<h>`；同一主機的兩個 header 名稱不分大小寫相同 → `httpHeaders 的 header 重複:<h> <name>`。不默默合併。
  - header 名稱不是 token（空字串或含英數與 ``!#$%&'*+-.^_`|~`` 以外的字元）→ `httpHeaders 的 header 名稱不合法:<h> <name 加引號>`；值含 CR、LF、NUL → `httpHeaders 的 header 值不合法:<h> <name>`。訊息不帶值。
- header 值頭尾的空格與 tab 會被去掉，注入與遮蔽都用去掉後的值（`net/http` 送出時本來就會去掉）。

注入（`http-auth-inject`）

- 只有宣告了某主機的工具，`tc.HTTP` 連到那個主機時才加上它的 header；請求仍要先通過 `tool-egress-allowlist` 的所有檢查。沒宣告的工具連同一個主機也不加。
- 工具自己在 `HTTPOptions` 帶了同名 header（名稱不分大小寫）→ 以 `HTTPHeaders` 的值為準。
- 注入在父 process 做，依註冊時的宣告判斷，不看子 process 送來的任何欄位。金鑰值不經 IPC 送進沙箱。限制：macOS 上沙箱裡的工具讀得到 agent process 啟動時的環境變數與 argv（見 `tool-sandbox`），金鑰是從那裡讀來的就擋不住；macOS 上請從檔案或鑰匙圈讀金鑰。

遮蔽（`http-auth-redact`）

- `HTTPHeaders` 的**每個**值都當成金鑰，加進機密遮蔽的比對來源，不分 header 名稱。兩個金鑰的比對重疊或相鄰時合併成一個 `[REDACTED]`，不留下其中一個的片段。所以 `HTTPHeaders` 只放帶金鑰的 header；`Accept`、`X-Version` 這類不是祕密的 header 不要放進來（由工具在 `HTTPOptions.Headers` 自己帶），否則回應與工具結果裡出現同樣的字串（例如 `application/json`、`2`）都會被換成 `[REDACTED]`。
- 比對的字串：
  - 完整的 header 值，不論長短。
  - 值是 `<scheme> <token>` 的形式（第一個空白之前非空，例如 `Bearer sk-…`、`Basic …`、`Token …`）時，另外比對第一個空白之後、去掉頭尾空白的那段；這段少於 8 bytes 不另外比對（太短的片段會把一般文字誤遮），完整的值照樣比對。對方只回顯 token 本身（例如 `invalid key sk-…`）也遮得到。
  - 只在回應 header、body 與連線錯誤：上面每個字串經 Go `%q` 跳脫後的形式（`strconv.Quote` 去掉外層引號；金鑰含引號、反斜線、tab 等字元時才跟原值不同）。token 依原值切出、量長度，再加它的跳脫形式；原 token 少於 8 bytes 時兩種形式都不另外比對。Go 的 HTTP 解析錯誤（狀態行、header 行、`Content-Length` 等）用 `%q` 引用伺服器送來的位元組；回應 header 與 body 裡出現這個形式也一樣換掉。工具結果不比對這個形式，改比對 JSON 跳脫後的形式（見下面）。
- 回應交給工具（或子 process）之前，回應 header 值與 body 裡出現的每個金鑰值都換成 `[REDACTED]`，長度小於 8 的值也換。對方伺服器回顯 header 時，工具看不到值。回應 header 的**名稱**含任何金鑰（不分大小寫比對）時，整個 header 丟掉，不交給工具。已知限制：這一步只換金鑰、不跑機密遮蔽的規則，工具拿到的 body 裡鍵名可能已被金鑰切壞（例如 `[REDACTED]word`），之後工具結果的規則就對不到那個鍵名。
- 工具結果送進模型前，所有金鑰值都換成 `[REDACTED]`（工具結果是 JSON，完整值與 token 含 `"`、`\` 等字元時連同各自 JSON 跳脫後的形式一起換，token 依原值切出；不算進遮蔽計數）。金鑰與機密遮蔽的規則都依原文判斷：金鑰剛好是鍵名的一段（例如金鑰 `pass` 碰上 `"password":"…"`）時，依鍵名的規則照樣遮掉值，不會因為鍵名先被換掉而漏遮。金鑰含規則的停止字元（空白、引號、`:`）時，金鑰後面接著的值也照樣遮掉。整段都是金鑰的匹配只當金鑰換掉，不留下規則沒涵蓋的尾巴。
- 遮蔽比對的是完整的明文 body，所以每個請求（不只注入的）都刪掉工具帶的 `Range`、`If-Range`，`Accept-Encoding` 一律設成 `identity`（工具帶的會被蓋掉，框架不解壓）。回應的 `Content-Encoding` 每一行、逗號分隔的每個值（去空白、不分大小寫）只要有一個不是 `identity`，或狀態碼是 206 → 回錯，不交出 body。否則工具可以要壓縮後的 bytes 自己解壓，或一段段取回回顯內容，每段都不是完整金鑰。
- 只換與上面這些字串完全相同的部分：對方回的是其他編碼過的形式（例如 base64、URL 編碼），或只回顯 token 的一部分時遮不到。

## 原因

所有工具都進沙箱之後，工具要帶 API 金鑰只能把金鑰放進參數或程式碼，模型或子 process 就看得到。由父 process 依宣告注入，金鑰不經 IPC 送進子 process（macOS 上金鑰不要放在啟動的環境變數或 argv，見上面的限制）。

只對宣告過的工具、只對指定主機注入：避免別的工具（或被提示注入的模型改了 URL）把金鑰帶到別處。工具帶的同名 header 以設定為準，模型改不掉金鑰的去向。

先遮再交出回應：伺服器可能把收到的 header 回顯在回應裡，不遮的話金鑰會經工具結果流進模型。

其他需要金鑰的情況（資料庫密碼等）走主機呼叫（見 `host-call`），金鑰不送進子 process（macOS 上同樣不要放在啟動的環境變數或 argv）。
