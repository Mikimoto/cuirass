//go:build test

package entity

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustNotContain(t *testing.T, s, sub string) {
	t.Helper()
	if strings.Contains(s, sub) {
		t.Fatalf("%q 不應含 %q", s, sub)
	}
}

func mustContain(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Fatalf("%q 應含 %q", s, sub)
	}
}

func TestRedact(t *testing.T) {
	t.Run("遮蔽 Authorization header 值", func(t *testing.T) {
		out := Redact("Authorization: Bearer abc.def.ghi")
		mustNotContain(t, out, "abc.def.ghi")
		mustContain(t, out, "[REDACTED:")
	})
	t.Run("遮蔽連線字串的帳密", func(t *testing.T) {
		out := Redact("postgres://u:secretpw@h/db")
		mustNotContain(t, out, "secretpw")
		mustContain(t, out, "[REDACTED:")
	})
	t.Run("遮蔽 email", func(t *testing.T) {
		out := Redact("聯絡 a@b.com")
		mustNotContain(t, out, "a@b.com")
		mustContain(t, out, "[REDACTED:")
	})
	t.Run("不遮蔽識別字(欄位/表名)", func(t *testing.T) {
		if out := Redact("TABLE users (id, email_verified)"); out != "TABLE users (id, email_verified)" {
			t.Fatal(out)
		}
	})
	t.Run("redact 是純函式、不改原字串引用", func(t *testing.T) {
		// Go 字串不可變,「不改原字串」由語言保證;這裡只驗兩次結果相同。
		input := "Authorization: Bearer abc.def.ghi"
		if Redact(input) != Redact(input) || input != "Authorization: Bearer abc.def.ghi" {
			t.Fatal("結果不穩定")
		}
	})
	t.Run("DEFAULT_REDACT_PATTERNS 每條配替代標記", func(t *testing.T) {
		for _, p := range defaultRedactPatterns {
			mustContain(t, p.Replace, "[REDACTED:")
		}
	})
	t.Run("遮蔽 Google API key(AIza...)", func(t *testing.T) {
		key := "AIza" + strings.Repeat("x", 35)
		out := Redact("key " + key)
		mustNotContain(t, out, key)
		mustContain(t, out, "[REDACTED:gemini-key]")
	})
}

