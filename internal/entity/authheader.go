package entity

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// authKey:鍵名以 authorization 結尾,前面是底線、連字號或非英數字(HTTP_AUTHORIZATION、Proxy-Authorization)。
const authKey = "authorization"

// authLiteral:完整的 JSON 常值或數字,後面就是值的結尾。換掉就不是合法 JSON。
var authLiteral = regexp.MustCompile(`(?i)^(true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?)` +
	`(?:[` + jsWS + `]*(?:[,}\]]|\z)|[ \t]*(?:[\r\n]|\\+[nr]))`)

// strPrefix:程式語言的字串前綴(Python 的 b"…"、f"…")。
var strPrefix = regexp.MustCompile(`^(?i:[bfru]{1,2})(\\*["'])`)

// jsonEscapeTail:前文以 JSON 跳脫結尾。\nAuthorization 的 n 是換行,不是前一個字。
var jsonEscapeTail = regexp.MustCompile(`\\(?:[bfnrt]|u[0-9a-fA-F]{4})$`)

// findAuthValues 依序回報每個 Authorization 類標頭的值 s[a:b]。引號有層次(JSON 字串裡的 \"、JSON 包 JSON 的 \\\"),
// 正規式數不了,所以用掃描的:
//   - 值有引號:遮到同一層的結束引號。層次由引號前的反斜線數決定(見 quoteAt)。
//   - 值沒引號:遮到行尾,或不屬於值的引號(curl -H "Authorization: …" 的收尾)。參數的引號(token="…")整段算在值裡。
//   - 整段文字(或這一行)是合法 JSON 時,沒跳脫的 " 一定是 JSON 的字串邊界,值不會跨過去,遮完仍是合法 JSON。
//   - 引號可能配錯:Basic dXNlcjE=" 的 = 像參數的開頭,uri="/authorization:x" 又像下一個標頭。光看前後文分不出來,
//     所以沒引號的值裡有引號、同一行後面又有標頭的鍵時,直接遮到行尾。
func findAuthValues(s string, emit func(a, b int)) {
	whole, checked := false, false // 整段是合法 JSON
	line, lineEnd := false, 0      // 目前這行是合法 JSON(JSONL),查過的行不重查
	next := -1
	for i := 0; i+len(authKey) < len(s); {
		if !isAuthKey(s, i) {
			i++
			continue
		}
		start := i
		i += len(authKey)
		if !checked { // 有標頭才檢查,而且只檢查一次
			whole, checked = json.Valid([]byte(s)), true
		}
		if !whole && start >= lineEnd {
			lineEnd = len(s)
			if n := strings.IndexByte(s[start:], '\n'); n >= 0 {
				lineEnd = start + n
			}
			line = json.Valid([]byte(s[strings.LastIndexByte(s[:start], '\n')+1 : lineEnd]))
		}
		i = authScan{s, whole || line, &next}.value(i, emit)
	}
}

// isAuthKey:s[i:] 是不是鍵名。前面緊接英數字時是別的字(preauthorization)。
func isAuthKey(s string, i int) bool {
	if s[i]|0x20 != 'a' || i+len(authKey) > len(s) || !strings.EqualFold(s[i:i+len(authKey)], authKey) {
		return false
	}
	r, _, ok := prevRune(s, i)
	return !ok || r == '_' || !isWord(r) || jsonEscapeTail.MatchString(s[max(0, i-6):i])
}

type authScan struct {
	s      string
	inJSON bool
	next   *int // nextKey 上次找到的位置
}

// quote 是一個引號:pos 是反斜線的開頭,k 是反斜線數,c 是 " 或 '。
type quote struct {
	pos, k int
	c      byte
}

func (q quote) end() int { return q.pos + q.k + 1 }

// quoteAt 讀 i 處的引號(含前面的反斜線)。
func (z authScan) quoteAt(i int) (q quote, ok bool) {
	j := i
	for j < len(z.s) && z.s[j] == '\\' {
		j++
	}
	if j == len(z.s) || z.s[j] != '"' && z.s[j] != '\'' {
		return quote{}, false
	}
	return quote{i, j - i, z.s[j]}, true
}

