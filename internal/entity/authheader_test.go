//go:build test

package entity

import (
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

const authMark = "[REDACTED:auth-header]"

var authKeys = []string{"Authorization", "HTTP_AUTHORIZATION", "x_Proxy-Authorization"}

// redactRules 只跑規則,不含整行遮。
func redactRules(s string) string {
	out, _ := RedactCount(s, defaultRedactPatterns)
	return out
}

func TestRedactAuthHeader(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// 一般文字:遮到行尾,只留開頭的引號
		{"KEY: Bearer s3cr3t\nHost: x", "KEY: " + authMark + "\nHost: x"},
		{"KEY: Bearer s3cr3t\r\nHost: x", "KEY: " + authMark + "\r\nHost: x"},
		{`curl -H "KEY: Bearer s3cr3t" https://example.com`, `curl -H "KEY: ` + authMark},
		{`KEY: "Bearer s3cr3t" x`, `KEY: "` + authMark},
		{`"KEY": 1234`, `"KEY": ` + authMark},
		{`missing "KEY:" header, got KEY: "s3cr3t"`, `missing "KEY:"` + authMark},
		// 值在後面幾行
		{"KEY:\nBearer s3cr3t\nx", "KEY:\n" + authMark + "\nx"},
		{"\"KEY\": [\n  \"s3cr3t\",\n  \"s3cr3t\"\n],\n\"z\": 1", "\"KEY\": " + authMark + "\n\"z\": 1"},
		// 合法 JSON:只遮標頭的字串,其他欄位不動
		{`{"KEY":"Bearer s3cr3t","z":1}`, `{"KEY":"` + authMark + `","z":1}`},
		{`{"KEY" : "a\"b\\","z":"w"}`, `{"KEY" : "` + authMark + `","z":"w"}`},
		{`{"KEY":["Bearer a", "Bearer b"],"z":["c"]}`, `{"KEY":["` + authMark + `", "` + authMark + `"],"z":["c"]}`},
		{`{"KEY":[null, 1, "s3cr3t"],"z":"c"}`, `{"KEY":[null, 1, "` + authMark + `"],"z":"c"}`},
		{`{"KEY":true,"z":"w"}`, `{"KEY":true,"z":"w"}`},
		{`{"KEY":{"type":"x"},"z":"w"}`, `{"KEY":{"type":"x"},"z":"w"}`},
		{"preauthorization:\n  {\"KEY\":\"s3cr3t\",\"n\":1}\n", "preauthorization:\n  {\"KEY\":\"" + authMark + "\",\"n\":1}\n"},
		{`{"KEY":["s3cr3t",{"KEY: s3cr3t":"s3cr3t"},"s3cr3t"]}`, `{"KEY":["` + authMark + `",{"KEY: ` + authMark + `":"` + authMark + `"},"` + authMark + `"]}`},
		// 鍵名是一整句、又以標頭的名字結尾
		{`{"invalid header 'KEY: Bearer s3cr3t': failed KEY": 3,"z":"w"}`, `{"invalid header 'KEY: ` + authMark + `": 3,"z":"w"}`},
		{`{"KEY: Bearer s3cr3t KEY":"s3cr3t"}`, `{"KEY: ` + authMark + `":"` + authMark + `"}`},
		{"start\n{\"KEY: s3cr3t /KEY\": 401}\nend", "start\n{\"KEY: " + authMark + "\": 401}\nend"},
		{`{"KEY":[{"KEY: s3cr3t":1}],"z":"w"}`, `{"KEY":[{"KEY: ` + authMark + `":1}],"z":"w"}`},
		{`{"KEY":[{"n":1,"a":"s3cr3t"}],"z":["w"]}`, `{"KEY":[{"n":1,"a":"` + authMark + `"}],"z":["w"]}`},
		{`{"KEY":"","z":"w"}`, `{"KEY":"","z":"w"}`},
		{`{"a":"KEY: ","z":"w"}`, `{"a":"KEY: ","z":"w"}`},
		{`["KEY","z"]`, `["KEY","z"]`},
		// JSON 字串裡的文字:遮到 \n 或字串結尾
		{`{"a":"GET /\nKEY: Bearer s3cr3t\r\nHost: x","z":1}`, `{"a":"GET /\nKEY: ` + authMark + `\r\nHost: x","z":1}`},
		{`{"a":"KEY: Digest username=\"CORP\\nancy\", response=\"s3cr3t\"","z":1}`, `{"a":"KEY: ` + authMark + `","z":1}`},
		{`{"a":"\u003cKEY:\ts3cr3t"}`, `{"a":"\u003cKEY:\t` + authMark + `"}`},
		{`{"a":"{\"KEY\":\"s3cr3t\",\"n\":1}","z":1}`, `{"a":"{\"KEY\":\"` + authMark + `","z":1}`},
		{`{"a":"{\n  \"KEY\": [\n    \"s3cr3t\",\n    \"s3cr3t\"\n  ],\n  \"z\": 1\n}"}`, `{"a":"{\n  \"KEY\": ` + authMark + `\n  \"z\": 1\n}"}`},
		// JSONL:每行各自是 JSON
		{`{"a":"KEY: s3cr3t","z":1}` + "\nx\n" + `{"KEY":"s3cr3t","z":2}`, `{"a":"KEY: ` + authMark + `","z":1}` + "\nx\n" + `{"KEY":"` + authMark + `","z":2}`},
		// 不是標頭
		{"KEY:", "KEY:"},
		{"KEY is required", "KEY is required"},
	} {
		for _, key := range authKeys {
			in, want := strings.ReplaceAll(c.in, "KEY", key), strings.ReplaceAll(c.want, "KEY", key)
			if out := redactRules(in); out != want {
				t.Errorf("Redact(%s)\n  = %s\n要 %s", in, out, want)
			}
		}
	}
	if out := redactRules("preauthorization: required"); out != "preauthorization: required" {
		t.Errorf("誤遮:%s", out)
	}
	// 整個值是設定的金鑰時標頭照樣算一筆,整行遮再算一筆
	if _, n := RedactWith("Authorization: tok-9f8e7d6c5b", SecretReplacer([]string{"tok-9f8e7d6c5b"})); n != 2 {
		t.Errorf("Count = %d,要 2", n)
	}
}

