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

// 每個寫法都用有底線與沒底線的鍵各跑一次:兩種鍵共用同一支掃描程式,結果要一致。
func TestRedactAuthHeader(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// 沒引號:遮到行尾
		{"KEY: Bearer s3cr3t\nHost: x", "KEY: " + authMark + "\nHost: x"},
		{"KEY: AWS4-HMAC-SHA256 Credential=a/b, SignedHeaders=host, Signature=abc", "KEY: " + authMark},
		{"KEY: foo KEY: s3cr3t", "KEY: " + authMark},
		{`KEY: foo KEY: ",s3cr3t"`, "KEY: " + authMark},
		{`KEY: Bearer "s3cr3t"`, "KEY: " + authMark},
		{`curl -H "KEY: Bearer s3cr3t" https://example.com`, `curl -H "KEY: ` + authMark + `" https://example.com`},
		{`curl -H 'KEY: Bearer s3cr3t' https://example.com`, `curl -H 'KEY: ` + authMark + `' https://example.com`},
		// 參數的引號
		{`KEY: Digest username="bob", uri="/a b",response="s3cr3t"`, "KEY: " + authMark},
		{`KEY: Digest username=" bob", response="s3cr3t"`, "KEY: " + authMark},
		{`KEY: Digest realm=",corp", response="s3cr3t"`, "KEY: " + authMark},
		{`KEY: Digest realm="Bob's", response="s3cr3t"`, "KEY: " + authMark},
		{`KEY: Digest username="CORP\bob", response="s3cr3t"`, "KEY: " + authMark},
		{`KEY: OAuth realm="", oauth_token="s3cr3t", sig=''`, "KEY: " + authMark},
		// 整個值有引號
		{`KEY: "Bearer s3cr3t" x`, `KEY: "` + authMark + `" x`},
		{`KEY: ",s3cr3t"`, `KEY: "` + authMark + `"`},
		// JSON:鍵有引號
		{`{"KEY":"Bearer s3cr3t","z":1}`, `{"KEY":"` + authMark + `","z":1}`},
		{`{"KEY":"Bearer abc\"defgh"}`, `{"KEY":"` + authMark + `"}`},
		{`{"KEY":" Bearer s3cr3t"}`, `{"KEY":"` + authMark + `"}`},
		{`{"KEY":"\tBearer s3cr3t"}`, `{"KEY":"` + authMark + `"}`},
		{`{"KEY":"abcdefgh"}`, `{"KEY":"` + authMark + `"}`},
		{`{"KEY":",s3cr3t"}`, `{"KEY":"` + authMark + `"}`},
		{`{"KEY":"ab\\","z":1}`, `{"KEY":"` + authMark + `","z":1}`},
		{`{"KEY":["Bearer a","Bearer b"],"z":["c"]}`, `{"KEY":["` + authMark + `","` + authMark + `"],"z":["c"]}`}, // http.Header
		{`{"KEY":"\u0061bcdefgh"}`, `{"KEY":"` + authMark + `"}`},
		// http.Header 縮排後序列化一次、兩次
		{`{"a":"{\n  \"KEY\": [\n    \"Bearer a\",\n    \"Bearer b\"\n  ],\n  \"z\": [\n    \"c\"\n  ]\n}"}`,
			`{"a":"{\n  \"KEY\": [\n    \"` + authMark + `\",\n    \"` + authMark + `\"\n  ],\n  \"z\": [\n    \"c\"\n  ]\n}"}`},
		{`{"a":"{\"a\":\"{\\n \\\"KEY\\\": [\\n \\\"Bearer a\\\"\\n ]}\"}"}`,
			`{"a":"{\"a\":\"{\\n \\\"KEY\\\": [\\n \\\"` + authMark + `\\\"\\n ]}\"}"}`},
		// Go 的 %#v
		{`{"a":"{\"KEY\":[]string{\"Bearer a\"}}"}`, `{"a":"{\"KEY\":[]string{\"` + authMark + `\"}}"}`},
		// 看起來像陣列、物件但不是 JSON(Go 的 %q: %v),整個當成值遮
		{`"KEY": [Bearer s3cr3t]`, `"KEY": ` + authMark},
		{`"KEY": [s3cr3t, x]`, `"KEY": ` + authMark},
		{`"KEY": {Bearer s3cr3t}`, `"KEY": ` + authMark},
		{`{"a":"\"KEY\": [Bearer s3cr3t]\n","z":1}`, `{"a":"\"KEY\": ` + authMark + `\n","z":1}`},
		{`{"KEY": [null, 1, "Bearer a"], "z":1}`, `{"KEY": [null, 1, "` + authMark + `"], "z":1}`},
		{`{"KEY": [], "z":1}`, `{"KEY": [], "z":1}`},
		{`{"KEY": [{"type":"x"}], "z":1}`, `{"KEY": [{"type":"x"}], "z":1}`},
		{"{\"KEY\": {\n \"type\":\"x\"}}", "{\"KEY\": {\n \"type\":\"x\"}}"},
		{`{"a":"{\"KEY\": {\n \"type\":\"x\"}}"}`, `{"a":"{\"KEY\": {\n \"type\":\"x\"}}"}`},
		// 鍵沒引號的陣列(YAML)
		{`KEY: b'Bearer s3cr3t'`, `KEY: ` + authMark},
		{`curl -H "KEY: b" x`, `curl -H "KEY: ` + authMark + `" x`}, // b 是值
		// Go 的 %v、%q 印出的 http.Header:元素用空白隔開,數字也可能是機密
		{`map[KEY:[123456789012]]`, `map[KEY:` + authMark},
		{`KEY: [true, s3cr3t]`, `KEY: ` + authMark},
		{`{"a":"map[\"KEY\":[\"Bearer a\" \"Bearer b\"]]"}`, `{"a":"map[\"KEY\":[\"` + authMark + `\" \"` + authMark + `\"]]"}`},
		// base64 結尾的 = 不是參數,不能吃掉同一行的下一個鍵
		{`curl -H "KEY: Basic dXNlcg==" u -d '{"KEY": "Bearer s3cr3t"}'`, `curl -H "KEY: ` + authMark + `" u -d '{"KEY": "` + authMark + `"}'`},
		{`x {"raw":"KEY: Basic dXNlcg==","KEY":"Bearer s3cr3t"}`, `x {"raw":"KEY: ` + authMark + `","KEY":"` + authMark + `"}`},
		{`{"a":"x {\"raw\":\"KEY: Basic dXNlcg==\",\"KEY\":\"Bearer s3cr3t\"}"}`, `{"a":"x {\"raw\":\"KEY: ` + authMark + `\",\"KEY\":\"` + authMark + `\"}"}`},
		// 單引號裡跳脫的單引號
		{`{'KEY': 'Digest realm="Bob\'s", response="s3cr3t"', 'z': 1}`, `{'KEY': '` + authMark + `', 'z': 1}`},
		{`{"a":"{'KEY': 'Digest realm=\"Bob\\'s\", response=\"s3cr3t\"', 'z': 1}"}`, `{"a":"{'KEY': '` + authMark + `', 'z': 1}"}`},
		// Python 的 b'…'、f"…"
		{`{"a":"\"KEY\": b","z":1}`, `{"a":"\"KEY\": ` + authMark + `","z":1}`}, // b 是值,後面的引號是字串結尾
		// JSON 字串裡的標頭
		{`{"a":"KEY: Bearer\ts3cr3t\nHost: x","z":1}`, `{"a":"KEY: ` + authMark + `\nHost: x","z":1}`},
		{`{"a":"KEY:\tBearer s3cr3t"}`, `{"a":"KEY:\t` + authMark + `"}`},
		{`{"a":"KEY: Digest username=\"alice\\\"bob\", response=\"s3cr3t\"","z":1}`, `{"a":"KEY: ` + authMark + `","z":1}`},
		{`{"a":"KEY: Digest realm=\",corp\", response=\"s3cr3t\"","z":1}`, `{"a":"KEY: ` + authMark + `","z":1}`},
		{`{"a":"KEY: Digest username=\"CORP\\bob\", response=\"s3cr3t\"","z":1}`, `{"a":"KEY: ` + authMark + `","z":1}`},
		{`{"a":"KEY: \"Bearer s3cr3t\" x"}`, `{"a":"KEY: \"` + authMark + `\" x"}`},
		{`{"a":"KEY: x='y","z":"w"}`, `{"a":"KEY: ` + authMark + `","z":"w"}`},
		{`{"a":"KEY: b=","z":"w"}`, `{"a":"KEY: ` + authMark + `","z":"w"}`},
		{`{"a":"GET /\nKEY: Bearer s3cr3t\r\nHost: x"}`, `{"a":"GET /\nKEY: ` + authMark + `\r\nHost: x"}`},
		{`{"a":"\u003cKEY: Bearer s3cr3t"}`, `{"a":"\u003cKEY: ` + authMark + `"}`},
		// JSON 包 JSON
		{`{"a":"{\"KEY\": \"Bearer s3cr3t\", \"n\": 1}"}`, `{"a":"{\"KEY\": \"` + authMark + `\", \"n\": 1}"}`},
		{`{"a":"{\"KEY\":\"ab\\\"cd\",\"n\":1}"}`, `{"a":"{\"KEY\":\"` + authMark + `\",\"n\":1}"}`},
		{`{"a":"{\"b\":\"{\\\"KEY\\\":\\\"s3cr3t\\\"}\"}"}`, `{"a":"{\"b\":\"{\\\"KEY\\\":\\\"` + authMark + `\\\"}\"}"}`},
		// JSONL:每行各自是 JSON
		{`{"a":"KEY: ","z":1}` + "\n" + `{"a":"KEY: b=","z":2}`, `{"a":"KEY: ","z":1}` + "\n" + `{"a":"KEY: ` + authMark + `","z":2}`},
		// YAML:鍵有引號、值沒有
		{`'KEY': Bearer s3cr3t`, `'KEY': ` + authMark},
		{`"KEY": t0k3n`, `"KEY": ` + authMark},
		{`"KEY": 1234-5678-9012`, `"KEY": ` + authMark},
		{`"KEY": 0123`, `"KEY": ` + authMark}, // JSON 的數字不能以 0 開頭
		{`"KEY": true\s3cr3t`, `"KEY": ` + authMark},
		{`"KEY": 123\\s3cr3t`, `"KEY": ` + authMark},
		{`"KEY": true s3cr3t`, `"KEY": ` + authMark},
		// 沒有值,或值是 JSON 常值、數字、物件:不動
		{"KEY:", "KEY:"},
		{"KEY is required", "KEY is required"},
		{`{"KEY":true,"z":1}`, `{"KEY":true,"z":1}`},
		{`{"KEY": null }`, `{"KEY": null }`},
		{`{"KEY":-12.5e+3}`, `{"KEY":-12.5e+3}`},
		{`{"KEY":[1, 2]}`, `{"KEY":[1, 2]}`},
		{`{"KEY":{"a":"b"}}`, `{"KEY":{"a":"b"}}`},
		{`{"KEY":"","z":"w"}`, `{"KEY":"","z":"w"}`},
		{`{"a":"KEY: ","z":"w"}`, `{"a":"KEY: ","z":"w"}`},
		{`{"a":"\"KEY\":","z":"w"}`, `{"a":"\"KEY\":","z":"w"}`},
		{`{"a":"\"KEY\": [","z":"w"}`, `{"a":"\"KEY\": [","z":"w"}`},
		{`{"a":"\"KEY\": [\"s3cr3t\", ","z":"w"}`, `{"a":"\"KEY\": [\"` + authMark + `\", ","z":"w"}`},
		{`{"a":"{\"KEY\":true,\"n\":1}"}`, `{"a":"{\"KEY\":true,\"n\":1}"}`},
		{`{"a":"{\n\t\"KEY\":\tfalse\n}"}`, `{"a":"{\n\t\"KEY\":\tfalse\n}"}`},
	} {
		for _, key := range []string{"Authorization", "HTTP_AUTHORIZATION", "x_Proxy-Authorization"} {
			in, want := strings.ReplaceAll(c.in, "KEY", key), strings.ReplaceAll(c.want, "KEY", key)
			out := Redact(in)
			if out != want {
				t.Errorf("Redact(%s)\n  = %s\n要 %s", in, out, want)
			}
			if json.Valid([]byte(in)) && !json.Valid([]byte(out)) {
				t.Errorf("JSON 壞掉:%s → %s", in, out)
			}
		}
	}
	if out := Redact("preauthorization: required"); out != "preauthorization: required" {
		t.Errorf("誤遮:%s", out)
	}
}