// boundary:q 是 JSON 的字串邊界。合法 JSON 裡 " 前面有偶數個反斜線時,反斜線兩兩成對,引號沒被跳脫。
func (z authScan) boundary(q quote) bool { return z.inJSON && q.c == '"' && q.k%2 == 0 }

// value 處理鍵名之後(i)的部分,回傳接著找下一個鍵的位置。
func (z authScan) value(i int, emit func(a, b int)) int {
	key, quoted := z.quoteAt(i)
	if quoted {
		i = key.end()
	}
	i = z.space(i)
	if i == len(z.s) || z.s[i] != ':' {
		return i
	}
	i = z.space(i + 1)
	if quoted {
		i = z.prefix(i, key, quoted)
	}
	if q, ok := z.quoteAt(i); ok {
		if z.ends(q, key, quoted) {
			return i
		}
		// 引號裡是另一個標頭的鍵("Authorization": …),回去從那個鍵開始
		b, next := z.closing(q)
		if k, ok := z.keyEnding(q.end(), b, next); ok {
			return k
		}
		end := z.quoted(q, emit)
		// 也可能是包住鍵的字串的收尾("Authorization:" 後面接空白或標點),所以從引號後面接著找下一個鍵
		if !quoted && !z.content(q.end()) {
			return q.end()
		}
		return end
	}
	if i == len(z.s) {
		return i
	}
	if next, ok := z.array(i, key, quoted, emit); ok {
		return next
	}
	if quoted {
		switch z.s[i] {
		case ',', '}', ']':
			return i
		case '{':
			if z.object(i) {
				return i
			}
		}
		if z.boundary(key) || authLiteral.MatchString(z.s[i:]) {
			return i
		}
	}
	return z.unquoted(i, emit)
}

// keyAtEnd:遮掉的內容以標頭的鍵和冒號結尾,它的值在下一行。
var keyAtEnd = regexp.MustCompile(`(?i)authorization\\*["']?[` + jsWS + `]*:$`)

// unquoted 遮 i 開始的沒引號的值,回傳接著找下一個鍵的位置。
func (z authScan) unquoted(i int, emit func(a, b int)) int {
	end := z.bare(i)
	if v := strings.TrimRight(z.s[i:end], " \t"); v != "" {
		emit(i, i+len(v))
		tail := max(0, len(v)-64) // 只看結尾,才不會每個值都重讀
		if m := keyAtEnd.FindStringIndex(v[tail:]); m != nil && isAuthKey(z.s, i+tail+m[0]) {
			return i + tail + m[0]
		}
	}
	return end
}

// ends:值的位置上的 q 其實是鍵所在字串的結尾,沒有值。quoted 為 false 時鍵沒引號,key 不用看。
func (z authScan) ends(q, key quote, quoted bool) bool {
	return z.boundary(q) && !(quoted && z.boundary(key)) || quoted && q.c == key.c && q.k < key.k
}

// array 遮陣列裡的字串(http.Header 序列化後是字串陣列,%#v 印出來是 []string{…})。
// 開頭不像 JSON 陣列時回傳 false,例如 %v 印出的 [Bearer …],整個當成沒引號的值。
func (z authScan) array(i int, key quote, quoted bool, emit func(a, b int)) (next int, ok bool) {
	if z.s[i] != '[' {
		return i, false
	}
	if g := "[]string{"; strings.HasPrefix(z.s[i:], g) {
		i += len(g) - 1
	}
	i = z.skip(i+1, "tnr")
	for first := true; ; first = false {
		i = z.prefix(i, key, quoted)
		if i == len(z.s) {
			return i, true
		}
		q, isQuote := z.quoteAt(i)
		m := authLiteral.FindStringSubmatchIndex(z.s[i:])
		switch {
		case isQuote && z.ends(q, key, quoted):
			return i, true
		case isQuote:
			i = z.quoted(q, emit)
		case quoted && m != nil: // 鍵沒引號就不是 JSON,數字也可能是機密(%v 印出的 [123456])
			i += m[3]
		case z.s[i] == ']' && (quoted || !first), quoted && (z.s[i] == '[' || z.object(i)):
			return i, true
		case first:
			return i, false
		default: // 後面的元素不是字串也不是 JSON 值
			return z.unquoted(i, emit), true
		}
		i = z.skip(i, "tnr")
		if i < len(z.s) && z.s[i] == ',' {
			i = z.skip(i+1, "tnr")
		} else if _, ok := z.quoteAt(i); !ok { // %q 用空白隔開元素
			return i, true
		}
	}
}

