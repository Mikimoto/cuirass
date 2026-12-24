//go:build test

package entity

import (
	"encoding/json"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

const lineMark = "[REDACTED:auth-line]"

var marks = regexp.MustCompile(`\[REDACTED(:[a-z-]+)?\]`)

func TestRedactAuthLine(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// 一般文字:那一行加後面兩個有內容的行,縮排與空行保留
		{"a\n  Authorization: x\n\n b\r\nc\nd", "a\n  L\n\n L\r\nL\nd"},
		{"401 missing authorization header", "L"},
		{"Authorization: [\n\"a]b\",\n\"s3cr3t\"\n]", "L\n\"L\"\n]"}, // CodeRabbit 在 #27 舉的例子。前兩行先被標頭規則併成一段
		{"AUTHORIZATION\nauthorization\nb\nc\nd", "L\nL\nL\nL\nd"},
		// 同一行裡別的規則遮過的併進來
		{"x a@corp.com Authorization: Bearer y\nb@corp.com\nc\nd@corp.com", "L\n[REDACTED:email]\nL\n[REDACTED:email]"},
		// JSON 字串:依跳脫分行,不超出字串
		{`{"a":"x\nAuthorization: [\r\n\t\"a]b\",\n\n\"s3cr3t\"\n]","z":"w"}`, `{"a":"x\nL\n\nL\n]","z":"w"}`},
		{`"C:\\nAuthorization x\\ny\nb\nc\nd"`, `"L\nL\nL\nd"`},
		// 陣列直接放的字串接著算
		{`["a","Authorization","s3cr3t",1,"s3cr3t","d"]`, `["a","L","L",1,"L","d"]`},
		// 鍵名
		{`{"Authorization:":"s3cr3t","z":"w"}`, `{"Authorization:":"L","z":"w"}`},
		{`{"authorization_x":["s3cr3t",["s3cr3t",{"k":"s3cr3t"}],1],"z":"w"}`, `{"authorization_x":["L",["L",{"k":"L"}],1],"z":"w"}`},
		{`{"authorization_x":{"k":"v"},"z":"w"}`, `{"authorization_x":{"k":"v"},"z":"w"}`},
		{`{"authorization_x":true,"z":"w"}`, `{"authorization_x":true,"z":"w"}`},
		// 名稱和值分開寫,順序不拘;別的物件不受影響
		{`[{"value":"s3cr3t","name":"Authorization","n":1},{"name":"Host","value":"h"}]`, `[{"value":"L","name":"L","n":1},{"name":"Host","value":"h"}]`},
		{`{"header":"proxy-authorization:","value":["s3cr3t"]}`, `{"header":"L","value":["L"]}`},
		{`{"authorization_header":"Authorization","value":"s3cr3t"}`, `{"authorization_header":"L","value":"L"}`},
		{`{"value":"s3cr3t","authorizationHeaderName":"Authorization"}`, `{"value":"L","authorizationHeaderName":"L"}`},
		{`{"name":"X.Authorization","value":"s3cr3t"}`, `{"name":"L","value":"L"}`},
		{"{\"name\":\"a!#$%&'*+.^_`|~-Authorization\",\"value\":\"s3cr3t\"}", `{"name":"L","value":"L"}`},
		{`{"url":"https://x/authorization","z":"w"}`, `{"url":"L","z":"w"}`},
		{`{"m":"see Authorization docs","z":"w"}`, `{"m":"L","z":"w"}`},
		{`{"allow":["x","Authorization"],"z":"w"}`, `{"allow":["x","L"],"z":"w"}`},
		// JSONL:一行一行看;前一行不是 JSON 時,這一行的字串值都遮
		{`{"a":"Authorization x"}` + "\n" + `{"a":"b"}`, `{"a":"L"}` + "\n" + `{"a":"b"}`},
		{"see Authorization\n" + `{"t":"s3cr3t","n":1}` + "\nb\nc", "L\n" + `{"t":"L","n":1}` + "\nL\nc"},
		{"Authorization\n12345\ntrue\nd", "L\nL\nL\nd"},
		{"\"Authorization\"\n\"s3cr3t\"\n12345\nd", "\"L\"\n\"L\"\nL\nd"},
		// #27 契約裡列為已知不遮的寫法
		{`Authorization="Basic s3cr3t"`, "L"},
		{`"Authorization" => "Bearer s3cr3t"`, "L"},
		{`("Authorization", "Bearer s3cr3t")`, "L"},
		{"Authorization: Digest a=b,\n  response=s3cr3t", "L\n  L"},
		{"authorization: >-\n  Bearer s3cr3t", "L\n  L"},
		{"Authorization: \"\nBearer s3cr3t\"", "L\nL"},
		{"\"Authorization\": []string{\n\t\"s3cr3t\",\n}", "L\n\tL\nL"},
		{`req.Header.Set("Authorization", "s3cr3t")`, "L"},
		{"**Authorization**: `s3cr3t`", "L"},
	} {
		want := strings.ReplaceAll(c.want, "L", lineMark)
		if out := Redact(c.in); out != want {
			t.Errorf("Redact(%s)\n  = %s\n要 %s", c.in, out, want)
		}
		if out := Redact(want); out != want {
			t.Errorf("再遮一次變了:%s → %s", want, out)
		}
	}
	// 行的位置看原文:金鑰或前面的規則先把 JSON 遮壞時,也不會整段遮掉
	for _, c := range []struct {
		in, key, want string
		n             int
	}{
		{`{"t":12345,"d":"Authorization x","z":"w"}`, "12345", `{"t":[REDACTED],"d":"L","z":"w"}`, 1},
		{`{"env":"PASSWORD=","m":"Authorization x","z":"w"}`, "none", `{"env":"PASSWORD=[REDACTED:env]m":"L","z":"w"}`, 2},
		{"Authorization: tok12345 x\nb tok12345", "tok12345", "L\nL", 3},
		{"tok12345\nAuthorization\n", "tok12345", "[REDACTED]\nL\n", 1},
	} {
		want := strings.ReplaceAll(c.want, "L", lineMark)
		if out, n := RedactWith(c.in, SecretReplacer([]string{c.key})); out != want || n != c.n {
			t.Errorf("RedactWith(%s) = %s, %d\n要 %s, %d", c.in, out, n, want, c.n)
		}
	}
}

