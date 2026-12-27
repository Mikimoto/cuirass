package entity

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// client_secret: 值、api_key = "值"、--token 值。這類鍵名在程式碼裡多半是變數,所以值要像憑證才遮:
// 至少 spMin bytes、全是 ASCII、同時有英文字母和數字、沒有空白(中文說明常常整句沒有空白)。值不跨過引號與反斜線,所以合法 JSON 遮完仍合法。

const spMin = 8

var (
	// spKey 的組:1 分隔符號、2 沒有分隔符號時的空白(只有旗標才算)。鍵名後可以有 Go 的型別(var apiKey string = "值")。
	spKey = regexp.MustCompile(`(?i)(?:secret|token|(?:api|access|secret|private|encryption|signing|auth|master|account|shared)[ _-]?key)` +
		`(?:(?:(?:\\*["'` + "`" + `]){1,2}\]?|\])?[!?]?(?:\*\*)?(?: \*?string)?` + pwGap + `(:=|=>|[!=]==?|=|:|：)(?:\*\*)?` + pwGap + `|(` + pwGap + `))`)
	spScheme = regexp.MustCompile(`^(?i:bearer|basic|token) +`)
	// spPlace:網址、路徑與資源名稱,不是憑證。base64 也會用 / 開頭,所以第一段要是小寫的字
	spPlace  = regexp.MustCompile(`^(?:https?://|~?/(?:[a-z]{2,}|Users|Library)/|~/|\.\.?/|arn:|projects/)`)
	spNumber = regexp.MustCompile(`^[-+]?[\d.]+(?:[eE][-+]?\d+)?$`)
	spCode   = regexp.MustCompile(`^[&*$@:]*[A-Za-z_]\w*(?:(?:\.[A-Za-z_]\w*)+|(?i:key|token|secret))$|^\$[A-Z_][A-Z0-9_]*$`)
	spFill   = regexp.MustCompile(`\$?\{[^{}]*\}|\$\(|%[sdvq]|^<[A-Za-z][\w -]*>`)
)

// spCodeMax:沒有引號的變數名最長多少;更長的當成憑證(SendGrid 的金鑰也用點隔開)。
const spCodeMax = 40

// findSecretPair 依序回報每個憑證:[a:v) 保留,[v:b) 是要遮的值。
func findSecretPair(s string, emit func(a, v, b int)) {
	for i := 0; i < len(s); {
		m := spKey.FindStringSubmatchIndex(s[i:])
		if m == nil {
			return
		}
		a, v := i+m[0], i+m[1]
		sep := ""
		if m[2] >= 0 {
			sep = s[i+m[2] : i+m[3]]
		} else if m[4] == m[5] || !(pwText{s: s, end: len(s)}).isFlag(a) {
			i = v
			continue
		}
		if t := pwTyped.FindStringSubmatchIndex(s[v:min(len(s), v+2*pwCodeMax)]); t != nil && sep == ":" {
			v += t[2] // token: str = "值"
		}
		q := len(pwString.FindString(s[v:]))
		v += q
		v += len(spScheme.FindString(s[v:]))
		if spPlace.MatchString(s[v:]) {
			i = v + 1 // 網址裡可能還有 ?token=值
			continue
		}
		b := spEnd(s, v, q > 0)
		if val := s[v:b]; isCredential(val) && spWhole(s[b:], q > 0) && (q > 0 && strings.IndexByte(",;:)]}+", val[0]) < 0 && !spFill.MatchString(val) ||
			q == 0 && !strings.HasSuffix(sep, "==") && sep != "!=" && !(len(val) <= spCodeMax && spCode.MatchString(val))) {
			if q == 0 {
				b = v + len(strings.TrimRight(val, ".:"))
			}
			emit(a, v, b)
			i = b
			continue
		}
		// 不是憑證:沒有引號時,值裡面更短的一段也不會是。引號裡可能還有別的鍵名
		if i = b; q > 0 {
			i = v
		}
	}
}

// spEnd 回傳值的結尾:空白、引號或反斜線;沒有引號時標點與括號也算。
func spEnd(s string, v int, quoted bool) int {
	n := strings.IndexFunc(s[v:], func(r rune) bool {
		return r <= ' ' || IsJSSpace(r) || strings.ContainsRune("\"'`\\", r) || !quoted && strings.ContainsRune(",;&<>(){}[]", r)
	})
	if n < 0 {
		return len(s)
	}
	return v + n
}

// spWhole:rest 是值後面的文字。引號裡還有空白的是說明文字;沒有引號、後面接開括號的是程式碼(</p>、<br> 與標記除外)。
func spWhole(rest string, quoted bool) bool {
	if rest == "" {
		return true
	}
	if quoted {
		r, _ := utf8.DecodeRuneInString(rest)
		return r == '\n' || r == '\r' || r > ' ' && !IsJSSpace(r)
	}
	return strings.IndexByte("([{<", rest[0]) < 0 || strings.HasPrefix(rest, "</") || strings.HasPrefix(rest, "<br") || strings.HasPrefix(rest, "[REDACTED")
}

func isCredential(s string) bool {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	return len(s) >= spMin && strings.IndexFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 &&
		strings.ContainsAny(s, "0123456789") && strings.ContainsAny(s, letters) && !spNumber.MatchString(s)
}