// 引號有歧義、同一行有好幾個標頭或別種機密:都不能露出來。
func TestRedactAuthHeaderAmbiguousQuotes(t *testing.T) {
	for _, c := range []string{
		`curl -H "Authorization: Basic dXNlcjE=" u -d '{"authorization": "Bearer s3cr3t"}'`,
		`curl -H "Authorization: Basic dXNlcjE=" -H "Proxy-Authorization: Basic s3cr3t"`,
		`msg="Proxy-Authorization: Basic dXNlcjE=" HTTP_AUTHORIZATION: Digest username="bob", uri="/x", response="s3cr3t"`,
		`curl -H "Authorization: Basic dXNlcjE=" -H 'Authorization: Digest username="bob", uri="/x", response="s3cr3t"'`,
		`{"a":"msg=\"Proxy-Authorization: Basic dXNlcjE=\" X_AUTHORIZATION: Signature keyId=\"k\",signature=\"s3cr3t\""}`,
		`HTTP_AUTHORIZATION: Digest username="dXNl", uri="/v1/authorization:check", response="s3cr3t"`,
		`{"a":"Authorization: Digest realm=\"authorization: x\", response=\"s3cr3t\""}`,
		`Authorization: Basic dXNlcjE, "authorization":["Bearer s3cr3t"]`,
		`curl -H "authorization: Basic dXNlcjE="{'Authorization': 'Signature keyId="k",signature="s3cr3t"'}`,
		`x msg="X_AUTHORIZATION: Digest username="dXNl", response="s3cr3t"" it's`,
		`curl "authorization: Token dXNlcjE=" X_AUTHORIZATION: Digest realm="authorization: x", uri="/x", response="s3cr3t"`,
		`curl -H "Authorization: Basic dXNlcjE="; X_AUTHORIZATION: Digest username="bob", uri="/v1/authorization:check", response="s3cr3t"`,
		`{"a":"msg=\"Authorization: Basic dXNlcjE=\"; X_AUTHORIZATION: Digest uri=\"/v1/authorization:check\", response=\"s3cr3t\""}`,
		`Authorization: Bearer dXNl msg="X_AUTHORIZATION: Digest username="bob", uri="/v1/authorization:check", response="s3cr3t""`,
		`x "Authorization: Basic dXNlcjE="\r\nHTTP_AUTHORIZATION: Signature keyId="k",signature="s3cr3t"`,
		`"Authorization: Basic dXNlcjE="\r\n"X_AUTHORIZATION: Digest username=\"bob\", realm=\"authorization: x\", response=\"s3cr3t\""`,
		`x {"raw":"Authorization: Token token=\"dXNl, "authorization":"s3cr3t"}`,
		`x {"raw":"Authorization: Basic dXNlcjE=","Proxy-Authorization":"Bearer s3cr3t"}`,
		`{"a":"x {\"raw\":\"Authorization: Basic dXNlcjE=\",\"authorization\":\"Bearer s3cr3t\"}"}`,
		// "Authorization:" 的收尾引號不是值的開頭
		`missing "KEY:" header, got KEY: "Bearer s3cr3t"`,
		`{"msg": "missing \"KEY:\" header, got KEY: \"Bearer s3cr3t\""}`,
		`curl -H "KEY:" -H KEY:"Bearer s3cr3t" https://h/`,
		`curl -H "KEY: " -H 'KEY: Digest username="bob", response="s3cr3t"' https://h/`,
		`curl -H "KEY:" KEY: Signature keyId="k",algorithm="x",signature="s3cr3t"`,
		"x \"KEY: Basic dXNlcjE=\"; {\"KEY\":\n\"Bearer s3cr3t\"}",
		"KEY: Digest a=\"b\" KEY:\n\"Bearer s3cr3t\"",
		// 參數裡的 \n 不是換行
		`KEY: Digest username="CORP\nancy", response="s3cr3t", uri="/v1/authorization:check"`,
		`KEY: Digest username="CORP\robert", uri="/v1/authorization:check", response="s3cr3t"`,
		`{"a":"KEY: Digest username=\"CORP\\nancy\", response=\"s3cr3t\", uri=\"/v1/authorization:check\""}`,
		// 引號裡是另一個標頭的鍵
		`KEY: "KEY": "Bearer s3cr3t"`,
		`KEY: "x KEY": s3cr3t`,
		// 陣列與字串前綴
		`KEY: ["Bearer s3cr3t", 'Bearer s3cr3t']`,
		`KEY: [b'Bearer s3cr3t']`,
		`map["KEY":["Bearer s3cr3t" "Bearer s3cr3t"] "z":["c"]]`,
		`http.Header{"KEY":[]string{"Bearer s3cr3t", "Bearer s3cr3t"}, "z":[]string{"c"}}`,
		`"KEY": ["Bearer s3cr3t", Bearer s3cr3t]`,
		`{b'KEY': b'Bearer s3cr3t', 'z': 1}`,
		`{"KEY": [rb"Bearer s3cr3t", f"s3cr3t"]}`,
		`{"a":"{\"KEY\": f\"Bearer s3cr3t\"}"}`,
		// 密碼裡的引號不能把連線字串切成兩半
		`KEY: Bearer abc dsn postgres://app:Qz's3cr3t@db:5432/prod`,
		`{"log":"KEY: Bearer abc https://svc:it's4s3cr3t@internal/api"}`,
		`KEY: Bearer abc upstream=https://svc:it"s3cr3t@internal/api`,
		"KEY:\n[\"Bearer s3cr3t\"]",
		`KEY="x" KEY: 's3cr3t`,
		// 值在下一行,那一行又有下一個鍵
		"KEY:\nBasic dXNlcjE= KEY:\nBearer s3cr3t\n",
		"error: missing KEY:\nheader; send KEY:\n  Bearer s3cr3t\n",
		"headers = {\"KEY\":\n    token, \"KEY\":\n    \"Bearer s3cr3t\"}\n",
		"h = {\"KEY\": [\n  \"Basic dXNl\"], \"KEY\":\n  \"Bearer s3cr3t\"}\n",
		"\"KEY\"\n  : \"Bearer s3cr3t\"\n",
		// 同一行的第二個標頭才是跨行陣列
		"const h = { KEY: \"Basic dXNl\", \"KEY\": [\n  \"Basic s3cr3t\",\n] };\n",
		"{ KEY: [\n  'Basic dXNl'\n], 'KEY': [\n  'Basic s3cr3t'\n] }\n",
		`{"log":"{\"KEY\": \"Basic dXNl\", \"KEY\": [\n  \"Basic s3cr3t\"\n]}"}`,
		// 標頭的陣列裡有巢狀的值
		`{"KEY":["Basic dXNl",{"x":1},"Bearer s3cr3t"]}`,
		`{"KEY":["Basic dXNl",["s3cr3t"],{"a":"s3cr3t"},"s3cr3t"]}`,
	} {
		for _, key := range authKeys {
			in := strings.ReplaceAll(c, "KEY", key)
			for _, out := range []string{redactRules(in), Redact(in)} {
				if strings.Contains(out, "s3cr3t") || strings.Contains(out, "dXNl") {
					t.Errorf("%s\n  = %s", in, out)
				}
				if json.Valid([]byte(in)) && !json.Valid([]byte(out)) {
					t.Errorf("JSON 壞掉:%s → %s", in, out)
				}
			}
		}
	}
}

