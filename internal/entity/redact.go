package entity

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Best-effort 字串遮蔽:擋掉私鑰、env 秘密、連線字串帳密、Authorization header、API token、email 這類「值」(不動識別字)。

// RedactPattern 是一條遮蔽規則。Replace 可用 $1..$9 引用捕獲組(未參與的組展開成空字串)。
// 每條規則是一個正規式;Go 的 RE2 沒有 lookaround,有用到的規則改由 rule 補上 Go 程式碼。
type RedactPattern struct {
	Name    string
	Replace string
	rule    lookRule
	byJSON  func(inJSON func(i int) bool) lookRule // 有設時取代 rule:規則要知道某個位置在不在合法 JSON 裡
}

// NewRedactPattern 建立沒有 lookaround 的規則(呼叫端自訂規則用;expr 是 RE2 語法)。
// RE2 的 \s 只認 ASCII 空白,JS 的 \s 還含 Unicode 空白:要照 JS 語意,空白要自己列成字元集
// `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`(內建規則用的 jsWS)。
func NewRedactPattern(name, expr, replace string) RedactPattern {
	return RedactPattern{Name: name, Replace: replace, rule: newLookRule(expr, nil, nil)}
}

func isEnvName(r rune) bool { return r >= 'A' && r <= 'Z' || isDigit(r) || r == '_' }

func isSchemeChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || isDigit(r) || r == '+' || r == '.' || r == '-'
}

var envKeywords = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD"}

// envBefore 取代原式的 (?<![A-Z0-9_])(?=[A-Z0-9_]*(?:KEY|TOKEN|SECRET|PASSWORD|PASSWD)):
// 起點前一字元不能是名稱字元(所以起點一定是整段名稱的開頭);lookahead 裡的關鍵字字元本身也是名稱字元,
// 所以「這段名稱(到第一個非名稱字元為止)含關鍵字」與原 lookahead 等價。每段名稱只掃一次;
// 規則用錨定模式,關鍵字不中就不跑 RE2(見 lookRule.anchored)。
func envBefore(s string, i int) bool {
	if r, _, ok := prevRune(s, i); ok && isEnvName(r) {
		return false
	}
	end := i
	for end < len(s) && isEnvName(rune(s[end])) {
		end++
	}
	name := s[i:end]
	for _, k := range envKeywords {
		if strings.Contains(name, k) {
			return true
		}
	}
	return false
}

// connBefore 取代 (?<![a-zA-Z0-9+.-]):scheme 只能從整段 scheme 字元的開頭算起,避免從每個字母重掃(二次方)。
func connBefore(s string, i int) bool {
	r, _, ok := prevRune(s, i)
	return !ok || !isSchemeChar(r)
}

func isWord(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || isDigit(r) || r == '_'
}

// emailEscape 是 [A-Za-z0-9._%+-] 寫成 JSON 的 \u 跳脫。
const emailEscape = `\\u00(?:2[5bBdDeE]|3[0-9]|[46][1-9a-fA-F]|[57][0-9aA]|5[fF])`

// email 規則:需有 @ 與帶 TLD 的 domain,故 email_verified 這種欄名不會命中。
// 後面緊接底線(a@b.com_bak)也算結尾。底線放在 la2 組,不吃掉:緊接著的下一個 email(a@b.com_c@d.com)要從底線開始找。
// 網域後面直接黏著 GitHub 的 token 時停在它前面,留給 github-token 規則:當成網域結尾的話,會吃掉 ghp 而露出剩下的部分。
var emailRE = regexp.MustCompile(`(?:[A-Za-z0-9._%+-]|` + emailEscape + `)+@[A-Za-z0-9.-]+\.(?:[A-Za-z]*(?P<la>gh[pousr]_[A-Za-z0-9]{36,})|[A-Za-z]{2,}(?P<la2>\b|_))`)

// emailRule:\b、\n 只有在合法 JSON 裡才是跳脫;純文字的 CORP\bob@corp.com,b 是帳號的一部分。inJSON(i) 回答 s[i] 在不在合法 JSON 裡。
func emailRule(inJSON func(i int) bool) lookRule {
	return lookRule{re: emailRE, la: 1,
		before: func(s string, i int) bool {
			if inJSON(i) {
				return emailBeforeJSON(s, i)
			}
			return emailBefore(s, i)
		},
		skipAt: func(s string, i int) int {
			if inJSON(i) {
				return skipEmail(s, i)
			}
			return skipPunct(s, i)
		},
	}
}