// 只有一個 = 時分不出是 base64 結尾還是參數(token="…")。同一行還有標頭的鍵就遮到行尾。
func TestRedactAuthHeaderSinglePadding(t *testing.T) {
	for _, s := range []string{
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
	} {
		got := Redact(s)
		if strings.Contains(got, "s3cr3t") || strings.Contains(got, "dXNl") {
			t.Errorf("Redact(%s)\n  = %s", s, got)
		}
		if json.Valid([]byte(s)) && !json.Valid([]byte(got)) {
			t.Errorf("Redact(%s) 不是合法 JSON:%s", s, got)
		}
	}
}

// 掃描器猜錯引號時,固定規則遮得到的仍要遮;兩邊都遮時外殼([、b、[]string{)可能一起遮掉,所以只查機密。
func TestRedactAuthHeaderFloor(t *testing.T) {
	for _, c := range []string{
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
	} {
		for _, key := range []string{"Authorization", "HTTP_AUTHORIZATION", "x_Proxy-Authorization"} {
			in := strings.ReplaceAll(c, "KEY", key)
			out := Redact(in)
			if strings.Contains(out, "s3cr3t") {
				t.Errorf("Redact(%s)\n  = %s", in, out)
			}
			if json.Valid([]byte(in)) && !json.Valid([]byte(out)) {
				t.Errorf("JSON 壞掉:%s → %s", in, out)
			}
		}
	}
}

