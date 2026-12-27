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
	// spKey:複合名稱要排在 secret 前面,否則 secret_key 只認到 secret,後面接不上分隔符號。
	// 開頭固定在 spStart 找到的位置:讓正規式自己找起點,沒有關鍵字的長文字也要慢慢掃完。
	// 組:1 分隔符號、2 沒有分隔符號時的空白(只有旗標才算)。鍵名後可以有 Go 的型別(var apiKey string = "值")。
	spKey = regexp.MustCompile(`^(?i)(?:(?:api|access|secret|private|encryption|signing|auth|master|account|shared)[ _-]?key|secret|token)(?:\[\d*\])?` +
		`(?:(?:(?:\\*["'` + "`" + `]){1,2}\]?|\])?[!?]?(?:\*\*)?(?: \*?string)?` + pwGap + `(:=|\?=|=>|[!=]==?|=|:|：)(?:\*\*)?` + pwGap + `|(` + pwGap + `))`)
	spScheme = regexp.MustCompile(`^(?i:bearer|basic|token) +`)
	// spPlace:網址(帶帳密的不算)、路徑與資源名稱,不是憑證。base64 也會用 / 開頭,所以第一段要像目錄名
	spPlace = regexp.MustCompile(`^(?:[a-z][a-z0-9+.-]{0,20}://[^@/?#\s"'` + "`" + `\\]*(?:[/?#\s"'` + "`" + `\\]|$)|~?/(?:[a-z]{2,}\d?|v\d|Users|Library)/|~/|\.\.?/|arn:|projects/|[\w./-]{1,200}\.(?:pem|key|crt|cer|p12|pfx|jks|txt|json|ya?ml|env)(?:[\s"'` + "`" + `\\,;)}\]]|$))`)
	// spARN:前面可以是 JSON 跳脫(\n、\t);區域與帳號可以是 *、<account-id>、${AWS::Region}。
	// AWS 的資源名稱裡有 :secret:名稱,那個 secret 不是鍵名
	spARN    = regexp.MustCompile(`(?:^|\W|\\[bfnrt])arn(?::(?:[\w-]*|\*|<[\w -]+>|\$\{[\w:.]+\})){4}:$`)
	spNumber = regexp.MustCompile(`^[-+]?[\d.]+(?:[eE][-+]?\d+)?$|^-?0x[0-9a-fA-F]{1,8}$`)
	// spCode:變數名、屬性與 shell 變數。一段最多 23 個字:Vault 的舊權杖是 s. 加 24 個字
	spCode  = regexp.MustCompile(`^[&*$@:]*(?:[A-Za-z_]\w{0,22}(?:\.[A-Za-z_]\w{0,22})+|(?:[A-Za-z_]\w*)?(?i:key|token|secret)|Uint8Array)$|^\$[A-Z_][A-Z0-9_]*$`)
	spIdent = regexp.MustCompile(`^[A-Za-z_]\w{0,22}(?:\.\w{1,23})*$`)
	spMixed = regexp.MustCompile(`\[REDACTED(?::(?:api-key|gemini-key|slack-token|jwt))?\]`)
	spAlnum = regexp.MustCompile(`[A-Za-z0-9]`)
	spFill  = regexp.MustCompile(`\$?\{[^{}]*\}|\$\(|%[sdvq]|^<[A-Za-z][\w -]*>`)
)

// spCodeMax:沒有引號的變數名最長多少;更長的當成憑證(SendGrid 的金鑰也用點隔開)。
const spCodeMax = 40

// spKeyMax:一個鍵名(含 [33])最多多長。
const spKeyMax = 24

// spLineMax:往前最多看多遠,判斷引號是開頭還是結尾。
const spLineMax = 1000

// spARNMax:arn: 離 secret: 最多多遠。
const spARNMax = 150

// findSecretPair 依序回報每個憑證:[a:v) 保留,[v:b) 是要遮的值。
func findSecretPair(s string, emit func(a, v, b int)) {
	for i := 0; i < len(s); {
		if i = spStart(s, i); i < 0 {
			return
		}
		m := spKey.FindStringSubmatchIndex(s[i:])
		if m == nil {
			i++
			continue
		}
		a, v := i+m[0], i+m[1]
		sep := ""
		if m[2] >= 0 {
			sep = s[i+m[2] : i+m[3]]
		} else {
			if n := len("secret key"); len(s) >= a+n && strings.EqualFold(s[a:a+n], "secret key") {
				v = a + len("secret ") // --secret key-abc123:key 是值的開頭,不是鍵名 secret key
			} else if m[4] == m[5] {
				i = v
				continue
			}
			if !(pwText{s: s, end: len(s)}).isFlag(a) {
				i = v
				continue
			}
		}
		if sep == ":" && strings.EqualFold(s[a:i+m[2]], "secret") && isARN(s, a) {
			i = v
			continue
		}
		if sep == "=" && s[i+m[2]-1] == '!' {
			sep = "!=" // token!=x:! 被當成鍵名後的 TypeScript 記號
		}
		if t := pwTyped.FindStringSubmatchIndex(s[v:min(len(s), v+2*pwCodeMax)]); t != nil && sep == ":" {
			v += t[2] // token: str = "值"
		}
		quote := pwString.FindString(s[v:])
		q := len(quote)
		v += q
		from := v // api_key = token = "值":token 也可能是下一個鍵名,不是 scheme
		v += len(spScheme.FindString(s[v:]))
		if spPlace.MatchString(s[v:]) {
			i = v + 1 // 網址裡可能還有 ?token=值
			continue
		}
		b := spEnd(s, v, q > 0)
		// 鍵名後的引號其實是結尾("token: " + x、["token:",1])時,後面接的是這些
		closing := q > 0 && b > v && (strings.IndexByte(",;:)]}", s[v]) >= 0 || s[v] == '+' && isConcat(s, v, b, strings.TrimLeft(quote, "bfruBFRU")))
		if val := s[v:b]; (isCredential(val) && !pwDone.MatchString(val) || isMixed(val)) && spWhole(s[b:], q > 0) && !closing && (q > 0 && !spFill.MatchString(val) ||
			q == 0 && !strings.HasSuffix(sep, "==") && sep != "!=" && !(len(val) <= spCodeMax && spCode.MatchString(val))) {
			if q == 0 {
				b = v + len(strings.TrimRight(val, ".:"))
			}
			emit(a, v, b)
			i = b
			continue
		}
		// 不是憑證:引號裡可能還有別的鍵名。沒有引號時,值裡面更短的一段也不會是,
		// 只要看結尾是不是另一個鍵名(api_key = token = "值");只退一個鍵名的長度,才不會重複掃
		if i = v; q == 0 {
			i = max(from, b-spKeyMax)
		}
	}
}

