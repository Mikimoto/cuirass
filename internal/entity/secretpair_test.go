//go:build test

package entity

import (
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

const spMark = "[REDACTED:secret]"

func TestRedactSecretPair(t *testing.T) {
	// 每筆的 § 是要遮的值
	for _, c := range []struct{ in, secret string }{
		{"client_secret: §", "abc123secretvalue"},
		{"clientSecret: '§',", "abc123secretvalue"},
		{"api_key: §", "9cbaf023786cd7"},
		{"api-key = \"§\"", "9cbaf023786cd7"},
		{"apiKey := `§`", "9cbaf023786cd7"},
		{"API key: §", "9cbaf023786cd7"},
		{"**API Key**: `§`", "9cbaf023786cd7"},
		{"token = \"§\"", "s3cr3t-t0k3n"},
		{"token: §", "s3cr3t-t0k3n"},
		{"token：§", "s3cr3t-t0k3n"},
		{"'access_token' => '§'", "s3cr3t-t0k3n"},
		{"config[\"token\"] = \"§\"", "s3cr3t-t0k3n"},
		{"{'user': 'bob', 'token': '§'}", "s3cr3t-t0k3n"},
		{"{user: bob, token: §}", "s3cr3t-t0k3n"},
		{"connect(token=§, user=bob)", "s3cr3t-t0k3n"},
		{"SecretAccessKey: \"§\"", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
		{"aws_secret_access_key = §", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
		{"private_key: §", "017eecc07ab4b329068fba65e56a1f88"},
		{"encryptionKey := \"§\"", "AAryxNglNkXQY0Wa+h9+7BLSFMhCzPo22MtXUWjOBbI="},
		{"AccountKey=§;EndpointSuffix=core", "AAryxNglNkXQY0Wa+h9+7BLSFMhCzPo22MtXUWjOBbI="},
		{"https://h/cb?access_token=§&state=x", "012345abcde6789fgh"},
		{"token: \"Bearer §\"", "012345abcde6789fgh"},
		{"if token == \"§\":", "s3cr3t-t0k3n"},
		{"if (token !== '§')", "s3cr3t-t0k3n"},
		{"token: str = \"§\"", "s3cr3t-t0k3n"},
		{"token: str | None = '§'", "s3cr3t-t0k3n"},
		{"const apiKey: string = '§';", "s3cr3t-t0k3n"},
		{"var apiKey string = \"§\"", "s3cr3t-t0k3n"},
		{"token = b\"§\"", "s3cr3t-t0k3n"},
		{"mytool --token § --user bob", "s3cr3t-t0k3n"},
		{"mytool --api-key=§", "s3cr3t-t0k3n"},
		{"mytool --client-secret '§' x", "s3cr3t-t0k3n"},
		{"<p>Token: §</p>", "s3cr3tt0k3n"},
		{"token: §.", "s3cr3tt0k3n"},
		{"token: \"§", "s3cr3tt0k3n"},
		{"token: §\r\nuser: bob", "s3cr3tt0k3n"},
		{"client_secret: \"§\"", "aB3(x9Kz)!q,z"},
		{"token: §", "/9j4AAQSkZJRgABAQ"},
		// secret 後面接 key 是同一個鍵名
		{"secret_key = \"§\"", "abc123def456"},
		{"secretKey: §", "abc123def456"},
		{"stripe_secret_key: §", "made-up-51Habc123def456"},
		{"Secret Key: §", "abc123def456"},
		{"SECRET_KEY: §", "abc123def456"},
		{"minio login --secret-key §", "abc123def456"},
		// base64 可以用 + 開頭
		{"aws_secret_access_key = \"§\"", "+JalrXUtnFEMI7K7MDENG/bPxRfiCYzEXAMPLE1"},
		{"encryption_key: '§'", "+8Zq1abcd="},
		{"client_secret: \"§\"", "+A1b2C3d4E5f6G7h"},
		{"client_secret: \"§\"", "+Ab1Cd2Ef3G+"},
		{"x = \"y\"\nclient_secret: '§' # x", "+Ab1Cd2Ef3G+"},
		{"don't\nf(\"a\", client_secret=\"§\")", "+Ab1Cd2Ef3G+"},
		// 連續指定
		{"api_key = token = \"§\"", "abc12345"},
		{"self.token = token = '§'", "abc12345"},
		{"token=api_key=\"§\"", "abc12345"},
		{"secret: token: §", "abc12345"},
		{"API key：§，請勿外流", "abc123def456"},
		{"API key：§。", "abc123def456"},
		// 旗標的值剛好以 key 開頭,不是鍵名 secret key
		{"mytool --secret § x", "key-abc123def456"},
		{"mytool --client-secret §", "key-abc123def456"},
		{"mytool --secret  § x", "abc123def456"},
		{"mytool --client-secret \t§", "abc123def456"},
		{"mytool --secret  §", "key-abc123def456"},
		{"token: §", "abcdef0123456789abcdef0123456789.abc123"},
		{"aws_secret_access_key = \"§\"", "+Aa1bcdefghijklmnopqrstuvwxyzABCDEFGHIJ23"},
		{"warn:auth:token: §", "abc123def456"},
		// 不是 ARN、有帳密的網址
		{"warn:auth:token=§", "abc123def456"},
		{"arn:aws:iam::123456789012:token=§", "abc123def456"},
		{"secret: §", "redis://:s3cr3tpw1@host"},
		{"token: \"§\"", "https://abc123def456@host/x"},
		{"vault_token: §", "s.iyNUhq8Ov4hIAx6snw5mB2nL"},
		{"char token[33] = \"§\";", "abc123def456"},
		{"api_key ?= §", "abc123def456"},
	} {
		in, want := strings.Replace(c.in, "§", c.secret, 1), strings.Replace(c.in, "§", spMark, 1)
		if got, n := RedactCount(in, nil); got != want || n != 1 {
			t.Errorf("%q:\n  得到 %q(%d 筆)\n  預期 %q", in, got, n, want)
		}
		b, _ := Stringify(map[string]string{"out": in})
		got, n := RedactCount(string(b), nil)
		var m map[string]string
		if err := json.Unmarshal([]byte(got), &m); err != nil || m["out"] != want || n != 1 {
			t.Errorf("JSON %s:\n  得到 %s(%d 筆,%v)\n  預期 %q", b, got, n, err, want)
		}
	}
}

func TestRedactSecretPairKeeps(t *testing.T) {
	for _, in := range []string{
		"token", "max_tokens: 128000", "token_count = 12345678", "tokenizer: cl100k_base", "token: 12345678", "token: 1.25e10", "secret_id: abc12345x",
		"key: abc12345x", "public_key: abc12345x", "primary_key = id12345678", "monkey: abc12345x", "sort-key: abc12345x",
		"token = lexer.next()", "token := p.peek2()", "token = parse_v2_token(x1)", "tok := tokens1[i]", "token = tokens2024[0]", "token: Map1Generic<String>", "token = nextToken", "token: str = None",
		"token = oa.v1User.BearerToken", "PrivateKey: &testRSA2048PrivateKey,", "api_key = settings.API_KEY", "PrivateKey = ed25519.PrivateKey", "token = $TOKEN_V2", "token: ${TOKEN_V2_X}", `token = "${TOKEN_V2_X}"`, `f"token={token_v2_x}"`, `"token: %s"`, "token: {{ .Values.token1 }}", "api_key: <your-api-key-1>", "token：請到設定頁第3頁拿APIkey",
		"token_url: https://h/v1/token", "token: https://h/v1/token2", "token: /var/run/secrets/token1", "secret: ./secrets/file1.txt", "secret: arn:aws:secretsmanager:us-east-1:123456789012:secret:x", "secret: projects/p1/secrets/s1/versions/2",
		"secret: arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-a1b2C3", `secret_arn = "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-a1b2C3"`, "name\tarn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-a1b2C3\tx", "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-a1b2C3\narn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-a1b2C3", "Resource: arn:aws:secretsmanager:*:*:secret:prod/db1-abc", "Resource: \"arn:aws:secretsmanager:us-east-1:<account-id>:secret:prod/db-a1b2C3\"", "arn:${AWS::Partition}:secretsmanager:${AWS::Region}:${AWS::AccountId}:secret:app1/db-*",
		"private_key: certs/server1.pem", "signing_key: \"config/keys/2024.pem\"", "token: /v1/auth/token1", "secret: s3://bucket1/key", "secret: \"op://vault/item1/field\"",
		"secretKey: Uint8Array", "secretKey: Uint8Array;", "add_encryption_key = 0xc0506617", "token: \"0x06000001\"", `print("token: "+token1234x)`, `f("token: "+token1234x+"y")`, `f("token:"+token1234,"x")`, `f("token: "+token1234x+" y")`, `f("token: "+token1234x+"\n")`, "a = 1\nf('token: '+token1234x+'')", "token = api_key = nextToken", "secret: token: 12345678",
		`token = "the next token after 2 lines"`, `token: "OAuth2.0 token"`, `raise ValueError("bad token: ", token1234x)`, "if token == token12345x:", "token!=expected1", "if token!==expected1 {", `x = "token: "+token1234x`, "if token == nil {", "use --token to log in", "--token string   login token v12345678", "API_TOKEN_FILE: /run/x", "a token12345 b", "token ab123456",
	} {
		if got, n := RedactCount(in, nil); got != in || n != 0 {
			t.Errorf("%q 被改成 %q(%d 筆)", in, got, n)
		}
		b, _ := Stringify(map[string]string{"out": in})
		if got := Redact(string(b)); got != string(b) {
			t.Errorf("JSON %s 被改成 %s", b, got)
		}
	}
	// 別的規則遮過的值不再換
	in := `API_KEY=x {"token":"y"} token: ghp_` + strings.Repeat("a", 36) + " db_password: abc12345"
	if got, n := RedactCount(in, nil); got != `API_KEY=[REDACTED:env] {"token":"[REDACTED:json-secret]"} token: [REDACTED:api-key] db_password: `+pwMark || n != 4 {
		t.Errorf("%q(%d 筆)", got, n)
	}
}

func TestRedactSecretPairStructure(t *testing.T) {
	for _, c := range [][2]string{
		// JSON 字串以鍵名結尾:不能吃掉後面的結構
		{`["token:",1234e56789,"b"]`, `["token:",1234e56789,"b"]`},
		{`{"token:":1234e56789}`, `{"token:":1234e56789}`},
		{`{"token":1234e56789}`, `{"token":1234e56789}`},
		{`{"a":"token: ","b1234567":"c"}`, `{"a":"token: ","b1234567":"c"}`},
		{`{"a":"token: abc12345\nuser: \"bob\""}`, `{"a":"token: ` + spMark + `\nuser: \"bob\""}`},
		{"log\n" + `{"a":"--token abc12345"}` + "\ntoken: abc12345", "log\n" + `{"a":"--token ` + spMark + `"}` + "\ntoken: " + spMark},
		{"token=abc12345 token=abc12345", "token=" + spMark + " token=" + spMark},
		{"token: abc12345-ghp_" + strings.Repeat("a", 36) + "-def12345 x", "token: " + spMark + " x"},
		{"token: ghp_" + strings.Repeat("a", 36) + "-def12345", "token: " + spMark},
		// 數字只在別的規則遮掉的那一段
		{"token: prefix-ghp_a1" + strings.Repeat("a", 34) + "-suffix x", "token: " + spMark + " x"},
		{"token: ghp_a1" + strings.Repeat("a", 34) + ". x", "token: [REDACTED:api-key]. x"},
		{"token=https://h/?token=abc12345", "token=https://h/?token=" + spMark},
		{`token: "api_key=abc12345 x"`, `token: "api_key=` + spMark + ` x"`},
	} {
		if got := Redact(c[0]); got != c[1] {
			t.Errorf("%s:\n  得到 %s\n  預期 %s", c[0], got, c[1])
		}
	}
	if got, _ := RedactWith("token: abc-cfgkey-def12345", SecretReplacer([]string{"cfgkey"})); strings.Contains(got, "abc") || strings.Contains(got, "def") {
		t.Errorf("留下 %q", got)
	}
}

// 隨機拼湊:只會比其他規則多遮、合法 JSON 仍合法。
func TestRedactSecretPairRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	parts := []string{"token", "SECRET", "api_key", "--token", "password", ": ", ":", "=", " = ", "==", "=>", " ", "\n", `"`, "'", "`", `\`, `\"`, `\\`, `\n`, `\u0061`, ",", ")", "]", "}", "{", "[", "(", "<", "$", "%s", "str", "a", "x9", "abc12345", "1e10", "12345678", "Bearer ", "中", "\u3000", "\xff", "a@corp.com", "[REDACTED]", "KEY=", "u://a:b@c", "https://"}
	old := DefaultRedactPatterns()
	old = old[:len(old)-1]
	for range 50_000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		s := b.String()
		switch r.IntN(3) {
		case 0:
			j, _ := Stringify(map[string]any{"a": s, "b": []any{s, 1234e56}, s: 12345678e30})
			s = string(j)
		case 1:
			j, _ := Stringify([]any{s, 1.5e300})
			s = "x\n" + string(j) + "\n" + s
		}
		before, _ := RedactCount(s, old)
		out := Redact(s)
		if json.Valid([]byte(before)) && !json.Valid([]byte(out)) {
			t.Fatalf("JSON 壞掉:%q\n規則前 %q\n規則後 %q", s, before, out)
		}
		rest := strings.ReplaceAll(before, spMark, "")
		for _, c := range []byte(strings.ReplaceAll(out, spMark, "")) {
			i := strings.IndexByte(rest, c)
			if i < 0 {
				t.Fatalf("露出更多:%q\n規則前 %q\n規則後 %q", s, before, out)
			}
			rest = rest[i+1:]
		}
	}
}

func TestRedactSecretPairLinear(t *testing.T) {
	const size = 400_000
	rule := DefaultRedactPatterns()
	rule = rule[len(rule)-1:] // 只量這條,其他規則有自己的測試
	for _, unit := range []string{"token", "token ", "token=", "token:", "token: ", "token==", "token=\"", "token=\"a", "token: 'a", "--token ", "--token", "token=https://", "token=/ab/", "token=a.", "token=a(", "token=a<", "token: str=", "token: str ", "token=\\", "token=\\\"", "token=Bearer ", "token=\"Bearer", "token=x[REDACTED", "token=x[REDACTED:api-key]", "token=\"+a+\"", "token=api_key", "token=api_key=", "token = api_key = ", "token = ", "token: token ", "token=${", "token=\"{", "token=1", "token\"", "token string ", "api ", "-", " ", "{", "<a", "."} {
		body := "token: " + strings.Repeat(unit, size/len(unit))
		b, _ := json.Marshal(body)
		for _, s := range []string{body, string(b), `token="` + body[7:]} {
			start := time.Now()
			RedactCount(s, rule)
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%q × %d 花了 %v", unit, size/len(unit), d)
			}
		}
	}
}