// jsonLines 回報 doc 的第 i 個位元組那一行是不是合法 JSON(JSONL)。整段是 JSON 的情況由呼叫端先排除。
// 要拿原文問:前面的規則或金鑰遮過之後,JSON 可能已經解析不了。一行只驗一次,所以 i 要大致遞增。
func jsonLines(doc string) func(i int) bool {
	start, end, valid := 0, -1, false
	return func(i int) bool {
		if i < start || i > end {
			start = strings.LastIndexByte(doc[:i], '\n') + 1
			end = indexFrom(doc, i, '\n')
			valid = json.Valid([]byte(doc[start:end]))
		}
		return valid
	}
}

// emailBefore 取代開頭的 \b,另外收底線:前一個 email 停在底線前時,下一個從底線開始。
// 帳號的字寫成跳脫(\u0061)時從反斜線開始,整個跳脫一起遮;反斜線本身被跳脫(\\u0061)就不是。
func emailBefore(s string, i int) bool {
	if s[i] == '\\' {
		return jsonEscapeEnd(s, i+1) > 0
	}
	r, _, ok := prevRune(s, i)
	return s[i] == '_' || (ok && isWord(r)) != isWord(rune(s[i]))
}

// emailBeforeJSON 另外看 JSON 跳脫(\n、\u003c):跳脫的字母不算帳號,吃掉它 JSON 就解析不了;跳脫之後可以是起點。
func emailBeforeJSON(s string, i int) bool {
	if jsonEscapeEnd(s, i) > 0 {
		return false
	}
	return i >= 2 && jsonEscapeEnd(s, i-1) == i || i >= 6 && jsonEscapeEnd(s, i-5) == i || emailBefore(s, i)
}

// skipPunct 回傳 emailBefore 不成立時下一個可能的起點:整段標點之後。
// 不用 skipRun:它會多跳一個字元,那個字元正好是下一個起點。
func skipPunct(s string, i int) int {
	return i + max(1, len(s[i:])-len(strings.TrimLeft(s[i:], ".%+-")))
}

// skipEmail 是 emailBeforeJSON 用的:起點是跳脫時,下一個是跳脫的結尾。
func skipEmail(s string, i int) int {
	if end := jsonEscapeEnd(s, i); end > 0 {
		return end
	}
	return skipPunct(s, i)
}

