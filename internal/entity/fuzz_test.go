//go:build test

package entity

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// fuzz 測試:平常 go test 只跑種子;真的產生隨機輸入用 mise run fuzz。

// fuzzMax:超過就略過,隨機輸入才跑得夠多;大輸入的時間由 *Linear* 測試守。
const fuzzMax = 4096

// fuzzCutEscape:文字停在 \uXXXX 中間。
var fuzzCutEscape = regexp.MustCompile(`\\u[0-9a-fA-F]{0,3}$`)

// leftWindow 回 out 裡還留著的一段機密(連續 8 bytes),沒有就回空字串。只找全部遮掉還不夠,留半截也算漏。
func leftWindow(out, secret string) string {
	for i := 0; i+8 <= len(secret); i++ {
		if w := secret[i : i+8]; strings.Contains(out, w) {
			return w
		}
	}
	return ""
}

// fuzzCutToken:文字以長度固定的金鑰的前半段結尾。已知限制:接在後面的金鑰會被當成它的後半段,露出尾巴(見 docs/roadmap.md)。
var fuzzCutToken = regexp.MustCompile(`(?:AKIA[0-9A-Z]{0,15}|AIza[0-9A-Za-z_-]{0,34})$`)

// 機密前後接文字都要遮掉。只放不設邊界的規則:其他規則要看前後文,契約允許不遮。
func FuzzRedact(f *testing.F) {
	const body = "Zq7Xw9KjV2mTb8RfYc4LnHs6PdGu3EaQ1oWi" // 36 字元,不重複,找得出半截
	tokens := []string{"ghp_" + body, "AIza" + body[:35], "AKIA" + strings.ToUpper(body[:16])}
	for _, s := range [][2]string{
		{"", ""}, {"x_", "_old"}, {"token ", "\n"}, {`{"password":"`, `"}`}, {"A_KEY=", " b"}, {`\n`, "@example.com"},
		{"https://u:", "@h/"}, {"Authorization: Bearer ", ""}, {"sk-", ""}, {"王", "王"}, {`{"a":"\u0061`, `\\"}`}, {"\xff", "\x00"}, {"a@b.com", ""}, {"a@b.comghp_" + strings.Repeat("x", 36), "c@d.com"}, {`{"":"\u006`, `"}`},
		{`{"x":"-----BEGIN PRIVATE KEY-----`, `"}`},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		if len(before)+len(after) > fuzzMax || fuzzCutToken.MatchString(before) {
			return
		}
		for _, tok := range tokens {
			if leftWindow(before+after, tok) != "" {
				return
			}
			in := before + tok + after
			out := Redact(in)
			if w := leftWindow(out, tok); w != "" {
				t.Fatalf("留下 %q\n輸入 %q\n輸出 %q", w, in, out)
			}
			// 已知限制:\u006A 後面接 Iza… 時,A 是跳脫的一部分,遮蔽把它一起拿走,JSON 會壞;金鑰照樣遮掉。
			// 沒有 END 的私鑰從 BEGIN 遮到結尾,收尾引號也不留。
			if !fuzzCutEscape.MatchString(before) && !strings.Contains(in, "-----BEGIN ") && json.Valid([]byte(in)) && !json.Valid([]byte(out)) {
				t.Fatalf("合法的 JSON 遮完壞掉\n輸入 %q\n輸出 %q", in, out)
			}
		}
	})
}

// 設定的金鑰前後接任何文字都要遮掉。金鑰故意含規則的停止字元(空白、引號、冒號)。
func FuzzRedactWith(f *testing.F) {
	const secret = `cfg-Zq7X "w9Kj:V2mT=b8Rf`
	r := SecretReplacer([]string{secret})
	for _, s := range [][2]string{
		{"", ""}, {"a", "b"}, {"password=", ""}, {`{"password":"`, `"}`}, {"Authorization: ", "\nx"}, {"x_ghp_", "@example.com"}, {secret, secret}, {"cfg-", "\xff"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		if len(before)+len(after) > fuzzMax || leftWindow(strings.ReplaceAll(before, secret, "")+"\n"+strings.ReplaceAll(after, secret, ""), secret) != "" {
			return
		}
		in := before + secret + after
		if out, _ := RedactWith(in, r); leftWindow(out, secret) != "" {
			t.Fatalf("留下 %q\n輸入 %q\n輸出 %q", leftWindow(out, secret), in, out)
		}
	})
}

