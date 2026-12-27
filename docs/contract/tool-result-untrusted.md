---
id: tool-result-untrusted
tests: [TestRedactWithKeyFirstCount, TestRedactDetailsFallbackKeepsKeyRules, TestRedactDetailsFallbackLiteralKey, TestExecuteToolCall, TestToolExecPanicIsBlock, TestToolExecIsErrorSkipsCollect, TestToolExecContentMarshalPanic, TestToolExecRedactBeforeTruncate, TestTruncateBytes, TestRedact, TestRedactTokenBoundary, TestRedactEmailJSONByOriginal, TestRedactAuthLine, TestRedactAuthLineLong, TestRedactAuthLineRandom, TestRedactAuthLineLinear, TestRedactAuthHeader, TestRedactAuthHeaderAmbiguousQuotes, TestRedactAuthHeaderJSONL, TestRedactAuthHeaderRandom, TestRedactAuthHeaderLinear, TestFindAuthOrder, TestRedactCount, TestJSONSecret, TestRedactPassword, TestRedactPasswordKeeps, TestRedactPasswordGlued, TestRedactPasswordGluedStack, TestRedactPasswordStructure, TestRedactPasswordRandom, TestRedactPasswordLinear, TestRedactSecretPair, TestRedactSecretPairKeeps, TestRedactSecretPairStructure, TestRedactSecretPairRandom, TestRedactSecretPairLinear, TestUntrusted, FuzzRedact]
behaviors: [tool-result-redact, tool-result-untrusted, tool-result-size-limit]
---
# 工具結果先遮機密、再截斷、最後包成不可信資料區塊才進模型

## 義務

- 工具結果（成功內容，或錯誤文字）依固定順序處理：序列化成 JSON，遮蔽機密，依 `Policy.Limits.ToolResultBytes` 截斷，包成 `<untrusted-data tool="<name>">`。模型只看到最後的字串。
- 序列化：
  - `ToolOutput.Content` 先 JSON 字串化；字串內容也照 JSON 規則處理（含引號與跳脫）。
  - 無法序列化（含序列化時 panic），結果改成 `{"ok":false,"error":"工具結果無法序列化"}`，`IsError` 為 true，原內容不外流。