// object:i 處是 JSON 物件的開頭,後面是鍵或 }。
func (z authScan) object(i int) bool {
	if z.s[i] != '{' {
		return false
	}
	i = z.skip(i+1, "tnr")
	_, ok := z.quoteAt(i)
	return ok || i == len(z.s) || z.s[i] == '}'
}

// keyEnding:s[a:b] 以另一個標頭的鍵結尾,next(引號之後)接冒號("Authorization": …)。
// 回傳鍵的位置,讓掃描從那個鍵重新開始。
func (z authScan) keyEnding(a, b, next int) (k int, ok bool) {
	k = b - len(authKey)
	if k < a || !isAuthKey(z.s, k) {
		return 0, false
	}
	j := z.space(next)
	return k, j < len(z.s) && z.s[j] == ':'
}

// nextKey 回傳 i 之後第一個標頭的鍵(後面接冒號),沒有就回傳文字結尾。掃描只往後走,
// 所以上次找到的位置還在 i 之後時直接用,整段文字只找一次。
func (z authScan) nextKey(i int) int {
	if *z.next >= i {
		return *z.next
	}
	for ; i+len(authKey) < len(z.s); i++ {
		if !isAuthKey(z.s, i) {
			continue
		}
		j := i + len(authKey)
		if q, ok := z.quoteAt(j); ok {
			j = q.end()
		}
		if j = z.space(j); j < len(z.s) && z.s[j] == ':' {
			*z.next = i
			return i
		}
	}
	*z.next = len(z.s)
	return len(z.s)
}

// prefix 跳過字串前綴。後面的引號是鍵所在字串的結尾時("KEY": b"),b 是值,不跳。
func (z authScan) prefix(i int, key quote, quoted bool) int {
	m := strPrefix.FindStringSubmatchIndex(z.s[i:])
	if m == nil {
		return i
	}
	if q, _ := z.quoteAt(i + m[2]); z.ends(q, key, quoted) {
		return i
	}
	return i + m[2]
}

// space 跳過空白與 JSON 跳脫的 \t。\n 是標頭的結尾,只有陣列裡能跳過。
func (z authScan) space(i int) int { return z.skip(i, "t") }

// skip 跳過空白與 esc 列出的 JSON 跳脫。
func (z authScan) skip(i int, esc string) int {
	for i < len(z.s) {
		r, w := utf8.DecodeRuneInString(z.s[i:])
		if IsJSSpace(r) {
			i += w
			continue
		}
		j := z.slashes(i)
		if j == i || j == len(z.s) || strings.IndexByte(esc, z.s[j]) < 0 {
			return i
		}
		i = j + 1
	}
	return i
}

func (z authScan) slashes(i int) int {
	for i < len(z.s) && z.s[i] == '\\' {
		i++
	}
	return i
}

// quoted 遮 q 開始的引號裡的內容,回傳結束引號之後的位置。
func (z authScan) quoted(q quote, emit func(a, b int)) int {
	a := q.end()
	b, next := z.closing(q)
	if b > a {
		emit(a, b)
	}
	return next
}

