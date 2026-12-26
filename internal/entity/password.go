package entity

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// password: 值、db_password = "值"、--password 值。鍵名以 password、passwd、passphrase、pwd 結尾才算,只遮值。
// 這條規則排在最後,只會比其他規則多遮。程式碼裡的型別、變數、函式呼叫不是密碼,留著模型才看得懂。

const (
	pwName  = `password|passwd|passphrase|pwd`
	pwShell = `\$(?:[A-Z_][A-Z0-9_]*|\d)`
	// pwGap 是 jsWS 去掉 \n、\r,加上 JSON 跳脫的 tab
	pwGap = `(?:[\t\v\f \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]|\\t)*`
)

var (
	// pwKey 的組:1 鍵名結尾、2 鍵名後的引號、3 分隔符號、4 沒有分隔符號時的空白(只有旗標 --password 值 與 SQL 的 PASSWORD '值' 才算)。
	// ** 是 markdown 粗體,：是全形冒號。
	pwKey    = regexp.MustCompile(`(?i)(` + pwName + `)(?:(\\*["'` + "`" + `]\]?)?\??(?:\*\*)?` + pwGap + `(:=|=>|[!=]=?=|=|:|：)(?:\*\*)?` + pwGap + `|(` + pwGap + `))`)
	pwKeyEnd = regexp.MustCompile(`(?i:` + pwName + `)$`)
	// pwWord:值是型別、關鍵字或說明文字
	pwWord = regexp.MustCompile(`^(?i:(?:\||^)[&*]?(?:(?:string|int|boolean)[!?]?|str|SecretStr|bool|integer|number|bytes?|any|object|none|null|nil|undefined|true|false|yes|no|required|optional|empty|unset|is|to|or|and|for|with|the|your|flag|option|must|await|new))+$`)
	// pwRef:值是另一個放密碼的變數(new_password、newPassword、$DB_PASSWORD、:password)、shell 變數,
	// 或程式常見物件的屬性(e.target.value)。correct.horse 不算:密碼也會用點隔開
	pwRef = regexp.MustCompile(`^(?:[$:@&*]?(?:\w+\.)*(?:(?:\w*_)?(?i:` + pwName + `|pass|pw)|\w*(?:Password|Passwd|Passphrase|Pwd))|` + pwShell +
		`|[&*!]{0,2}(?:[a-z]|event|self|this|user|account|opts|options|args|params|req|request|config|cfg|conf|settings|process|form|data|props|state|input|values|credentials|creds|` + pwName + `)(?:\??\.[A-Za-z_]+)+|(?:\w+\.)+(?:value|password_hash))$`)
	// pwTyped:型別後面接預設值(str | None = "值"、Optional[str] = b"值")。第 1 組是值的引號
	pwTyped = regexp.MustCompile(`^[\w.&*?\[\], |]{1,100}?= *[bfru]?(\\*["'` + "`" + `])`)
	// pwIdent:括號前面可以有的名稱
	pwIdent = regexp.MustCompile(`^(?:[&*!]{0,2}\$?[A-Za-z_][\w.]*|%[a-z]\b|\$)?`)
	// pwTemplate:引號裡整段是範本或 shell 變數
	pwTemplate = regexp.MustCompile(`^(?:\$?\{\{?[^{}]*\}\}?|\$\([^()]*\)|%[a-z]|<[A-Za-z][\w -]*>|` + pwShell + `)$`)
	// pwPath:pwd 也是目前目錄
	pwPath  = regexp.MustCompile(`^(?:[/~.]|[A-Za-z]:\\)`)
	pwMark1 = regexp.MustCompile(`^\[REDACTED(?::[a-z-]+)?\]`)
	pwDone  = regexp.MustCompile(`^(?:\[REDACTED(?::[a-z-]+)?\])+$`)
)

// findPassword 依序回報每個密碼:[a:v) 保留,[v:b) 是要遮的值。
// 合法 JSON(整段或單獨一行)逐個字串找,值不超出字串,也不切斷跳脫,遮完仍是合法 JSON。
func findPassword(s string, emit func(a, v, b int)) {
	if !pwKey.MatchString(s) {
		return
	}
	if json.Valid([]byte(s)) {
		pwJSON(s, 0, len(s), emit)
		return
	}
	for a := 0; a < len(s); {
		b := indexFrom(s, a, '\n')
		if json.Valid([]byte(s[a:b])) {
			pwJSON(s, a, b, emit)
		} else {
			pwText{s, a, b, false, emit}.scan()
		}
		a = b + 1
	}
}