// 很長的行只遮關鍵字附近,切在空白或標點,不切斷值。
func TestRedactAuthLineLong(t *testing.T) {
	far := strings.Repeat("ab ", 1000)
	tok := strings.Repeat("s3cr3t", 1000)
	for _, c := range []struct{ in, want string }{
		{far + "Authorization " + tok + " z", ""},
		{far + tok + " Authorization " + far, ""},
		{"Authorization\n" + tok + " " + far, ""},
		{far + tok + "\tAuthorization\t" + tok + "\t" + far, ""},
	} {
		for _, s := range []string{c.in, `{"a":"` + strings.ReplaceAll(strings.ReplaceAll(c.in, "\n", `\n`), "\t", " ") + `"}`} {
			out := Redact(s)
			if strings.Contains(out, "s3cr3t") || !strings.Contains(out, "ab ab") && strings.Contains(s, far+far[:1]) {
				t.Errorf("%.40q… → %.200q", s, out)
			}
			if len(out) > len(s) || strings.Contains(s, far) && !strings.Contains(out, "ab ab ab") {
				t.Errorf("整行都遮了:%.40q… → %.200q", s, out)
			}
			if json.Valid([]byte(s)) && !json.Valid([]byte(out)) {
				t.Errorf("JSON 壞掉:%.200q", out)
			}
		}
	}
	if in := strings.Repeat("a b ", 400) + "Authorization"; Redact(in) != lineMark {
		t.Error("2000 bytes 以內要整行遮")
	}
}

// 隨機拼湊:只會比規則多遮、合法 JSON 仍合法、再遮一次不變、原本每一行都還在。
func TestRedactAuthLineRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	parts := []string{"Authorization", "authorization: ", `"Authorization"`, "a", "s3cr3t", "a@corp.com", "12345", "PASSWORD=", " ", ",", ":", "{", "}", "[", "]", `"`, `\`, `\n`, `\"`, "\n", "\r\n", "\t", "中", "\xff", "ab" + strings.Repeat("c d", 700)}
	var value func(d int) any
	text := func() string {
		var b strings.Builder
		for range r.IntN(7) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		return b.String()
	}
	value = func(d int) any {
		switch k := r.IntN(6); {
		case k == 0 && d < 3:
			return []any{value(d + 1), value(d + 1), value(d + 1)}
		case k == 1 && d < 3:
			return map[string]any{text(): value(d + 1), "name": value(d + 1), "Authorization": value(d + 1)}
		case k == 2:
			return 12345
		}
		return text()
	}
	for range 30_000 {
		s := text()
		if r.IntN(2) == 0 {
			b, _ := json.Marshal(value(0))
			s = string(b)
			if r.IntN(3) == 0 {
				s = text() + "\n" + s + "\n" + text()
			}
		}
		rules, out := redactRules(s), Redact(s)
		if json.Valid([]byte(s)) && json.Valid([]byte(rules)) && !json.Valid([]byte(out)) {
			t.Fatalf("JSON 壞掉:%q → %q", s, out)
		}
		if !json.Valid([]byte(s)) && authWord.MatchString(out) && len(s) < authLineMax && !strings.Contains(s, "{") && !strings.Contains(s, "[") {
			t.Fatalf("關鍵字還在:%q → %q", s, out)
		}
		// 去掉標記後,新版剩下的字是規則版剩下的字的子序列
		rest := marks.ReplaceAllString(rules, "")
		for _, c := range []byte(marks.ReplaceAllString(out, "")) {
			i := strings.IndexByte(rest, c)
			if i < 0 {
				t.Fatalf("比規則露出更多:%q\n規則 %q\n整行 %q", s, rules, out)
			}
			rest = rest[i+1:]
		}
	}
}

func TestRedactAuthLineLinear(t *testing.T) {
	const size = 600_000
	for _, unit := range []string{"authorization", "authorization ", "authorization\n", "authorization\\n", "a\n", `["authorization",`, "{\"authorization\":[\"a\"]}\n", "\"authorization\"\n", "x"} {
		body := "authorization" + strings.Repeat(unit, size/len(unit))
		b, _ := json.Marshal(map[string]any{"a": body, "b": []string{body, "authorization"}, "name": "Authorization"})
		for _, s := range []string{body, string(b), strings.Repeat("[", 9000) + `"authorization"` + strings.Repeat("]", 9000)} {
			start := time.Now()
			authLines(s)
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%.40q… %dKB 花了 %v", s, len(s)/1000, d)
			}
		}
	}
}