// JSONL 夾著不是 JSON 的行:不能當掉,合法的那幾行遮完仍合法。上一行是空的標頭時除外,那一行會當成值。
func TestRedactAuthHeaderJSONL(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	parts := []string{`{"Authorization":1}`, `{"a":"Authorization: Bearer x"}`, `{"authorization":"x"}`, `"_authorization":true`, `Authorization: `, `{}`, `[1]`, `"`, `\`, `,`, ` `, `x`, "\n", "\n", "\n"}
	texts := []string{"{\"Authorization\":1}\n\"", "{\"Authorization\":1}\nx \"abc\\"}
	for range 50_000 {
		var b strings.Builder
		for range 1 + r.IntN(9) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		texts = append(texts, b.String())
	}
	for _, s := range texts {
		for _, red := range []string{redactRules(s), Redact(s)} {
			in, out := strings.Split(s, "\n"), strings.Split(red, "\n")
			if len(in) != len(out) {
				t.Fatalf("行數變了:%q → %q", s, out)
			}
			for i := range in {
				before := strings.TrimRight(strings.Join(in[:i], "\n"), " \n")
				if json.Valid([]byte(in[i])) && !json.Valid([]byte(out[i])) && !strings.HasSuffix(before, ":") {
					t.Fatalf("第 %d 行壞掉:%q → %q", i+1, s, out[i])
				}
			}
		}
	}
}

// 特製的文字不能讓遮蔽變成二次方。
func TestRedactAuthHeaderLinear(t *testing.T) {
	grow := func(n int) string { // 反斜線越來越多
		var b strings.Builder
		for k := 1; b.Len() < n; k++ {
			b.WriteString("Authorization:" + strings.Repeat(`\`, k) + `" `)
		}
		return b.String()
	}
	const size = 600_000
	texts := []string{grow(size), "authorization" + strings.Repeat(" ", size), "authorization: " + strings.Repeat(`\`, size)}
	for _, unit := range []string{"authorization: x\n", "authorization: [\n", "authorization: [ ", "authorization: [\n], ", "authorization:\n", "authorization:\nx ", "\"authorization\"\n", `authorization: `, `xauthorization: `, "xauthorization:\n", `"authorization":`, `"Authorization:" `, "{\"authorization\":\"a\"}\n", `authorization:\`, "authorization" + strings.Repeat(`\n`, 500)} {
		body := strings.Repeat(unit, size/len(unit))
		b, err := json.Marshal(map[string]string{"a": body})
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, body, string(b))
	}
	for _, s := range texts {
		start := time.Now()
		findAuth(s, func(int, int, int) {})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%q… %dKB 花了 %v", s[:40], len(s)/1000, d)
		}
	}
}

// 隨機組出標頭與外層格式,檢查兩件事:機密不會留在輸出裡;原本合法的 JSON 遮完仍合法,其他欄位還在。
func TestRedactAuthHeaderRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	const secret = "s3cr3t"
	// 引號裡的內容:跳脫後放進雙引號
	text := func() string {
		var b strings.Builder
		for range r.IntN(4) {
			b.WriteString(pick("a", "bob", " ", ",", ":", "=", "}", "]", "'", `"`, `\`, "/", "&", "中", "true", "1"))
		}
		return b.String()
	}
	dq := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	value := func() string {
		switch r.IntN(4) {
		case 0:
			return pick("Bearer ", "Basic ", "Token ", "", "Bearer\t") + secret
		case 1:
			return "AWS4-HMAC-SHA256 Credential=a/b, SignedHeaders=host;x-date, Signature=" + secret
		case 2:
			return "1234-" + secret
		}
		b := pick("Digest", "OAuth", "Token")
		for range 1 + r.IntN(3) {
			b += " " + pick("realm", "uri", "token") + "=" + dq(text()) + ","
		}
		return b + " response=" + dq(text()+secret+text())
	}
	js := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for range 40_000 {
		key, v := pick("Authorization", "authorization", "HTTP_AUTHORIZATION", "Proxy-Authorization", "x_authorization"), value()
		var in any // 最內層的文字,或 JSON 物件
		switch r.IntN(6) {
		case 0:
			in = "GET / HTTP/1.1\n" + key + ":" + pick(" ", "", "\t") + v + "\nHost: keep"
		case 1:
			in = map[string]any{key: v, "n": 1, "z": "keep"}
		case 2:
			in = map[string]any{key: []string{v, v}, "z": []string{"keep"}}
		case 3:
			in = `"` + key + `": ` + v + "\nz: keep"
		case 4:
			in = "curl -H " + dq(key+": "+v) + " https://x\nz: keep"
		case 5:
			in = `missing "` + key + `:" header, got ` + key + ": " + dq(v) + "\nz: keep"
		}
		s, isText := in.(string)
		if !isText {
			s = js(in)
		}
		wraps := r.IntN(3)
		layers := wraps // JSON 有幾層
		if !isText {
			layers++
		}
		for range wraps { // 工具結果會再包一到兩層
			s = js(map[string]any{"out": s, "ok": true})
			isText = false
		}
		out, full := redactRules(s), Redact(s)
		if strings.Contains(full, secret) || !isText && !json.Valid([]byte(full)) {
			t.Fatalf("整行遮:機密外洩或 JSON 壞掉:\n%s\n→ %s", s, full)
		}
		if strings.Contains(out, secret) || layers < 2 && !strings.Contains(out, "keep") { // JSON 包 JSON 時會遮到字串結尾
			t.Fatalf("機密外洩或遮過頭:\n%s\n→ %s", s, out)
		}
		if !isText && !json.Valid([]byte(out)) {
			t.Fatalf("JSON 壞掉:\n%s\n→ %s", s, out)
		}
	}
}

// 遮蔽範圍要由前往後、不重疊,否則 Redact 會切到界外而當機。
func TestFindAuthOrder(t *testing.T) {
	parts := []string{`"authorization":`, `"authorization: x":`, `"authorization: x"`, "authorization:", "authorization: [", " ", "\n", `\n`, `\\n`, "[", "]", "{", "}", ",", `"`, "a", `"a":`, `"a"`,
		`{"authorization":["x",{"authorization: y":"z"}]}`}
	r := rand.New(rand.NewPCG(3, 4))
	for range 50_000 {
		s := ""
		for range 1 + r.IntN(12) {
			s += parts[r.IntN(len(parts))]
		}
		last := 0
		findAuth(s, func(a, v, b int) {
			if a < last || v < a || b <= v || b > len(s) {
				t.Fatalf("findAuth(%q) 回報 [%d:%d:%d],前一段到 %d", s, a, v, b, last)
			}
			last = b
		})
	}
}
