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
	pwType  = `[A-Za-z_][\w.]{0,40}(?:\[[\w., |\[\]]{0,60}\])?`
	pwShell = `\$(?:[A-Z_][A-Z0-9_]*|\d)`
	// pwGap 是 jsWS 去掉 \n、\r,加上 JSON 跳脫的 tab
	pwGap = `(?:[\t\v\f \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]|\\t)*`
)

var (
	// pwKey 的組:1 鍵名結尾、2 鍵名後的引號、3 分隔符號、4 沒有分隔符號時的空白(只有旗標 --password 值 與 SQL 的 PASSWORD '值' 才算)。
	// ** 是 markdown 粗體,：是全形冒號。
	pwKey = regexp.MustCompile(`(?i)(` + pwName + `)(?:(\\*["'` + "`" + `]\]?)?\??(?:\*\*)?` + pwGap + `(:=|=>|[!=]=?=|=|:|：)(?:\*\*)?` + pwGap + `|(` + pwGap + `))`)
	// pwWord:值是型別、關鍵字或說明文字
	pwWord = regexp.MustCompile(`^(?i:(?:\||^)[&*]?(?:str|string|SecretStr|bool|boolean|int|integer|number|bytes?|any|object|none|null|nil|undefined|true|false|yes|no|required|optional|empty|unset|is|to|or|and|for|with|the|your|flag|option|must|await|new)[!?]?)+$`)
	// pwRef:值是另一個放密碼的變數(new_password、newPassword、$DB_PASSWORD、:password)、shell 變數,
	// 或程式常見物件的屬性(e.target.value)。correct.horse 不算:密碼也會用點隔開
	pwRef = regexp.MustCompile(`^(?:[$:@&*]?(?:\w+\.)*(?:(?:\w*_)?(?i:` + pwName + `|pass|pw)|\w*(?:Password|Passwd|Passphrase|Pwd))|` + pwShell +
		`|[&*!]{0,2}(?:[a-z]|event|self|this|user|account|opts|options|args|params|req|request|config|cfg|conf|settings|process|form|data|props|state|input|values|credentials|creds|` + pwName + `)(?:\??\.[A-Za-z_]+)+|(?:\w+\.)+(?:value|password_hash))$`)
	// pwCode:值的開頭是函式呼叫、取元素、泛型、結構、串列、標籤、範本或格式符號。
	// 括號裡也要像程式碼才算,aB(x9Kz、Xk<9v 比較像密碼
	pwCode = regexp.MustCompile(`^(?:[&*!]{0,2}[A-Za-z_][A-Za-z_.]*(?:\((?:$|[\s)"'\\]|[\w.&*]*[(),])|\[(?:["'\\]|[\w., \[]*\])|<[\w&., \[\]<]*>|\{(?:$|[\s}]))` +
		`|\([\w.&*"' ]*[,)]|<(?:$|/?[A-Za-z][\w -]*[>\s])|\[(?:\]|["'\\]|[\w.]*[a-z0-9_][,\]])|\$[({]|\{\{|\{[\w.]*\}|%[a-z]\b)`)
	// pwTyped:有型別的預設值(password: Optional[str] = "值")。第 1 組是值的引號。
	// 型別之間只能是 |:password: Hunter2 user = "bob" 的 Hunter2 不是型別
	pwTyped = regexp.MustCompile(`^` + pwType + `(?: *\| *` + pwType + `){0,4} *= *(\\*["'` + "`" + `])`)
	// pwTemplate:引號裡整段是範本或 shell 變數
	pwTemplate = regexp.MustCompile(`^(?:\$?\{\{?[^{}]*\}\}?|\$\([^()]*\)|%[a-z]|<[A-Za-z][\w -]*>|` + pwShell + `)$`)
	// pwPath:pwd 也是目前目錄
	pwPath = regexp.MustCompile(`^(?:[/~.]|[A-Za-z]:\\)`)
	pwDone = regexp.MustCompile(`^(?:\[REDACTED(?::[a-z-]+)?\])+$`)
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
	for ; i < end; i++ {
		if s[i] != '"' {
			continue
		}
		a := i + 1
		for i = a; s[i] != '"'; i++ {
			if s[i] == '\\' {
				i++
			}
		}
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
	if m := pwTyped.FindStringSubmatchIndex(t.s[v:t.end]); m != nil && sep == ":" {
		return t.value(a, v+m[2], "=", true, isPwd)
	}
	return t.bare(a, v, isPwd)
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
	if val != "" && !pwDone.MatchString(val) && !pwTemplate.MatchString(val) && !(isPwd && pwPath.MatchString(val)) {
		t.emit(a, v, v+len(val))
	}
	return next
}

// bare 處理沒有引號的值:到空白或引號為止。引號後面緊接英數字時是值的一部分(ab"cd)。
func (t pwText) bare(a, v int, isPwd bool) int {
	if pwCode.MatchString(t.s[v:t.end]) || isPwd && pwPath.MatchString(t.s[v:t.end]) {
		return v + 1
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
	mark := strings.LastIndex(val, "[REDACTED")
	for val != "" && strings.IndexByte(",;:)}]", val[len(val)-1]) >= 0 {
		if mark >= 0 && pwDone.MatchString(val[mark:]) { // 標記的 ] 不是標點
			break
		}
		val = val[:len(val)-1]
	}
	hasText := strings.ContainsFunc(val, func(r rune) bool { return r >= 0x80 || r != '_' && isWord(r) })
	if hasText && !pwWord.MatchString(val) && !pwRef.MatchString(val) && !pwDone.MatchString(val) {
		t.emit(a, v, v+len(val))
	}
	return max(end, v+1)
}

func isAlnum(c byte) bool { return c != '_' && isWord(rune(c)) }