// spWords 是 spKey 鍵名的開頭。
var spWords = []string{"access", "account", "api", "auth", "encryption", "master", "private", "secret", "shared", "signing", "token"}

// spStart 回傳從 i 起第一個 spWords(不分大小寫)的位置,沒有就回 -1。
func spStart(s string, i int) int {
	for ; i < len(s); i++ {
		switch s[i] | 0x20 {
		case 'a', 'e', 'm', 'p', 's', 't':
			for _, w := range spWords {
				if w[0] == s[i]|0x20 && len(s)-i >= len(w) && strings.EqualFold(s[i:i+len(w)], w) {
					return i
				}
			}
		}
	}
	return -1
}

// spEnd 回傳值的結尾:空白、引號或反斜線;沒有引號時標點、括號與非 ASCII 的字也算(值後面接中文),別的規則留下的標記是值的一部分。
func spEnd(s string, v int, quoted bool) int {
	for {
		v = spRun(s, v, quoted)
		m := pwMark1.FindString(s[v:])
		if m == "" {
			return v
		}
		v += len(m)
	}
}

func spRun(s string, v int, quoted bool) int {
	n := strings.IndexFunc(s[v:], func(r rune) bool {
		return r <= ' ' || IsJSSpace(r) || strings.ContainsRune("\"'`\\", r) || !quoted && (r >= utf8.RuneSelf || strings.ContainsRune(",;&<>(){}[]", r))
	})
	if n < 0 {
		return len(s)
	}
	return v + n
}

// spWhole:rest 是值後面的文字。引號裡還有空白的是說明文字;沒有引號、後面接開括號的是程式碼(</p>、<br> 除外)。
func spWhole(rest string, quoted bool) bool {
	if rest == "" {
		return true
	}
	if quoted {
		r, _ := utf8.DecodeRuneInString(rest)
		return r == '\n' || r == '\r' || r > ' ' && !IsJSSpace(r)
	}
	return strings.IndexByte("([{<", rest[0]) < 0 || strings.HasPrefix(rest, "</") || strings.HasPrefix(rest, "<br")
}

// isARN:s[a:] 前面是 arn:aws:secretsmanager:區域:帳號:。
func isARN(s string, a int) bool {
	start := max(0, a-spARNMax)
	loc := spARN.FindStringIndex(s[start:a])
	return loc != nil && (start == 0 || loc[0] > 0) // 切斷的地方不算字的開頭
}

// isConcat:s[v:b] 是 + 接起來的程式碼("token: "+x+"y"),不是 base64(base64 也用 + 開頭)。
// 後面緊接成對的引號時,變數名與引號之間要有 + 或標點;同一行前面的引號都成對時,quote 是開頭,裡面就是值。
func isConcat(s string, v, b int, quote string) bool {
	val := s[v+1 : b]
	code := strings.HasSuffix(val, "+") || strings.ContainsAny(val, "()[]{},;")
	if !strings.HasPrefix(s[b:], quote) {
		return code || len(val) <= spCodeMax && spIdent.MatchString(val)
	}
	if !code {
		return false
	}
	start := max(0, v-len(quote)-spLineMax)
	line := s[start : v-len(quote)]
	nl := max(strings.LastIndexByte(line, '\n'), strings.LastIndex(line, `\n`))
	return (start == 0 || nl >= 0) && strings.Count(line[nl+1:], quote)%2 == 1
}

// isMixed:值的一段已經被別的規則當成金鑰遮掉,旁邊還有字。數字可能只在遮掉的那一段。
func isMixed(s string) bool {
	rest := spMixed.ReplaceAllString(s, "")
	return len(rest) < len(s) && strings.IndexFunc(rest, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 && spAlnum.MatchString(rest)
}

func isCredential(s string) bool {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	return len(s) >= spMin && strings.IndexFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 &&
		strings.ContainsAny(s, "0123456789") && strings.ContainsAny(s, letters) && !spNumber.MatchString(s)
}