func pwJSON(s string, i, end int, emit func(a, v, b int)) {
	under := false // 前一個字串是密碼的鍵名,等它的值
	for ; i < end; i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n', ':':
			continue
		case '"':
		default:
			under = false
			continue
		}
		a := i + 1
		for i = a; s[i] != '"'; i++ {
			if s[i] == '\\' {
				i++
			}
		}
		next := i + 1
		for next < end && strings.IndexByte(" \t\r\n", s[next]) >= 0 {
			next++
		}
		isKey := next < end && s[next] == ':'
		if under && !isKey {
			// json-secret 停在值裡跳脫過的引號,剩下的在這裡一起遮
			if val := s[a:i]; val != "" && !pwDone.MatchString(val) && !pwTemplate.MatchString(val) {
				emit(a, a, i)
			}
			under = false
			continue
		}
		under = isKey && pwKeyEnd.MatchString(s[max(a, i-16):i])
		pwText{s, a, i, true, emit}.scan()
	}
}

// pwText 是一行文字,或一個 JSON 字串的內容(inJSON,換行與引號是跳脫)s[start:end]。
type pwText struct {
	s          string
	start, end int
	inJSON     bool
	emit       func(a, v, b int)
}

func (t pwText) scan() {
	for i := t.start; i < t.end; {
		m := pwKey.FindStringSubmatchIndex(t.s[i:t.end])
		if m == nil {
			return
		}
		a, v := i+m[0], i+m[1]
		isPwd := m[3]-m[2] == len("pwd")
		switch {
		case m[6] >= 0:
			i = t.value(a, v, t.s[i+m[6]:i+m[7]], m[4] >= 0, isPwd)
		case m[8] < m[9] && (v < t.end && t.s[v] == '\'' || t.isFlag(a)):
			i = t.value(a, v, "", false, isPwd)
		default:
			i = v
		}
	}
}

// isFlag:鍵名是 --password、--db-password 這種命令列旗標。只往前看 64 bytes,旗標不會更長。
func (t pwText) isFlag(a int) bool {
	name := t.s[max(t.start, a-64):a]
	name = name[len(strings.TrimRightFunc(name, func(r rune) bool { return r == '-' || isWord(r) })):]
	return strings.HasPrefix(name, "-") || strings.Contains(name, "--")
}

// char 回傳 s[i] 開始的一個字(JSON 跳脫算一個)與長度。只分得出空白、換行、引號、反斜線,其他字回什麼都一樣。
func (t pwText) char(i int) (byte, int) {
	if !t.inJSON || t.s[i] != '\\' {
		return t.s[i], 1
	}
	switch c := t.s[i+1]; c {
	case 'n', 'r':
		return '\n', 2
	case 't', 'b', 'f':
		return ' ', 2
	case 'u':
		return 'u', 6
	default:
		return c, 2
	}
}

// value 處理從 v 開始的值,回傳接著從哪裡找。
func (t pwText) value(a, v int, sep string, keyQuoted, isPwd bool) int {
	i, slashes := v, 0
	for i < t.end {
		c, w := t.char(i)
		if c == '\\' {
			slashes++
			i += w
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			return t.quoted(a, v, i+w, c, slashes, keyQuoted, isPwd)
		}
		break
	}
	// 比較(password == other)只有引號裡的值才算
	if v == t.end || strings.HasPrefix(sep, "!") || strings.HasPrefix(sep, "==") {
		return v
	}
	return t.bare(a, v, sep, isPwd)
}