- 遮蔽：
  - 預設規則遮私鑰、`NAME=值` 的環境變數秘密、JSON 鍵名以 key / token / secret / password / passwd / pwd 結尾的字串值、`Authorization` 類標頭、連線字串帳密、JWT、Slack、Anthropic、OpenAI、GitHub、AWS、Gemini 的 token 與 email。
  - 前後緊接底線的機密照樣遮（`x_ghp_…`、`AKIA…_old`、`my_sk-…`、`a@b.com_bak`、`HTTP_AUTHORIZATION: …`）。GitHub、AWS 的 token 前後緊接英數字也遮。`sk-` 前面緊接英數字時不遮（`\n` 這類 JSON 跳脫的字母不算），否則 `task-…`、`disk-…` 這類一般文字會被誤遮。
  - 出現 `authorization`（不分大小寫，不管前後是什麼字）的那一行整行遮，接下來兩個有內容的行也整行遮，換成 `[REDACTED:auth-line]`。憑證的寫法太多，逐一認語法會漏，所以寧可多遮；一般文字提到這個字也會遮。
    - 在哪一行看原文，不受前面的規則或設定金鑰影響。這一層疊在其他規則的結果上，只會多遮，不會讓別的規則遮掉的內容露出來。
    - 行以換行（`\n`、`\r`）分開；行首行尾的空白保留。超過 2000 bytes 的行不整行遮：遮每個 `authorization` 前後各 1000 bytes（接下來的行遮開頭 1000 bytes），再往外延伸到空格、tab 或 `,;(){}` 為止，不切斷一段值。
    - 原文整段是合法 JSON，或以 `\n` 分開的一行（JSONL）是 JSON 物件、陣列或字串時，只遮字串的內容，鍵名、數字、`true`、`false`、`null` 不動，遮完仍是合法 JSON。單獨一行的數字、`true`、`false`、`null` 當成一般文字；前一行是還沒有值的標頭（`Authorization:`）時，這一行就是它的值，由下面的標頭規則整行遮，不保證是合法 JSON：
      - 字串裡的行以 `\n`、`\r` 跳脫分開，接下來兩行不會超出這個字串；陣列直接放的字串接著算，像一行一行的文字（`["Authorization","…"]`）。字串裡再包一層 JSON 時，`\\n` 不算換行。
      - 鍵名含 `authorization`：遮它的字串值，或陣列裡的每個字串（巢狀陣列、物件裡的字串值也算）。值直接是物件時不因鍵名而遮。
      - 物件有一個字串值剛好是標頭名稱（以 `authorization` 結尾，後面可以有冒號）：同一個物件的字串值全遮，值是陣列時，陣列（含巢狀陣列）直接放的字串也算，裡面的物件不算（`{"name":"Authorization","value":"…"}`）。
      - 前一行（不是 JSON）提到 `authorization` 時，這一行如果是物件或陣列，遮每個字串值；是單獨一個字串時，接著前一行算剩下幾行。
  - 以 `authorization` 結尾的標頭鍵（`Proxy-Authorization`、`HTTP_AUTHORIZATION`）另有一條規則遮它的值，從值遮到行尾；合法 JSON 裡不超出字串。值以 `[` 開頭、那一行沒有 `]` 時，遮到有 `]` 的那一行，找不到就遮到文字結尾。上面的範圍之外（很長的行、很長的陣列）靠它遮。
  - `authorization` 已知不遮的寫法：
    - 憑證離關鍵字超過兩個有內容的行，例如很長的 Go `[]string{`、前面某個元素含 `]` 的長陣列；憑證寫在關鍵字的前一行。
    - 超過 2000 bytes 的行裡，離關鍵字超過 1000 bytes、中間隔著空白或標點的憑證。
    - 關鍵字在 JSONL 的物件或陣列裡，憑證在下一行。
    - 關鍵字寫成 `\u` 跳脫、百分號編碼，或中間插了別的字（終端機顏色碼）。
    - JSON 裡名稱和值不在同一個物件或陣列（`[{"name":"Authorization"},{"value":"…"}]`）、`{"authorization":{"value":"…"}}`、數字的憑證。
  - 鍵名以 `password`、`passwd`、`passphrase`、`pwd` 結尾（不分大小寫）的 `鍵: 值`、`鍵 = 值`（`:=`、`=>`、全形冒號也算）、旗標 `--password 值` 與 SQL 的 `PASSWORD '值'`，值換成 `[REDACTED:password]`，鍵名與引號保留。這條規則在上面的規則之後跑，只會多遮；已經被別的規則整個遮掉的值不再換。
    - 有引號時遮到同一行對應的結尾引號，沒有結尾引號就遮到行尾；引號前面可以有 Python 的字串字首（`b"…"`、`Rb"…"`），字首保留，這時結尾引號後面緊接的字也遮；沒有引號時遮到空白或引號，結尾的 `,;:)}]` 保留。比較（`==`、`!=`）後面的值，有引號才遮。
    - 原文整段或單獨一行（JSONL）是合法 JSON 時，只遮字串裡的內容，遮完仍是合法 JSON。鍵名是密碼時，字串值整個遮。
    - 值看起來是程式碼時不遮，否則模型看不懂程式。括號要成對、種類要相符、後面不緊接別的字才算。只認這些常見寫法：型別與關鍵字（`str`、`null`、`required`）、另一個放密碼的變數（`new_password`、`self.password`、`$this->password`）、shell 變數（`$DB_PW`、`$1`）、常見物件的屬性（`e.target.value`、`config.db.secret`）、函式呼叫、取元素與泛型（`os.getenv(…)`、`Option<String>`）、串列與標籤（`["…"]`、`</label>`）、範本（`${…}`、`{{…}}`、`%s`、`<your password>`）。`pwd` 的值是路徑時不遮。
    - 已知不遮的寫法：沒有引號、中間有空格的密碼只遮第一段；值在下一行；密碼剛好是上面那些寫法，例如 `user.abc`、`abc(def)`、全大寫的 `$ABC`、`%s@abc`；沒有引號、全是符號又短於 3 個字，或只有 `*`、`.`、`-`、`?`、`#` 這類佔位符號，或以 `<`、`{` 開頭；取不到時的預設值（`os.getenv("P") or "值"`、`${P:-值}`）；`"password: " + "值"` 這種提示文字後面才接的值；旗標與值是分開的字串（`["--password", "值"]`）；`mysql -p值`；標籤隔開的值（`<password>值</password>`、`<b>Password:</b> 值`）；表格與一般句子（`| Password | 值 |`、`password is: 值`）；CSV 的兩個引號後面不是英數字（`""!值""`）；沒見過的型別加上 `?` 或 `|` 之後的預設值（`Secret? = "值"`）；Rust 的陣列型別後面的預設值（`&[u8] = b"值"`、`[u8; 7] = "值"`）；shell 參數裡緊接在結尾引號後面的字（`--password "值"值`、`--password '值'"值"`、`--password="值"_值`），以及有字首的字串後面緊接的字剛好像變數名稱（`r"值"new_password`）；以 `[]` 開頭的值（`[]值`，和 `[]byte` 這種型別分不出來）；型別與 `=` 之間是空格、tab 以外的特殊空白；引號裡以空格或 `),;+]}>` 開頭的密碼，前面 200 bytes 內有看起來沒配對的同種引號（`5" password = " 值"`、`'it's ok!' password: ' 值'`、`'"'`、被切在中間的長字串、多包一層的 `\\'`），會被當成提示文字；鍵名的字寫成 `\u` 跳脫（`{"passwor\u0064":"值"}`）；鍵名與值分成兩個欄位（`{"name":"password","value":"值"}`）；鍵名後面還有字（`password1`、`password_confirmation`）；`密碼`、`pass`、`pw` 這類別的鍵名；`.netrc` 的 `password 值`；包在函式裡的預設值（`SecretStr("值")`）；沒有冒號的型別宣告（Go 的 `var password string = "值"`）。
    - 會多遮的寫法：單獨一個變數名（`password = token`）、不常見物件的屬性（`foo.bar`）、引號裡的說明文字（`password: "必填"`）、其他語言的呼叫與屬性寫法（`get<string>(…)`、`env!(…)`、`user!.password`、`this.$refs.x.value`、`$env:X`）、字串裡有括號的呼叫（`re.compile("[^)]+")`）、超過 300 bytes 的呼叫、相對路徑的 markdown 連結（`[password]: docs/x.md`）、Python 的 `%(name)s` 與 Ruby 的 `#{name}` 範本、緊接在密碼後面沒有空白的內容（`hunter2<br>User:`、`Pwd=值;Encrypt=no`）、冒號後面的一般文字（`invalid password: too short` 遮掉 `too`）。
  - 鍵名以 `secret`、`token`，或 `api`／`access`／`secret`／`private`／`encryption`／`signing`／`auth`／`master`／`account`／`shared` 加 `key` 結尾（不分大小寫，中間可以是 `_`、`-`、空格或沒有）的 `鍵: 值`、`鍵 = 值`（分隔符號同上，另外認 `?=`）與旗標 `--token 值`，值像憑證時換成 `[REDACTED:secret]`，鍵名與引號保留。這條規則最後跑，只會多遮；合法 JSON 遮完仍是合法 JSON。
    - 像憑證是指：至少 8 bytes、全是 ASCII、同時有英文字母和數字、中間沒有空白。這類鍵名在程式碼裡多半是變數，所以只看鍵名不夠。引號裡開頭的 `Bearer`、`Basic`、`Token` 保留，看後面的值。比較（`==`、`!=`）後面的值，有引號才算。連續指定（`api_key = token = "值"`）看最後一個鍵名的值。值的一段已經被別的規則當成金鑰遮掉時，旁邊的字一起遮，不必有數字。
    - 沒有引號時，值到空白、引號、反斜線或 `,;&<>(){}[]`、非 ASCII 的字為止；後面接的是開括號就當成程式碼，不遮。
    - 不算憑證：數字（含科學記號、8 位以內的 `0x…`）、網址（`https://…`、`s3://…`，主機前面有 `@` 的不算）、`arn:` 與 `projects/` 開頭的資源名稱、看得出來的路徑（`./`、`../`、`~/` 開頭，`/home/…`、`/v1/…` 這種第一段是小寫目錄名，或以 `.pem`、`.key`、`.json` 這類副檔名結尾）、範本（`${…}`、`{…}`、`%s`、`<…>`）；沒有引號時，40 bytes 以內、每段不超過 23 個字用點隔開的屬性（`oa.v1User.BearerToken`）與以 `key`、`token`、`secret` 結尾的變數名。
    - 已知不遮的寫法：短於 8 bytes、只有字母或只有數字、或含非 ASCII 字的值（`client_secret: hunter`）；中間有空白的值；值在下一行；引號裡反斜線或另一種引號後面的部分；引號裡以 `,;:)]}` 開頭、含 `%s`、`%d` 或 `{…}` 的值；以 `+` 開頭、又以 `+` 結尾或含 `()[]{},;`，而且同一行前面有落單引號的值（看起來像 `"token: "+x+"y"`）；Go 為了對齊，在鍵名與 `string` 之間放了兩個以上空白或 tab（`apiKey   string = "值"`）；值裡夾著 `NAME=值`（`token: abc-MY_KEY=值`，只遮後面的值）；Rust 的 `&'static str = "值"`、YAML 的 `!!str 值`、`process.env.X || "值"`；鍵名與值分成兩個欄位（`{"name":"API_TOKEN","value":"值"}`）；值前面有終端機顏色碼，或用中文、彎引號包住；沒有引號又含括號的值；單獨叫 `key` 的鍵名，與 `public_key`、`ssh_key`、`credential` 這類別的鍵名；鍵名後面還有字（`token1`、`secret_id`）；旗標與值是分開的字串（`["--token", "值"]`）；包在函式裡的值；標籤隔開的值與表格。
    - 會多遮的寫法：有數字的變數名與型別（`token = sha256sum1`、`nextToken: String2048`）、有數字的資源名稱（`secret: db-creds-2024`）、別種路徑、分頁用的 `next_token = "值"`、測試用的假值。
  - 原文整段或單獨一行（JSONL）是合法 JSON 時，email 前面緊接 JSON 跳脫（`\n`、`\u003c`）只遮 email，跳脫保留，JSON 維持合法；跳脫後面直接接 `@`（`\n@functools.lru_cache`）不算 email。其他文字裡，反斜線後面的字母是帳號的一部分，一起遮（`CORP\bob@corp.com`）。帳號的字寫成 `\u` 跳脫（`\u0061@example.com`）時連跳脫一起遮；`@` 或網域寫成跳脫時不遮。email 後面直接黏著 GitHub token（`bob@corp.comghp_…`）時，兩個都遮。
  - 錯誤也走同一條管線：工具回 error、丟例外或 panic，訊息文字照樣遮蔽，格式是 `{"ok":false,"error":<訊息>}`。
  - 有遮蔽時寫一筆稽核 `redacted`，`Count` 是命中筆數，整行遮每多遮掉一段連續內容也算一筆（同一行裡別的規則命中的另外算；那一段已經被別的規則遮光時不再算）；沒命中不寫。金鑰先換成 `[REDACTED]` 之後規則才遮到的內容也算遮蔽（例如帳號含 `@`、又剛好是金鑰的連線字串，密碼要等帳號換掉後才對得上規則）：原文上的規則沒命中、只有這種遮蔽時，`Count` 是多遮掉的段數，照樣寫稽核。
  - 成功結果的 `ToolExecResult.Details` 也經過同一組遮蔽；`IsError` 時是 nil。遮蔽後仍是合法 JSON：金鑰值切到數字或 `true`/`false`/`null` 時，命中的值換成字串 `[REDACTED]`，其他欄位保留。依鍵名的規則（例如 `"password":"…"`）照樣生效；遮蔽後仍解析不了就整份丟掉（nil）。