// 判斷結果另外寫,不只靠產品自己的函式:同一個錯不會兩邊都看不到。
var (
	fuzzScheme = regexp.MustCompile(`^([/\\]{2}|[a-z][a-z0-9+.-]*:)`)
	// 裸網址到空白或不成對的括號為止:https://ok.example)(http://evil.example) 的後半段是另一個連結
	fuzzURL      = regexp.MustCompile(`[a-z][a-z0-9+.-]*://(?:[^\s\v\p{Z}\x{FEFF}()]|\([^\s\v\p{Z}\x{FEFF}()]*\))*`)
	fuzzBadBare  = regexp.MustCompile(`(^|[^a-z])(javascript|data|vbscript|file|https?|mailto):[^\s\v\p{Z}\x{FEFF}]|[a-z][a-z0-9+.-]*://[^\s\v\p{Z}\x{FEFF}()]`)
	fuzzTag      = regexp.MustCompile(`<[A-Za-z/!?]`)
	fuzzHTTPSTag = regexp.MustCompile(`<https://[^\x00\r\n<>]*>`)
)

// fuzzBadTarget 回第一個指向其他協定的 ]( 或參考式定義。看完整的網址,不看長度:
// 產品把後面超過 512 bytes 的一律當危險,但判斷之後 < 換成 &lt; 會變長,拿 leftoverCuts 重算會誤報。
func fuzzBadTarget(s string) string {
	for i := range len(s) {
		rest := ""
		if strings.HasPrefix(s[i:], "](") {
			rest = s[i+2:]
		} else if s[i] == '[' && (i-len(strings.TrimRight(s[:i], `\`)))%2 == 0 { // 前面有偶數個反斜線才是沒跳脫的
			if j := defLabelEnd(s, i); j >= 0 {
				rest = s[j+2:]
			}
		}
		rest = strings.TrimPrefix(strings.TrimLeftFunc(rest, func(r rune) bool { return r == '>' || IsJSSpace(r) }), "<")
		d := strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(decodeDest(rest))
		d = strings.TrimLeftFunc(d, func(r rune) bool { return r <= ' ' })
		if fuzzScheme.MatchString(asciiLower(d)) && !isHTTPS(d) {
			return s[i:min(len(s), i+40)]
		}
	}
	return ""
}

// dropHTTPS 把 https 網址換成空白。先認出整個協定:nothttps:// 不是 https。
func dropHTTPS(s string) string {
	return fuzzURL.ReplaceAllStringFunc(s, func(u string) string {
		if isHTTPS(u) {
			return " "
		}
		return u
	})
}

// asciiLower 只轉 ASCII。不用 (?i):Go 會把 ſ 當成 s,javaſcript: 不是 javascript: 協定。
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, s)
}

// 契約 output-unsafe-links 保證的結果:沒有圖片、沒有指向其他協定的連結、沒有 HTML 標籤。
// 再清一次會不會變、相對路徑的連結,契約都沒保證,不檢查。
func FuzzStripUnsafeLinks(f *testing.F) {
	for _, s := range []string{
		"", "a < b [x](https://ok.example)", `![x](https://e.example/?d=1 "t")`, "![x][r]\n\n[r]: https://e.example/x",
		"[![x](https://e.example/i)](https://ok.example)", "!![[b]](https://e.example/x)", `[a](http\://e.example "t")`,
		"[a](&#106;avascript:alert(1))", "https://ok.example](http://evil.example)", "[^1]: javascript:x", "<img src=x> <video poster=x>",
		"<https://ok.example/a b>", "!http://x(https://e.example/x )", "`[`](data:text/html,x)", "[a]:\n> //evil.example", "<a@b.example>", "\xff![\x00", "javaſcript:x", "ftp://evil.example", "https:evil", "nothttps://evil.example", "a+https://evil.example", `a \\[x]: http&#58;//e.example/`, "https://ok(ftp://e![)javascript:x " + strings.Repeat("a", 500),
		"https://ok](<x,http://evil) " + strings.Repeat("https://ok](http://e) ", 3) + strings.Repeat("a", 402), "https://ok.example)(http://evil.example)", "](a" + strings.Repeat("b", 505) + "<x>",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if len(in) > fuzzMax {
			return
		}
		out := StripUnsafeLinks(in)
		bad := func(what string) { t.Fatalf("%s\n輸入 %q\n輸出 %q", what, in, out) }
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			bad("切壞 UTF-8")
		}
		if strings.Contains(out, "![") {
			bad("還有圖片")
		}
		if m := fuzzBadTarget(out); m != "" {
			bad("還有指向其他協定的連結 " + m)
		}
		if m := fuzzBadBare.FindString(dropHTTPS(asciiLower(out))); m != "" {
			bad("還有裸連結 " + m)
		}
		if fuzzTag.MatchString(fuzzHTTPSTag.ReplaceAllString(asciiLower(out), " ")) {
			bad("還有 HTML 標籤")
		}
	})
}