// quoted 處理引號裡的值,v 是引號之後。開頭的引號前有 slashes 個反斜線,結尾的也要一樣多;更多的是值裡跳脫過的引號。
func (t pwText) quoted(a, open, v int, q byte, slashes int, keyQuoted, isPwd bool) int {
	closer := v == t.end
	if !closer {
		c, _ := t.char(v)
		closer = strings.IndexByte(" \t\r\n),;+]}>", c) >= 0
	}
	// getpass("Password: ") 的引號是提示文字的結尾:鍵名前面有一個沒配對的引號。只往前看 200 bytes
	if closer && !keyQuoted {
		before := t.s[max(t.start, a-200):a]
		if strings.Count(before, string(q))%2 == 1 {
			return v
		}
	}
	end, next, run := t.end, t.end, 0
	for i := v; i < t.end; {
		c, w := t.char(i)
		if c == '\n' {
			end, next = i, i
			break
		}
		if c == q && (run == slashes || slashes == 0 && run%2 == 0) {
			if slashes == 0 && i+w < t.end {
				if c2, w2 := t.char(i + w); c2 == q { // 連續兩個是跳脫(SQL 的 it''s),或三個引號的字串
					i += w + w2
					run = 0
					continue
				}
			}
			next = i + w
			end = i - slashes*len(`\`)
			if t.inJSON {
				end -= slashes * len(`\`)
			}
			break
		}
		if c == '\\' {
			run++
		} else {
			run = 0
		}
		i += w
	}
	val := strings.TrimRight(t.s[v:end], " \t\r")
	if val != "" && !pwDone.MatchString(val) && !pwTemplate.MatchString(val) && !(val[0] == '$' && pwRef.MatchString(val)) && !(isPwd && pwPath.MatchString(val)) {
		t.emit(a, v, v+len(val))
	}
	return next
}

// bare 處理沒有引號的值:到空白或引號為止。引號後面緊接英數字時是值的一部分(ab"cd)。
func (t pwText) bare(a, v int, sep string, isPwd bool) int {
	if isPwd && pwPath.MatchString(t.s[v:t.end]) {
		return v
	}
	if t.isCode(v) {
		return t.typed(a, v, sep)
	}
	end, slash := v, v // slash:結尾連續反斜線的開頭
	for end < t.end {
		c, w := t.char(end)
		if r, _ := utf8.DecodeRuneInString(t.s[end:t.end]); c == ' ' || c == '\n' || IsJSSpace(r) {
			break
		}
		if (c == '"' || c == '\'' || c == '`') && (end+w >= t.end || !isAlnum(t.s[end+w])) {
			end = slash
			break
		}
		end += w
		if c != '\\' {
			slash = end
		}
	}
	val := t.s[v:end]
	keep := 0 // 標記的 ] 不是標點
	if i := strings.LastIndex(val, "[REDACTED"); i >= 0 {
		if m := pwMark1.FindStringIndex(val[i:]); m != nil {
			keep = i + m[1]
		}
	}
	for len(val) > keep && strings.IndexByte(",;:)}]", val[len(val)-1]) >= 0 {
		val = val[:len(val)-1]
	}
	hasText := strings.ContainsFunc(val, func(r rune) bool { return r >= 0x80 || r != '_' && isWord(r) })
	if !hasText || pwDone.MatchString(val) {
		return max(end, v)
	}
	if pwWord.MatchString(val) || pwRef.MatchString(val) {
		return t.typed(a, v, sep)
	}
	t.emit(a, v, v+len(val))
	return end
}

// typed:沒遮的值是型別時,後面的預設值才是密碼。沒有就從 v 接著找:值裡可能還有鍵名(password => password === "值")。
func (t pwText) typed(a, v int, sep string) int {
	if m := pwTyped.FindStringSubmatchIndex(t.s[v:t.end]); m != nil && sep == ":" {
		return t.value(a, v+m[2], "=", true, false)
	}
	return v
}

// pwCodeMax:括號最多往後看多遠。
const pwCodeMax = 300

// isCode:值是函式呼叫、取元素、泛型、結構、串列、標籤、範本或格式符號。要整個像程式碼:
// 括號成對,後面不能緊接別的字(aB(x9Kz、Summer(2024)! 是密碼)。一行寫不完的呼叫,行尾要是開括號或逗號。
func (t pwText) isCode(v int) bool {
	s := t.s[v:min(t.end, v+pwCodeMax)]
	i := pwIdent.FindStringIndex(s)[1]
	if s[0] == '%' && i > 0 {
		return true
	}
	if i == len(s) || strings.IndexByte("([{<", s[i]) < 0 || strings.HasPrefix(s[i:], "[REDACTED") {
		return false
	}
	tag := i == 0 && s[0] == '<'
	if s[i] == '<' && !(i+1 < len(s) && (isAlpha(s[i+1]) || tag && s[i+1] == '/')) {
		return false
	}
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '(', '[', '{', '<':
			depth++
		case ')', ']', '}', '>':
			depth--
		case ' ':
			if s[i] == '<' && !tag && s[j-1] != ',' {
				return false
			}
		case '\n':
			return false
		}
		if depth == 0 {
			s = s[j+1:]
			return s == "" || s[0] <= ' ' || strings.IndexByte("\"'`\\,;:.()[]{}<>+|&@/?=", s[0]) >= 0 || strings.HasSuffix(t.s[v:v+j+1], "[]")
		}
	}
	if nl := strings.Index(s, `\n`); t.inJSON && nl >= 0 {
		s = s[:nl]
	}
	s = strings.TrimRight(s, " \t\r")
	return strings.IndexByte("([{,", s[len(s)-1]) >= 0
}

func isAlpha(c byte) bool { return c != '_' && isWord(rune(c)) && !isDigit(rune(c)) }

func isAlnum(c byte) bool { return c != '_' && isWord(rune(c)) }