// \b 把底線當成字的一部分:前後緊接底線的機密以前會漏。
func TestRedactTokenBoundary(t *testing.T) {
	gh, aws := "ghp_"+strings.Repeat("aB3d", 9), "AKIAABCDEFGH12345678"
	sk, proj := "sk-"+strings.Repeat("aB3d", 6), "sk-proj-"+strings.Repeat("aB3d", 6)
	for _, c := range []struct{ in, want string }{
		{"x_" + gh, "x_[REDACTED:api-key]"},
		{"x" + gh, "x[REDACTED:api-key]"},
		{gh + "_old", "[REDACTED:api-key]_old"},
		{"x_" + aws, "x_[REDACTED:api-key]"},
		{"x" + aws + "y", "x[REDACTED:api-key]y"},
		{aws + "_old", "[REDACTED:api-key]_old"},
		{"my_" + sk, "my_[REDACTED:api-key]"},
		{"_" + proj + " z", "_[REDACTED:api-key] z"},
		// AWS 規則沒有邊界,不能先跑而把別家的金鑰切半
		{"AIza" + strings.Repeat("x", 10) + aws + "zzzzz", "[REDACTED:gemini-key]"},
		{"alice@example.com_bak", "[REDACTED:email]_bak"},
		// email 後面直接黏著 token:email 不能只吃掉 ghp,露出剩下的部分
		{"alice@example.com" + gh, "[REDACTED:email][REDACTED:api-key]"},
		{"alice@example.c" + gh, "[REDACTED:email][REDACTED:api-key]"},
		{"alice@example.com" + gh + gh, "[REDACTED:email][REDACTED:api-key]"},
		{"alice@example.com" + gh + "bob@corp.com", "[REDACTED:email]ghp[REDACTED:email]"},
		// token 黏著 token:前一個不能吃掉後一個的 ghp,露出剩下的部分
		{gh + gh + " z", "[REDACTED:api-key] z"},
		{"x_" + gh + "gho_" + strings.Repeat("aB3d", 9) + gh, "x_[REDACTED:api-key]"},
		{"alice@example." + gh + " z", "alice@example.[REDACTED:api-key] z"},
		{"alice@example.com" + gh + "_old", "[REDACTED:email][REDACTED:api-key]_old"},
		// 兩個 email 只隔一個底線:底線不能被前一個吃掉,否則後一個沒有起點
		{"alice@example.com_bob@corp.com", "[REDACTED:email][REDACTED:email]"},
		{"_alice@example.com", "[REDACTED:email]"},
		{"HTTP_AUTHORIZATION: Bearer abcdefgh", "HTTP_AUTHORIZATION: [REDACTED:auth-header]"},
		{"x_Proxy-Authorization: Basic abcdefgh", "x_Proxy-Authorization: [REDACTED:auth-header]"},
		// 放寬的規則不能搶在原本的規則前面,把它們要整段遮的內容切半
		{"HTTP_AUTHORIZATION: foo Authorization: sensitive-value", "HTTP_AUTHORIZATION: [REDACTED:auth-header]"},
		{"alice" + gh + "@example.com", "[REDACTED:email]"},
		{"alice" + aws + "@example.com", "[REDACTED:email]"},
		{"AIza" + strings.Repeat("x", 10) + "_sk-" + strings.Repeat("a", 21), "[REDACTED:gemini-key]"},
		// 標頭值裡的 token 先被別條遮掉,標頭照樣整段遮
		{"HTTP_AUTHORIZATION: Bearer " + gh, "HTTP_AUTHORIZATION: [REDACTED:auth-header]"},
		// 第二個 email 的帳號只有標點
		{"alice@example.com-@internal.corp.com", "[REDACTED:email][REDACTED:email]"},
		{"--@example.com", "--@example.com"},
		{" --a@example.com", " --[REDACTED:email]"},
		// JSON:鍵有引號時只遮字串值,true 照留(換掉就不是合法 JSON)
		{`{"http_authorization":"Bearer abcdefgh"}`, `{"http_authorization":"[REDACTED:auth-header]"}`},
		{`{"a":"HTTP_AUTHORIZATION: ","z":true}`, `{"a":"HTTP_AUTHORIZATION: ","z":true}`}, // 值是空的:收尾引號不是值的開頭
		{`HTTP_AUTHORIZATION: "Bearer abcdefgh"`, `HTTP_AUTHORIZATION: "[REDACTED:auth-header]`},
		// 工具輸出裡包著 JSON 或設定檔:序列化後引號變成 \"
		{`HTTP_AUTHORIZATION: \"Bearer abcdefgh\"`, `HTTP_AUTHORIZATION: \"[REDACTED:auth-header]`},
		{`{\"Authorization\": \"Bearer abcdefgh\"}`, `{\"Authorization\": \"[REDACTED:auth-header]`},
		{`Proxy-Authorization: \"Basic abcdefgh\"`, `Proxy-Authorization: \"[REDACTED:auth-header]`},
		// YAML:鍵有引號、值沒有
		{`'http_authorization': Bearer abcdefgh`, `'http_authorization': [REDACTED:auth-header]`},
		{`"HTTP_AUTHORIZATION": s3cr3tvalue`, `"HTTP_AUTHORIZATION": [REDACTED:auth-header]`},
		{`"HTTP_AUTHORIZATION": ` + gh, `"HTTP_AUTHORIZATION": [REDACTED:auth-header]`},
		{`{"last_authorization":1734312345,"ok":true}`, `{"last_authorization":1734312345,"ok":true}`},
		{`{"max_authorization":-123456.78e10}`, `{"max_authorization":-123456.78e10}`},
		{`{"x_authorization":[123456]}`, `{"x_authorization":[123456]}`},
		{`{"x_authorization":[ 1 ]}`, `{"x_authorization":[ 1 ]}`},
		{`{"x_authorization":{ }}`, `{"x_authorization":{ }}`},
		{`"x_authorization": 1x@` + aws, `"x_authorization": [REDACTED:auth-header]`},
		{`"x_authorization": 0a1b2c3d4e5f`, `"x_authorization": [REDACTED:auth-header]`},
		{`\"Authorization\": Bearer abcdefgh`, `\"Authorization\": [REDACTED:auth-header]`},
		{`\"Proxy-Authorization\": Basic abcdefgh`, `\"Proxy-Authorization\": [REDACTED:auth-header]`},
		{`\"Authorization\": 'Bearer abcdefgh'`, `\"Authorization\": '[REDACTED:auth-header]`},
		{`{\"authorization\":true,\"n\":1}`, `{\"authorization\":[REDACTED:auth-header]`},
		// 同一行有第二個標頭:連同它的值一起遮
		{"HTTP_AUTHORIZATION: foo HTTP_AUTHORIZATION: sensitive-value", "HTTP_AUTHORIZATION: [REDACTED:auth-header]"},
		{`HTTP_AUTHORIZATION: foo HTTP_AUTHORIZATION: "sensitive-value"`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{`HTTP_AUTHORIZATION: HTTP_AUTHORIZATION: "sensitive-value"`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{"HTTP_AUTHORIZATION: AWS4-HMAC-SHA256 Credential=a/b, SignedHeaders=host, Signature=abc\nHost: x", "HTTP_AUTHORIZATION: [REDACTED:auth-header]\nHost: x"},
		// 短值照樣遮,只有合法 JSON 裡的常值與數字例外
		{"'http_authorization': t0k3n", "'http_authorization': [REDACTED:auth-header]"},
		{`\"Authorization\": t0k3n`, `\"Authorization\": [REDACTED:auth-header]`},
		{"'http_authorization': truex", "'http_authorization': [REDACTED:auth-header]"},
		{"'http_authorization': true\nx: 1", "'http_authorization': [REDACTED:auth-header]\nx: 1"},
		// 以連字號結尾
		// JSON 裡換行後面的機密(\n 的 n 不是前一個字)
		{`{"a":"x\n` + sk + `"}`, `{"a":"x\n[REDACTED:api-key]"}`},
		{`{"a":"x\t` + proj + `"}`, `{"a":"x\t[REDACTED:api-key]"}`},
		{`{"a":"\u003c` + sk + `\u003e"}`, `{"a":"\u003c[REDACTED:api-key]\u003e"}`},
		{`{"a":"x\n` + gh + `\n` + aws + `"}`, `{"a":"x\n[REDACTED:api-key]\n[REDACTED:api-key]"}`},
		{"my_sk-" + strings.Repeat("a", 15) + "-", "my_[REDACTED:api-key]"},
		{"my_sk-" + strings.Repeat("a", 20) + "-", "my_[REDACTED:api-key]"},
		// email 前面的 JSON 跳脫不能吃掉,否則整份 JSON 解析不了
		{`{"a":"x\nbob@corp.com_bak"}`, `{"a":"x\n[REDACTED:email]_bak"}`},
		{`{"a":"\u003cbob@corp.com\u003e"}`, `{"a":"\u003c[REDACTED:email]\u003e"}`},
		{`{"a":"C:\\nbob@corp.com"}`, `{"a":"C:\\[REDACTED:email]"}`},
		// 不是 JSON 時,反斜線後面的字母是帳號,不是跳脫
		{`user CORP\bob@corp.com failed`, `user CORP\[REDACTED:email] failed`},
		{`user CORP\b@corp.com failed`, `user CORP\[REDACTED:email] failed`},
		{`C:\u003c@corp.com`, `C:\[REDACTED:email]`},
		{`CORP\bob\u0061@corp.com`, `CORP\[REDACTED:email]`},
		// JSONL 夾著純文字:每一行各自判斷
		{"CORP\\bob@corp.com\n" + `{"a":"x\nbob@corp.com"}` + "\nCORP\\n@corp.com", "CORP\\[REDACTED:email]\n" + `{"a":"x\n[REDACTED:email]"}` + "\nCORP\\[REDACTED:email]"},
		// 帳號的字寫成 \u 跳脫也是帳號,連跳脫一起遮
		{`{"a":"\u0061@example.com"}`, `{"a":"[REDACTED:email]"}`},
		{`{"a":"bob\u0061@example.com"}`, `{"a":"[REDACTED:email]"}`},
		{`{"a":"\u0062\u006Fb@example.com"}`, `{"a":"[REDACTED:email]"}`},
		{`{"a":"x\n\u002b\u005f1@example.com"}`, `{"a":"x\n[REDACTED:email]"}`},
		{`{"a":"\u003c\u0061@example.com\u003e"}`, `{"a":"\u003c[REDACTED:email]\u003e"}`},
		{`{"a":"C:\\u0061@example.com"}`, `{"a":"C:\\[REDACTED:email]"}`},
		{`{"a":"\u003c@example.com"}`, `{"a":"\u003c@example.com"}`},
		// Python 的 decorator 不是 email
		{`{"src":"import functools\n@functools.lru_cache\ndef f(): pass"}`, `{"src":"import functools\n@functools.lru_cache\ndef f(): pass"}`},
		{`{"src":"\n@torch.no_grad()"}`, `{"src":"\n@torch.no_grad()"}`},
		// 值裡有 JSON 跳脫
		{`{"a":"HTTP_AUTHORIZATION: Bearer\ts3cr3tvalue"}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]"}`},
		{`{"a":"HTTP_AUTHORIZATION: Bearer ab\u0026cd\/ef\nHost: x"}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]\nHost: x"}`},
		// 參數的值有引號
		{`HTTP_AUTHORIZATION: Token token="abcdef"`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{`HTTP_AUTHORIZATION: Digest username="bob", uri="/a b",response="deadbeef"`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{`{"a":"HTTP_AUTHORIZATION: Digest username=\"bob\", response=\"deadbeef\"","z":1}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]","z":1}`},
		{`HTTP_AUTHORIZATION: OAuth realm="", oauth_token="s3cr3t", sig=''`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{`{"a":"HTTP_AUTHORIZATION: OAuth realm=\"\", oauth_token=\"s3cr3t\""}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]"}`},
		{`HTTP_AUTHORIZATION: Digest realm="Bob's", response="s3cr3t"`, `HTTP_AUTHORIZATION: [REDACTED:auth-header]`},
		{`{"a":"HTTP_AUTHORIZATION: Digest username=\"CORP\\bob\", response=\"s3cr3t\"","z":1}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]","z":1}`},
		{`{"a":"HTTP_AUTHORIZATION: ab\\","z":1}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]","z":1}`},
		{`{"a":"HTTP_AUTHORIZATION:\tBearer s3cr3t"}`, `{"a":"HTTP_AUTHORIZATION:\t[REDACTED:auth-header]"}`},
		{`"{\n\t\"Authorization\":\t\"Bearer s3cr3t\"\n}"`, `"{\n\t\"Authorization\":\t\"[REDACTED:auth-header]\n}"`},
		{`"{\n\t\"x_authorization\":\ttrue\n}"`, `"{\n\t\"x_authorization\":\t[REDACTED:auth-header]\n}"`},
		{`{"a":"HTTP_AUTHORIZATION: Token token='abc' x=","z":"y"}`, `{"a":"HTTP_AUTHORIZATION: [REDACTED:auth-header]","z":"y"}`},
		{`{"x_authorization": null }`, `{"x_authorization": null }`},
		{`{"x_authorization":false}`, `{"x_authorization":false}`},
		{`{"m":"\"http_authorization\":","ok":true}`, `{"m":"\"http_authorization\":","ok":true}`},
		{`{"m":"'http_authorization':","ok":true}`, `{"m":"'http_authorization':","ok":true}`},
		{`{"requires_authorization":true,"z":"x"}`, `{"requires_authorization":true,"z":"x"}`},
	} {
		if out := redactRules(c.in); out != c.want {
			t.Errorf("Redact(%q) = %q,要 %q", c.in, out, c.want)
		}
	}
	// 一般文字不能跟著被遮
	for _, s := range []string{
		"task-management-system-overview-page", "disk-usage-report-for-production",
		"preauthorization: approved", "pkg@v1.beta1", "TABLE users (id, email_verified)",
	} {
		if out := redactRules(s); out != s {
			t.Errorf("誤遮:Redact(%q) = %q", s, out)
		}
	}
	// 設定的金鑰前面接底線:整把換掉,不留尾巴
	if out, _ := RedactWith("x_"+sk+" z", SecretReplacer([]string{sk})); out != "x_[REDACTED:api-key] z" {
		t.Errorf("金鑰外洩或留尾巴:%q", out)
	}
	// 設定的金鑰以底線結尾:底線是金鑰的一部分,不能被替代文字寫回來
	if out, _ := RedactWith("hunter2_"+sk, SecretReplacer([]string{"hunter2_"})); strings.Contains(out, "_") {
		t.Errorf("金鑰的底線外洩:%q", out)
	}
	// 一個標頭只算一筆
	if out, n := RedactCount("x_Proxy-Authorization: Basic abcdefgh then more", defaultRedactPatterns); out != "x_Proxy-Authorization: [REDACTED:auth-header]" || n != 1 {
		t.Errorf("重複遮蔽:%q,%d 筆", out, n)
	}
}

func TestRedactCount(t *testing.T) {
	t.Run("遮蔽私鑰、env 秘密、Anthropic key、JWT,並回傳筆數", func(t *testing.T) {
		src := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\nDB_PASSWORD=hunter2\nk=sk-ant-api03-AAAAAAAAAAAAAAAAAAAA\nt=eyJa.eyJb.sig"
		text, n := RedactCount(src, nil)
		if regexp.MustCompile(`hunter2|AAAAAAAA|abc\n|eyJa`).MatchString(text) {
			t.Fatal(text)
		}
		mustContain(t, text, "DB_PASSWORD=[REDACTED:env]")
		if n != 4 {
			t.Fatalf("count = %d", n)
		}
	})
	t.Run("一般文字不動:PATH=/usr/bin、email_verified 欄名", func(t *testing.T) {
		if _, n := RedactCount("PATH=/usr/bin\nemail_verified: true", nil); n != 0 {
			t.Fatalf("count = %d", n)
		}
	})
	t.Run("slack token", func(t *testing.T) {
		text, n := RedactCount("x=xoxb-1234567890-abcdef", nil)
		mustNotContain(t, text, "xoxb-")
		if n != 1 {
			t.Fatalf("count = %d", n)
		}
	})
	t.Run(`對 JSON.stringify 後的字串也有效(私鑰 \n 跳脫、env 值)`, func(t *testing.T) {
		b, _ := Stringify(map[string]string{
			"k": "-----BEGIN RSA PRIVATE KEY-----\nAAA\n-----END RSA PRIVATE KEY-----",
			"e": "DB_PASSWORD=hunter2",
		})
		text, _ := RedactCount(string(b), nil)
		if regexp.MustCompile(`AAA|hunter2`).MatchString(text) {
			t.Fatal(text)
		}
		if !json.Valid([]byte(text)) {
			t.Fatalf("不是合法 JSON:%s", text)
		}
	})
}

// within 斷言 f 在上限時間內跑完。
// -race 下絕對時間不可靠,直接略過;TestAdversarialLinearTime 的比值檢查在 -race 下涵蓋同樣的輸入形狀,
// 絕對上限由非 -race 執行涵蓋。
func within(t *testing.T, limit time.Duration, f func()) time.Duration {
	t.Helper()
	if raceEnabled {
		t.Skip("-race 下略過絕對時間斷言(非 race 執行與 TestAdversarialLinearTime 比值檢查涵蓋)")
	}
	t0 := time.Now()
	f()
	d := time.Since(t0)
	if d > limit {
		t.Fatalf("花了 %v,超過 %v", d, limit)
	}
	return d
}

// 是不是 JSON 要看原文:金鑰或前面的規則先把 JSON 遮壞時,\n 仍是換行。
func TestRedactEmailJSONByOriginal(t *testing.T) {
	key := func(k string) SecretRedactor { return SecretReplacer([]string{k}) }
	for _, c := range []struct {
		in   string
		key  string
		want string
		n    int
	}{
		{`{"t":12345,"d":"x\n@pytest.fixture\ny"}`, "12345", `{"t":[REDACTED],"d":"x\n@pytest.fixture\ny"}`, 0},
		{`{"t":12345,"d":"x\nbob@corp.com"}`, "12345", `{"t":[REDACTED],"d":"x\n[REDACTED:email]"}`, 1},
		{"a\n" + `{"t":12345,"d":"x\n@pytest.fixture"}`, "12345", "a\n" + `{"t":[REDACTED],"d":"x\n@pytest.fixture"}`, 0},
		{`{"env":"PASSWORD=","m":"x\n@functools.lru_cache"}`, "none", `{"env":"PASSWORD=[REDACTED:env]m":"x\n@functools.lru_cache"}`, 1},
		{`CORP\bob@corp.com 12345`, "12345", `CORP\[REDACTED:email] [REDACTED]`, 1},
	} {
		if got, n := RedactWith(c.in, key(c.key)); got != c.want || n != c.n {
			t.Errorf("RedactWith(%q) = %q, %d,要 %q, %d", c.in, got, n, c.want, c.n)
		}
	}
}

func TestRedactCountFixes(t *testing.T) {
	t.Run("env-secret 不是二次方", func(t *testing.T) {
		within(t, 200*time.Millisecond, func() { RedactCount(strings.Repeat("A", 100000), nil) })
	})
	t.Run("env-secret 雙引號值(原樣與 JSON 跳脫)", func(t *testing.T) {
		if got, _ := RedactCount(`API_KEY="abc123"`, nil); got != "API_KEY=[REDACTED:env]" {
			t.Fatal(got)
		}
		b, _ := Stringify(map[string]string{"e": `API_KEY="abc123" ok`})
		r, _ := RedactCount(string(b), nil)
		mustNotContain(t, r, "abc123")
		var j map[string]string
		if err := json.Unmarshal([]byte(r), &j); err != nil {
			t.Fatal(err)
		}
		mustContain(t, j["e"], "API_KEY=[REDACTED:env]")
	})
	t.Run("env-secret 值內含引號不外漏", func(t *testing.T) {
		if got, _ := RedactCount(`PW_SECRET=ab"cd`, nil); got != "PW_SECRET=[REDACTED:env]" {
			t.Fatal(got)
		}
	})
	t.Run("auth-header JSON 物件形式,後面的跳脫文字保留", func(t *testing.T) {
		// 鍵要依插入順序(headers 在前);Go map 會排序,用 struct 保持順序。
		b, _ := Stringify(struct {
			Headers map[string]string `json:"headers"`
			N       string            `json:"n"`
		}{map[string]string{"Authorization": "Bearer abcdef123"}, "x\nNext: y"})
		r, _ := RedactCount(string(b), nil)
		mustNotContain(t, r, "abcdef123")
		mustContain(t, r, "Next: y")
		var j struct{ Headers map[string]string }
		if err := json.Unmarshal([]byte(r), &j); err != nil {
			t.Fatal(err)
		}
		mustContain(t, j.Headers["Authorization"], "[REDACTED:auth-header]")
	})
	t.Run("截斷的私鑰(無 END)從 BEGIN 遮到尾", func(t *testing.T) {
		text, n := RedactCount("head -----BEGIN RSA PRIVATE KEY-----\nLEAKBODY\nmore", nil)
		mustNotContain(t, text, "LEAKBODY")
		if !strings.HasPrefix(text, "head ") || n != 1 {
			t.Fatalf("%q %d", text, n)
		}
	})
}

func TestEnvSecretBacktrackAndSingleQuote(t *testing.T) {
	for i, s := range []string{strings.Repeat("KEY", 40000), strings.Repeat("_KEY", 30000)} {
		t.Run("重複關鍵字不是二次方/"+string(rune('0'+i)), func(t *testing.T) {
			within(t, 200*time.Millisecond, func() { RedactCount(s, nil) })
		})
	}
	t.Run("單引號值含空白整段遮蔽", func(t *testing.T) {
		if got, _ := RedactCount("KEY='a b' rest", nil); got != "KEY=[REDACTED:env] rest" {
			t.Fatal(got)
		}
	})
}

func TestEnvSecretLongName(t *testing.T) {
	cases := [][2]string{
		{strings.Repeat("A", 65) + "KEY=secret", strings.Repeat("A", 65) + "KEY=[REDACTED:env]"},
		{"KEY" + strings.Repeat("A", 65) + "=secret", "KEY" + strings.Repeat("A", 65) + "=[REDACTED:env]"},
		{
			"AZURE_STORAGE_ACCOUNT_PRIMARY_REGION_BACKUP_REPLICATION_SERVICE_PRINCIPAL_CLIENT_SECRET=abc",
			"AZURE_STORAGE_ACCOUNT_PRIMARY_REGION_BACKUP_REPLICATION_SERVICE_PRINCIPAL_CLIENT_SECRET=[REDACTED:env]",
		},
	}
	for i, c := range cases {
		t.Run("長名稱仍遮蔽/"+string(rune('0'+i)), func(t *testing.T) {
			if got, _ := RedactCount(c[0], nil); got != c[1] {
				t.Fatal(got)
			}
		})
	}
	t.Run("超長名稱無 = 不是二次方", func(t *testing.T) {
		within(t, 200*time.Millisecond, func() { RedactCount(strings.Repeat("A", 200000)+"KEY", nil) })
	})
}

func TestJSONSecret(t *testing.T) {
	for _, c := range [][2]string{
		{`{"password":"hunter2","apiKey":"abc123","DB_PASSWORD":"x1"}`,
			`{"password":"[REDACTED:json-secret]","apiKey":"[REDACTED:json-secret]","DB_PASSWORD":"[REDACTED:json-secret]"}`},
		{`{"access_token": "t-1", "user":"amy"}`, `{"access_token": "[REDACTED:json-secret]", "user":"amy"}`},
		// 工具回字串、裡面又是 JSON:序列化後引號帶反斜線
		{`"{\"secret\":\"s3\",\"n\":1}"`, `"{\"secret\":\"[REDACTED:json-secret]\",\"n\":1}"`},
		// 只認結尾:用量、鍵盤這類鍵不遮
		{`{"max_tokens":"100","keyboard":"jis","tokenizer":"bpe"}`, `{"max_tokens":"100","keyboard":"jis","tokenizer":"bpe"}`},
	} {
		if got := Redact(c[0]); got != c[1] {
			t.Errorf("Redact(%s)\n got %s\nwant %s", c[0], got, c[1])
		}
	}
}

// 長的先比對、短的也遮、空字串略過;沒有金鑰時原樣。
func TestSecretReplacer(t *testing.T) {
	r := SecretReplacer([]string{"", "ab", "ab-long-secret"})
	if got := r.Replace("x ab-long-secret y ab z"); got != "x [REDACTED] y [REDACTED] z" {
		t.Fatal(got)
	}
	if got := SecretReplacer(nil).Replace("ab"); got != "ab" {
		t.Fatal(got)
	}
}

// 兩個金鑰部分重疊時,重疊的比對合併成一段,不會留下後一個金鑰的尾巴;相鄰的比對也併成一段。
func TestSecretReplacerOverlap(t *testing.T) {
	r := SecretReplacer([]string{"abcdefgh", "fghijklmn"})
	for in, want := range map[string]string{
		"abcdefghijklmn":      "[REDACTED]",
		"x abcdefghijklmn":    "x [REDACTED]",
		"abcdefghfghijklmn y": "[REDACTED] y",
		"abcdefgh fghijklmn":  "[REDACTED] [REDACTED]",
	} {
		if got := r.Replace(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := SecretReplacer([]string{"aa"}).Replace("baaab"); got != "b[REDACTED]b" {
		t.Error(got)
	}
}

// 值是 "<scheme> <token>"(例如 "Bearer sk-…")時,空白後的 token 也遮:對方只回顯 token 本身時才遮得到。
// token 少於 8 bytes 不另外登記(太短的片段會誤遮一般文字);完整的值不論長短都照遮。
func TestSecretReplacerBareToken(t *testing.T) {
	r := SecretReplacer([]string{"Bearer sk-abc123456789", "Token 12345678", "Basic 1234567", "xy"})
	for in, want := range map[string]string{
		"invalid key sk-abc123456789":       "invalid key [REDACTED]",
		"h: Bearer sk-abc123456789":         "h: [REDACTED]",
		"t=12345678":                        "t=[REDACTED]",
		"short 1234567 kept; Basic 1234567": "short 1234567 kept; [REDACTED]",
		"xy":                                "[REDACTED]",
	} {
		if got := r.Replace(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// 金鑰與規則都依原文判斷:金鑰是鍵名的一段(pass 在 password 裡、KEY 在 API_KEY 裡)時,先換金鑰會切壞鍵名、
// 依鍵名的規則就漏掉值。整段都是金鑰的匹配交給金鑰遮蔽(slack token 不留尾巴),不算命中;沒有金鑰時跟 RedactCount 相同。
func TestRedactWith(t *testing.T) {
	for _, c := range []struct {
		key, in, want string
		n             int
	}{
		{"pass", `{"password":"hunter2-xyz"}`, `{"[REDACTED]word":"[REDACTED:json-secret]"}`, 1},
		{"KEY", `API_KEY=hunter2-xyz-abc`, `API_[REDACTED]=[REDACTED:env]`, 1},
		{"xyz-abc", `API_KEY=hunter2-xyz-abc rest`, `API_KEY=[REDACTED:env] rest`, 1},
		{"Bear", `Authorization: Bearer abcdefghijklmnop`, `[REDACTED:auth-line]`, 2},
		{"xoxb-1234567890abc.tailpart", `bad status: xoxb-1234567890abc.tailpart`, `bad status: [REDACTED]`, 0},
		{"absent-key", `API_KEY=hunter2-xyz-abc`, `API_KEY=[REDACTED:env]`, 1},
		{"pass", `pass pass`, `[REDACTED] [REDACTED]`, 0},
		// 金鑰含規則的停止字元:規則在原文上停在金鑰中間,金鑰後面的值靠「金鑰先換掉」那次遮到
		{"Bearer tok12345678", `X_TOKEN=Bearer tok12345678-extra`, `X_TOKEN=[REDACTED:env][REDACTED]`, 1},
		{`ab\"cd`, `{"token":"ab\"cd-SECRETTAIL"}`, `{"token":"[REDACTED:json-secret][REDACTED]"}`, 1},
		{"ab:cd", `postgres://admin:xx-ab:cdTAIL@db.host`, `postgres://[REDACTED][REDACTED:email]`, 1},
	} {
		got, n := RedactWith(c.in, SecretReplacer([]string{c.key}))
		if got != c.want || n != c.n {
			t.Errorf("%q/%q: got %q n=%d, want %q n=%d", c.key, c.in, got, n, c.want, c.n)
		}
	}
	for _, in := range []string{`{"password":"hunter2-xyz"}`, "token sk-ant-api03-AAAAAAAAAAAAAAAAAAAA", "plain"} {
		got, n := RedactWith(in, SecretReplacer(nil))
		want, wn := RedactCount(in, nil)
		if got != want || n != wn {
			t.Errorf("%q: got %q %d, want %q %d", in, got, n, want, wn)
		}
	}
}

// 金鑰先換掉後規則才遮到的內容也要算命中,才會寫稽核;原文上已命中時不重複算。
func TestRedactWithKeyFirstCount(t *testing.T) {
	for _, c := range []struct {
		key, in, want string
		n             int
	}{
		// 帳號含 @:原文上連線字串規則對不上,帳號換掉後密碼才遮得到
		{"svc@acct", `redis://svc@acct:hunter2xyz@cache:6379`, `redis://[REDACTED]cache:6379`, 1},
		{"svc@acct", `a redis://svc@acct:pw1@c b redis://svc@acct:pw2@d`, `a redis://[REDACTED]c b redis://[REDACTED]d`, 2},
		{"Bearer tok12345678", `X_TOKEN=Bearer tok12345678-extra`, `X_TOKEN=[REDACTED:env][REDACTED]`, 1},
		{"pass", `pass pass`, `[REDACTED] [REDACTED]`, 0},
	} {
		got, n := RedactWith(c.in, SecretReplacer([]string{c.key}))
		if got != c.want || n != c.n {
			t.Errorf("%q/%q: got %q n=%d, want %q n=%d", c.key, c.in, got, n, c.want, c.n)
		}
	}
}

// Go %q 跳脫的形式:完整值與 token 各自依原值判斷(token 先依原值切出、去頭尾空白、量長度),再各加跳脫形式。
// 空白後接 tab 的 token、跳脫後才滿 8 bytes 的短 token 都依原值處理。
func TestSecretReplacerGoQuoted(t *testing.T) {
	q := func(s string) string { s = strconv.Quote(s); return s[1 : len(s)-1] }
	r := SecretReplacerWithForm([]string{"Bearer \tse\"cret12345", "Bearer ab\"defg"}, GoQuoted)
	for in, want := range map[string]string{
		"x " + q("se\"cret12345"):          "x [REDACTED]",
		"x se\"cret12345":                  "x [REDACTED]",
		"x " + q("Bearer \tse\"cret12345"): "x [REDACTED]",
		"x " + q("ab\"defg"):               "x " + q("ab\"defg"), // 原 token 7 bytes,不另外比對
		"x ab\"defg":                       "x ab\"defg",
	} {
		if got := r.Replace(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