// jsonEscapeEnd:s[i] 是 JSON 跳脫裡反斜線後的字母時,回傳跳脫的結尾,否則 0。
// \n@functools.lru_cache 因此不算 email:那是換行加 decorator。
func jsonEscapeEnd(s string, i int) int {
	end := i + 1
	switch s[i] {
	case 'b', 'f', 'n', 'r', 't':
	case 'u':
		end = i + 5
		if end > len(s) || strings.Trim(s[i+1:end], "0123456789abcdefABCDEF") != "" {
			return 0
		}
	default:
		return 0
	}
	slashes := i - len(strings.TrimRight(s[:i], `\`))
	if slashes%2 == 0 {
		return 0
	}
	return end
}

// DefaultRedactPatterns 回預設規則的複本。
func DefaultRedactPatterns() []RedactPattern { return slices.Clone(defaultRedactPatterns) }

// defaultRedactPatterns:起始保守集合。順序有意義:先處理整段結構(私鑰、env、auth header、連線字串),
// 再處理單值(token、email),避免後者把前者切半。
// 工具結果是 JSON 序列化後才遮蔽,所以 private-key、env-secret 要對得到跳脫後的字串(\n 字面、引號)。
// 凡是原式寫 \s 的地方都換成 jsWS(見 js.go);(?s:.) 等同 JS 的 [\s\S]。
var defaultRedactPatterns = []RedactPattern{
	// 中間可含真換行或 JSON 跳脫的 \n;沒有 END(輸出被截斷)就從 BEGIN 遮到字串尾
	NewRedactPattern("private-key",
		`-----BEGIN [A-Z ]*PRIVATE KEY-----(?:(?s:.)*?-----END [A-Z ]*PRIVATE KEY-----|(?s:.)*$)`,
		"[REDACTED:private-key]"),
	{
		// NAME=value:保留名稱,只遮值。lookbehind 與 lookahead 由 envBefore 處理(見上)。
		// 值可為單引號整段、雙引號包住(原樣或 JSON 跳脫的 \"),或未加引號(在空白、引號、反斜線處結束,
		// 但引號後緊接字母數字視為值的一部分,如 ab"cd)。
		Name:    "env-secret",
		Replace: "$1[REDACTED:env]",
		rule: newAnchoredRule(`([A-Z0-9_]+[`+jsWS+`]*=[`+jsWS+`]*)(?:'[^']*'|\\?"[^"\\]*\\?"|[^`+jsWS+`"\\]+(?:"[A-Za-z0-9_][^`+jsWS+`"\\]*)*)`,
			envBefore, isEnvName),
	},
	// JSON 鍵值:鍵名(不分大小寫)以 key / token / secret / password / passwd / pwd 結尾,值是字串 → 保留鍵名,只遮值。
	// 工具結果先 JSON 序列化才遮蔽,{"password":"x"}、{"apiKey":"x"} 這種 env-secret(NAME=值)對不到。
	// 只認結尾,max_tokens、keyboard 這類鍵不誤遮。引號可帶反斜線:工具回的字串裡又包 JSON 時會再跳脫一次。
	NewRedactPattern("json-secret",
		`(?i)(\\?"[A-Za-z0-9_.-]*(?:key|token|secret|password|passwd|pwd)\\?"[ \t]*:[ \t]*\\?")(?:[^"\\]|\\[^"])+`,
		"$1[REDACTED:json-secret]"),
	{Name: "auth-header", Replace: "$1[REDACTED:auth-header]", rule: lookRule{find: findAuth}},
	{
		// scheme://user:pass@host → 保留 scheme 與 host,只遮帳密
		Name:    "conn-string-credentials",
		Replace: "$1[REDACTED:credentials]@",
		rule:    newLookRule(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^`+jsWS+`:/@]+:[^`+jsWS+`:/@]+@`, connBefore, isSchemeChar),
	},
	NewRedactPattern("jwt", `eyJ[\w-]+\.[\w-]+\.[\w-]+`, "[REDACTED:jwt]"),
	NewRedactPattern("slack-token", `xox[abprs]-[\w-]{10,}`, "[REDACTED:slack-token]"),
	// 必須在 openai-key 之前,否則 sk-ant- 會被當 openai 風格吃掉
	NewRedactPattern("anthropic-key", `sk-ant-[\w-]{16,}`, "[REDACTED:api-key]"),
	// OpenAI 風格 sk-/sk-proj- token
	NewRedactPattern("openai-key", `\bsk-(?:proj-)?[A-Za-z0-9_-]{16,}\b`, "[REDACTED:api-key]"),
	// GitHub token:ghp_/gho_/ghu_/ghs_/ghr_ + 36+ 字元
	NewRedactPattern("github-token", `\bgh[pousr]_[A-Za-z0-9]{36,}\b`, "[REDACTED:api-key]"),
	NewRedactPattern("aws-access-key-id", `\bAKIA[0-9A-Z]{16}\b`, "[REDACTED:api-key]"),
	NewRedactPattern("gemini-key", `AIza[0-9A-Za-z_-]{35}`, "[REDACTED:gemini-key]"),
	{Name: "email", Replace: "[REDACTED:email]", byJSON: emailRule},

	// 以下補上面漏掉的:\b 把底線當成字的一部分,x_ghp_…、AKIA…_old 對不到。
	// 一定要放在最後,不能直接放寬上面的規則:放寬的規則先跑,會把別條要整段遮的內容切半
	// (Gemini 金鑰含 _sk-、email 帳號含 ghp_…),露出剩下的部分。
	// 只多認底線與 JSON 跳脫(\n 的 n 也是 \w);完全不設邊界的話,task-…、disk-… 會誤遮。前綴用 $1 寫回,才認得出它是不是設定金鑰的一部分
	NewRedactPattern("openai-key", `(_|\\(?:[bfnrt]|u[0-9a-fA-F]{4}))sk-(?:proj-)?[A-Za-z0-9_-]{16,}`, "$1[REDACTED:api-key]"),
	// 前綴夠特別,前後都不設邊界
	// (?:_…)*:token 黏著 token 時,前一個會吃掉後一個的 ghp,剩下的 _… 也要遮
	NewRedactPattern("github-token", `gh[pousr]_[A-Za-z0-9]{36,}(?:_[A-Za-z0-9]{36,})*`, "[REDACTED:api-key]"),
	NewRedactPattern("aws-access-key-id", `AKIA[0-9A-Z]{16}`, "[REDACTED:api-key]"),
	// 依鍵名遮的兩條(password: 值、client_secret: 值)排在最後,只會比上面的規則多遮
	{Name: "password", Replace: "$1[REDACTED:password]", rule: lookRule{find: findPassword}},
	{Name: "secret", Replace: "$1[REDACTED:secret]", rule: lookRule{find: findSecretPair}},
}

// RedactCount 是純函式:依序套用 patterns 後回傳新字串與命中筆數。nil = 預設規則,再加上整行遮(authLines)。
func RedactCount(text string, patterns []RedactPattern) (string, int) {
	if patterns == nil {
		if line := authLines(text); line != nil {
			out, org, n := redactOrigins(text, text, appendRange(make([]int, 0, len(text)), 0, len(text)), nil, nil)
			out, lines := hideAuthLines(out, org, line)
			return out, n + lines
		}
	}
	out, _, n := redactOrigins(text, text, nil, nil, patterns)
	return out, n
}

// RedactWith 同時做規則遮蔽與設定金鑰的遮蔽。規則跑兩次,遮掉的原文取聯集:
//   - 在原文上跑:金鑰沒先被換掉,"pass" 在 "password" 裡也不會把鍵名切壞;
//     整段都是金鑰的匹配不算命中、也不換(金鑰本身長得像 token 時交給金鑰遮蔽整段換掉,不留尾巴)。
//   - 在金鑰先換成 [REDACTED] 的文字上跑:金鑰含規則的停止字元(空白、引號、:)時,規則不會停在金鑰中間,
//     金鑰後面的值也遮得到。
//
// 輸出以第一次的結果為底,再把「是金鑰」或「第二次被遮掉」的原文位元組,每段連續的換成一個 [REDACTED]。
// 回傳的命中數是第一次的規則命中數;第一次沒命中時改算第二次多遮掉的原文段數(金鑰本身不算)。
// 原文沒有任何金鑰時結果與 RedactCount(text, nil) 相同。
func RedactWith(text string, secrets SecretRedactor) (string, int) {
	spans := secrets.spans(text)
	if len(spans) == 0 {
		return RedactCount(text, nil)
	}
	isKey := make([]bool, len(text))
	for _, sp := range spans {
		for i := sp.start; i < sp.end; i++ {
			isKey[i] = true
		}
	}
	// 第二次:金鑰換成沒有來源的 [REDACTED],其他位元組記著原文位置
	var rb strings.Builder
	var rorg []int
	last := 0
	for _, sp := range spans {
		rb.WriteString(text[last:sp.start])
		rorg = appendRange(rorg, last, sp.start)
		rb.WriteString("[REDACTED]")
		for range len("[REDACTED]") {
			rorg = append(rorg, -1)
		}
		last = sp.end
	}
	rb.WriteString(text[last:])
	rorg = appendRange(rorg, last, len(text))
	_, rorg, _ = redactOrigins(text, rb.String(), rorg, nil, nil)
	kept := make([]bool, len(text))
	for _, o := range rorg {
		if o >= 0 {
			kept[o] = true
		}
	}

	out, org, n := redactOrigins(text, text, appendRange(nil, 0, len(text)), isKey, nil)
	if n == 0 {
		// 第一次沒命中:第二次多遮掉的原文(不是金鑰、第一次留著)每段連續的算一筆,才會寫稽核
		keptA := make([]bool, len(text))
		for _, o := range org {
			if o >= 0 {
				keptA[o] = true
			}
		}
		for o, in := 0, false; o < len(text); o++ {
			extra := !isKey[o] && !kept[o] && keptA[o]
			if extra && !in {
				n++
			}
			in = extra
		}
	}
	hide := func(i int) bool { o := org[i]; return o >= 0 && (isKey[o] || !kept[o]) }
	line := authLines(text)
	var b strings.Builder
	var no []int // 只有整行遮要用
	for i := 0; i < len(out); {
		if !hide(i) {
			b.WriteByte(out[i])
			if line != nil {
				no = append(no, org[i])
			}
			i++
			continue
		}
		for i < len(out) && hide(i) {
			i++
		}
		b.WriteString("[REDACTED]")
		for range len("[REDACTED]") {
			if line != nil {
				no = append(no, -1)
			}
		}
	}
	if line != nil {
		out, lines := hideAuthLines(b.String(), no, line)
		return out, n + lines
	}
	return b.String(), n
}

func appendRange(org []int, from, to int) []int {
	for i := from; i < to; i++ {
		org = append(org, i)
	}
	return org
}

// redactOrigins 是規則遮蔽的主迴圈。org 非 nil 時與 text 等長,記每個位元組在原文的位置(-1 = 沒有來源):
// 複製的文字與展開的組保留各自的來源,規則的替代文字沒有來源。isKey 非 nil 時,每個位元組都來自金鑰的匹配跳過。
// doc 是原文,org 的位置指向它。
func redactOrigins(doc, text string, org []int, isKey []bool, patterns []RedactPattern) (string, []int, int) {
	if patterns == nil {
		patterns = defaultRedactPatterns
	}
	inJSON := func(int) bool { return true }
	// 沒有反斜線就沒有跳脫;整段是 JSON 時每個位置答案都一樣。這兩種都不用記原文的位置。
	if strings.Contains(text, "@") && strings.Contains(text, `\`) && !json.Valid([]byte(doc)) {
		inJSON = jsonLines(doc)
		if org == nil {
			org = appendRange(make([]int, 0, len(text)), 0, len(text))
		}
	}
	out, count := text, 0
	for _, p := range patterns {
		var b strings.Builder
		var no []int
		last, hit := 0, false
		src, so := out, org
		rule := p.rule
		if p.byJSON != nil {
			rule = p.byJSON(func(i int) bool { return so == nil || so[i] < 0 || inJSON(so[i]) })
		}
		rule.each(src, func(m []int) {
			if isKey != nil && allKey(so[m[0]:m[1]], isKey) {
				return
			}
			count++
			hit = true
			b.WriteString(src[last:m[0]])
			if so != nil {
				no = append(no, so[last:m[0]]...)
			}
			no = expandOrigins(&b, no, p.Replace, src, so, m)
			last = m[1]
		})
		if hit {
			b.WriteString(src[last:])
			out = b.String()
			if so != nil {
				org = append(no, so[last:]...)
			}
		}
	}
	return out, org, count
}

func allKey(org []int, isKey []bool) bool {
	for _, o := range org {
		if o < 0 || !isKey[o] {
			return false
		}
	}
	return true
}

// Redact 只回字串。
func Redact(text string) string {
	s, _ := RedactCount(text, nil)
	return s
}

// expandOrigins 展開 $1..$9(只認一位數)寫進 b;so 非 nil 時,組的文字帶著原本的來源,其他文字沒有來源(-1)。
func expandOrigins(b *strings.Builder, no []int, tmpl, src string, so []int, m []int) []int {
	lit := 0
	flush := func(i int) {
		b.WriteString(tmpl[lit:i])
		if so != nil {
			for range i - lit {
				no = append(no, -1)
			}
		}
	}
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] == '$' && i+1 < len(tmpl) && isDigit(rune(tmpl[i+1])) {
			flush(i)
			n := int(tmpl[i+1] - '0')
			if 2*n+1 < len(m) && m[2*n] >= 0 {
				b.WriteString(src[m[2*n]:m[2*n+1]])
				if so != nil {
					no = append(no, so[m[2*n]:m[2*n+1]]...)
				}
			}
			i++
			lit = i + 1
		}
	}
	flush(len(tmpl))
	return no
}

// minBareToken:從 "<scheme> <token>" 拆出的 token 至少這麼長才另外比對;太短的片段會把一般文字誤遮。
const minBareToken = 8

// SecretReplacer 回把 secrets 裡每個值(不論長短)換成 [REDACTED] 的 SecretRedactor;空字串略過。
// 值是 "<scheme> <token>"(第一個空白前非空,例如 "Bearer sk-…")時,第一個空白之後的部分(去頭尾空白)
// 至少 minBareToken bytes 也一起比對:對方常只回顯 token 本身。
// 重疊的比對合併成一段(相鄰的也是):一個金鑰是另一個的一部分,或兩個金鑰頭尾重疊時,
// 整段換成一個 [REDACTED],不會留下尾巴。只換完全相同的字串。
func SecretReplacer(secrets []string) SecretRedactor {
	return newSecretRedactor(secretBases(secrets))
}

// SecretReplacerWithForm 同 SecretReplacer,另外比對每個字串(完整值與 token)經 form 轉換後的形式,
// 例如 JSON 跳脫(工具結果是在 JSON 上遮)或 Go %q 跳脫(Go 的 HTTP 解析錯誤用 %q 引用伺服器送來的位元組)。
// token 依原值切出與量長度,不是從轉換後的字串切。
func SecretReplacerWithForm(secrets []string, form func(string) string) SecretRedactor {
	s := secretBases(secrets)
	for _, v := range slices.Clone(s) {
		s = append(s, form(v))
	}
	return newSecretRedactor(s)
}

// GoQuoted 是 strconv.Quote 去掉外層引號,給 SecretReplacerWithForm 用。
func GoQuoted(v string) string {
	q := strconv.Quote(v)
	return q[1 : len(q)-1]
}

// secretBases:每個值本身,加上 "<scheme> <token>" 形式裡至少 minBareToken bytes 的 token。
func secretBases(secrets []string) []string {
	s := slices.Clone(secrets)
	for _, v := range secrets {
		if scheme, tok, ok := strings.Cut(v, " "); ok && scheme != "" {
			if tok = strings.TrimSpace(tok); len(tok) >= minBareToken {
				s = append(s, tok)
			}
		}
	}
	return s
}

func newSecretRedactor(s []string) SecretRedactor {
	s = slices.DeleteFunc(s, func(v string) bool { return v == "" })
	slices.Sort(s)
	return SecretRedactor{vals: slices.Compact(s)}
}

// SecretRedactor 由 SecretReplacer 建立,把金鑰值換成 [REDACTED]。
type SecretRedactor struct{ vals []string }

// ContainsFold 回報 s 是否含任何一個值(不分大小寫)。用在 header 名稱這類會被正規化大小寫的地方。
func (r SecretRedactor) ContainsFold(s string) bool {
	s = strings.ToLower(s)
	for _, v := range r.vals {
		if strings.Contains(s, strings.ToLower(v)) {
			return true
		}
	}
	return false
}

type secretSpan struct{ start, end int }

// spans 找出每個值在 text 的所有出現位置(起點重疊的也算),合併重疊或相鄰的區間,依起點排序。
func (r SecretRedactor) spans(text string) []secretSpan {
	var spans []secretSpan
	for _, v := range r.vals {
		for i := 0; ; {
			j := strings.Index(text[i:], v)
			if j < 0 {
				break
			}
			st, en := i+j, i+j+len(v)
			// 同一個值的起點遞增、長度相同,先就地合併,大量重複時區間數不會暴增
			if n := len(spans); n > 0 && spans[n-1].end >= st && spans[n-1].start <= st {
				spans[n-1].end = max(spans[n-1].end, en)
			} else {
				spans = append(spans, secretSpan{st, en})
			}
			i = st + 1
		}
	}
	slices.SortFunc(spans, func(a, b secretSpan) int { return a.start - b.start })
	var merged []secretSpan
	for _, sp := range spans {
		if n := len(merged); n > 0 && sp.start <= merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, sp.end)
		} else {
			merged = append(merged, sp)
		}
	}
	return merged
}

// Replace 只做金鑰遮蔽:每段合併後的出現位置換成一個 [REDACTED]。要同時做規則遮蔽時用 RedactWith,不要先 Replace 再 Redact。
func (r SecretRedactor) Replace(text string) string {
	var b strings.Builder
	last := 0
	for _, sp := range r.spans(text) {
		b.WriteString(text[last:sp.start])
		b.WriteString("[REDACTED]")
		last = sp.end
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

var plainName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// RedactName 遮識別名稱(工具、agent 名稱)。符合命名規則的值只跑一般規則,不套用 authorization 整行遮,
// 否則名稱含這個字的工具在稽核裡查不到是哪一個;沒有空白與冒號,帶不了 header 的值。其他值照 Redact 遮。
func RedactName(name string) string {
	if !plainName.MatchString(name) {
		return Redact(name)
	}
	s, _ := RedactCount(name, defaultRedactPatterns)
	return s
}