// JSONL 夾著不是 JSON 的行:不能當掉,合法的那幾行遮完仍合法。
func TestRedactAuthHeaderJSONL(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	parts := []string{`{"Authorization":1}`, `{"a":"Authorization: Bearer x"}`, `{"authorization":"x"}`, `"_authorization":true`, `Authorization: `, `{}`, `[1]`, `"`, `\`, `,`, ` `, `x`, "\n", "\n", "\n"}
	texts := []string{"{\"Authorization\":1}\n\"", "{\"Authorization\":1}\nx \"abc\\", "Authorization: \n{}"}
	for range 50_000 {
		var b strings.Builder
		for range 1 + r.IntN(9) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		texts = append(texts, b.String())
	}
	for _, s := range texts {
		in, out := strings.Split(s, "\n"), strings.Split(Redact(s), "\n")
		if len(in) != len(out) {
			continue // 值跨行時一起遮掉
		}
		for i := range in {
			if json.Valid([]byte(in[i])) && !json.Valid([]byte(out[i])) {
				t.Fatalf("第 %d 行壞掉:%q → %q", i+1, in[i], out[i])
			}
		}
	}
	if got := Redact("Authorization:\n9876543210"); strings.Contains(got, "9876543210") {
		t.Errorf("下一行的數字也是值:%q", got)
	}
}

// 特製的文字不能讓掃描變成二次方。
func TestRedactAuthHeaderLinear(t *testing.T) {
	check := func(name, s string) {
		start := time.Now()
		findAuth(s, func(int, int) {})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%q %dKB 花了 %v", name, len(s)/1000, d)
		}
	}
	for _, unit := range []string{`xAuthorization:\"a `, `"Authorization:" `, `"authorization":"a",`, `_authorization: \u0041`, "{\"authorization\":\"a\"}\n", `_authorization":1 b:"a `, `_authorization: a="b `, `_authorization: a='b `, `"authorization":`, `authorization `, `authorization:" `, `"authorization":[" `, `"authorization":["a",`, `\`, `authorization:\`, "authorization:\n", "{\"authorization\":1}\n", `authorization: a="authorization": a='`, `authorization: b=`, "authorization: x\n", `authorization: authorization:`, "authorization: a=\"b\" authorization:\n", `authorization: a=" "authorization" `, `authorization: [x "authorization": `, "authorization: a=\"b\n", `authorization: a="authorization: `, `authorization: a=" `, `authorization: a="b" `, `authorization: "authorization":[`, `authorization: a="\n`, `authorization: a="\nauthorization: b='\n`, `authorization: a="b"c="d"\n`} {
		check(unit+" 重複", strings.Repeat(unit, 600_000/len(unit)))
	}
	// 值的開頭很長、後面有很多引號:每個引號都不能從值的開頭重讀
	for _, head := range []string{`authorization: b`, `"authorization": b`, `authorization: [b`, `authorization: `, `authorization: a=`} {
		for _, fill := range []string{`\`, " ", "a"} {
			check(head+fill+"…", head+strings.Repeat(fill, 75_000)+"x"+strings.Repeat(` "y"`, 75_000/4))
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
			in = "curl -H " + dq(key+": "+v) + " https://keep"
		case 5:
			in = `missing "` + key + `:" header, got ` + key + ": " + dq(v) + "\nz: keep"
		}
		s, isText := in.(string)
		if !isText {
			s = js(in)
		}
		wraps := r.IntN(3)
		for range wraps { // 工具結果會再包一到兩層
			s = js(map[string]any{"out": s, "ok": true})
			isText = false
		}
		out := Redact(s)
		if strings.Contains(out, secret) || wraps < 2 && !strings.Contains(out, "keep") { // 包兩層時換行是 \\n,固定規則會遮到字串結尾
			t.Fatalf("機密外洩或遮過頭:\n%s\n→ %s", s, out)
		}
		if !isText && !json.Valid([]byte(out)) {
			t.Fatalf("JSON 壞掉:\n%s\n→ %s", s, out)
		}
	}
}