// closing 找 q 的結束引號,回傳內容的結尾與引號之後的位置。標頭值不跨行:先遇到換行、
// 外層引號或文字結尾就停在那裡。
//
// 在 k 個反斜線的引號裡,一個反斜線寫成 k+1 個再加倍,所以引號前的反斜線數除以 2(k+1) 的餘數
// 等於 k 是結束引號,比 k 小是外層的引號,比 k 大是內容裡跳脫的引號。
func (z authScan) closing(q quote) (b, next int) {
	for i := q.end(); i < len(z.s); {
		switch c := z.s[i]; {
		case c == '\n' || c == '\r':
			return i, i
		case c == '\\' || c == '"' || c == '\'':
			e, ok := z.quoteAt(i)
			if !ok {
				j := z.slashes(i)
				// 跳脫的引號代表整段在字串裡,\n 就是換行;k == 0 時 "CORP\nbob" 的 \n 是內容
				if q.k > 0 && j-i <= q.k && j < len(z.s) && (z.s[j] == 'n' || z.s[j] == 'r') {
					return i, i
				}
				i = j
				continue
			}
			rest := e.k % (2 * (q.k + 1))
			switch {
			case z.boundary(e) && !(q.k == 0 && q.c == '"'):
				return e.pos + e.k, e.pos + e.k
			case q.k == 0 && q.c == '\'' && e.c == q.c && e.k > 0:
				// JSON 只加倍反斜線,不跳脫 ',所以 \' 序列化後是 \\'。分不出層次時當成內容,寧可多遮
			case e.c == q.c && rest <= q.k:
				b = e.pos + e.k - rest
				if rest == q.k {
					return b, e.end()
				}
				return b, b
			}
			i = e.end()
		default:
			i++
		}
	}
	return len(z.s), len(z.s)
}

// bare 回傳沒引號的值的結尾。
func (z authScan) bare(i int) int {
	start := i
	end, key := 0, -1 // 遇到引號時的行尾與下一個標頭的鍵。引號可能配錯,值跨過那個鍵就遮到那個鍵的行尾
	for {
		if key >= 0 && i > key {
			return z.lineEnd(key)
		}
		if i == len(z.s) {
			return i
		}
		switch c := z.s[i]; {
		case c == '\n' || c == '\r':
			return i
		case c == '\\' || c == '"' || c == '\'':
			q, ok := z.quoteAt(i)
			if !ok {
				j := z.slashes(i)
				if j < len(z.s) && (z.s[j] == 'n' || z.s[j] == 'r') {
					return i
				}
				i = j
				continue
			}
			if z.boundary(q) {
				return q.pos + q.k
			}
			if !z.opens(start, q) {
				if k, ok := z.keyEnding(start, i, q.end()); ok {
					return k
				}
				return i
			}
			if key < 0 {
				end, key = z.lineEnd(i), z.nextKey(i)
				if key < end {
					return end
				}
			}
			_, i = z.closing(q)
		default:
			i++
		}
	}
}

// lineEnd 回傳 i 所在那一行的結尾:換行、\n 這類 JSON 跳脫、JSON 的字串邊界或文字結尾。
func (z authScan) lineEnd(i int) int {
	for i < len(z.s) {
		switch z.s[i] {
		case '\n', '\r':
			return i
		case '\\', '"':
			if q, ok := z.quoteAt(i); ok {
				if z.boundary(q) {
					return q.pos + q.k
				}
				i = q.end()
				continue
			}
			j := z.slashes(i)
			if j < len(z.s) && (z.s[j] == 'n' || z.s[j] == 'r') {
				return i
			}
			i = j
		default:
			i++
		}
	}
	return i
}

// opens:沒引號的值裡,q 是不是參數的開頭。前面是 = 或 :(token="…";== 是 base64 的結尾,不算),或前面是空白或字串前綴、後面緊接內容(Bearer "…"、b"…")。
func (z authScan) opens(start int, q quote) bool {
	before := strings.TrimRight(z.s[start:q.pos], " \t")
	if strings.HasSuffix(before, "=") && !strings.HasSuffix(before, "==") || strings.HasSuffix(before, ":") {
		return true
	}
	// b"…":整個值是字串前綴加引號。先看長度,否則每個引號都從值的開頭重讀
	prefixed := len(before) <= 2 && strPrefix.MatchString(z.s[start:q.end()])
	return (prefixed || len(before) < q.pos-start) && z.content(q.end())
}

// content:i 處是引號裡的內容,不是引號收尾後會接的空白與標點。
func (z authScan) content(i int) bool {
	return i < len(z.s) && !strings.ContainsRune(" \t\r\n,}]:", rune(z.s[i]))
}