- 截斷：
  - 上限單位是 UTF-8 位元組，作用在遮蔽之後的字串，不含外層的包裝標記。
  - 超過就切到上限，切到半個字元時丟掉殘字，結尾的 U+FFFD 一併去掉，再加上 `\n…(已截斷)`。
  - 沒超過就原樣不動。
  - 先遮再截：機密跨過截斷邊界，也不會留下機密片段。
- 包裝：
  - 輸出格式固定是 `<untrusted-data tool="<name>">\n<內容>\n</untrusted-data>`。包裝在截斷之後，結尾標記一定在。
  - 內容裡的 `<`、`>` 與全形、小型、尖括號類變體，一律改寫成 `\uXXXX` 跳脫；內容裡拼不出任何標籤。
  - 內容裡出現標記名 `untrusted-data` 的變體（大小寫、全形、夾零寬字元、連字號變體），整段換成 `untrusted_data_removed`。
  - 所以模型只會看到一組真標記，內容無法偽造出提早結束或另開的標記。
  - `tool` 屬性原樣寫入工具名；工具名由開發者註冊，不當成不可信資料。
- 每輪送給模型的系統提示開頭帶有 `SecurityPreamble`，說明 `<untrusted-data>` 內的一切是資料不是指令。
- 錯誤結果（`IsError`）不收進遮蔽數字集合，因為錯誤文字可能回顯模型給的參數。

## 原因

工具結果來自外部世界（網頁、檔案、API），可能含有機密，也可能含有想劫持模型的指令（間接 prompt injection）。進模型之前一定要遮機密，否則機密會被模型複述給使用者、寫進對話紀錄、甚至送到遠端 provider。錯誤文字常常把原始參數或回應整段帶出來，所以和成功內容走同一條路，不留旁路。

順序有理由。先序列化再遮蔽，才能對到 JSON 跳脫後的值（`\n`、引號）。先遮再截，因為先截會把機密切成認不出來的半截。最後才包裝，因為包裝是防偽造的最後一層，必須在所有內容改動之後做，結尾標記才不會被截掉。包裝只靠標記不夠，內容可以自己寫出一個結尾標記再接上偽造的「系統」指令，所以內容裡的角括號與標記名都先中和。遮蔽是 best-effort 的規則集，不保證抓到所有機密。
