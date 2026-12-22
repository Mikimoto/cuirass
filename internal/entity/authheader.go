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
var authLiteral = regexp.MustCompile(`(?i)^(?:true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?)` +
	`(?:[` + jsWS + `]*(?:[,}\]]|\z)|[ \t]*(?:[\r\n]|\\+[nr]))`)

// jsonEscapeTail:前文以 JSON 跳脫結尾。\nAuthorization 的 n 是換行,不是前一個字。
var jsonEscapeTail = regexp.MustCompile(`\\(?:[bfnrt]|u[0-9a-fA-F]{4})$`)

// findAuthValues 依序回報每個 Authorization 類標頭的值 s[a:b]。引號有層次(JSON 字串裡的 \"、JSON 包 JSON 的 \\\"),
// 正規式數不了,所以用掃描的:
//   - 值有引號:遮到同一層的結束引號。層次由引號前的反斜線數決定(見 quoteAt)。
//   - 值沒引號:遮到行尾,或不屬於值的引號(curl -H "Authorization: …" 的收尾)。參數的引號(token="…")整段算在值裡。
//   - 整段文字(或這一行)是合法 JSON 時,沒跳脫的 " 一定是 JSON 的字串邊界,值不會跨過去,遮完仍是合法 JSON。
func findAuthValues(s string, emit func(a, b int)) {
	whole, checked := false, false // 整段是合法 JSON
	line, lineEnd := false, 0      // 目前這行是合法 JSON(JSONL),查過的行不重查
	for i := 0; i+len(authKey) < len(s); {
		if s[i]|0x20 != 'a' || !strings.EqualFold(s[i:i+len(authKey)], authKey) {
			i++
			continue
		}
		start := i
		r, _, ok := prevRune(s, i)
		i += len(authKey)
		if ok && r != '_' && isWord(r) && !jsonEscapeTail.MatchString(s[max(0, start-6):start]) {
			continue
		}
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
		i = authScan{s, whole || line}.value(i, emit)
	}
}

type authScan struct {
	s      string
	inJSON bool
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
	if q, ok := z.quoteAt(i); ok {
		if z.ends(q, key, quoted) {
			return i
		}
		// 引號裡是另一個標頭的鍵("Authorization": …),回去從那個鍵開始
		b, next := z.closing(q)
		if k := b - len(authKey); k >= q.end() && strings.EqualFold(z.s[k:b], authKey) {
			if j := z.space(next); j < len(z.s) && z.s[j] == ':' {
				return k
			}
		}
		return z.quoted(q, emit)
	}
	if i == len(z.s) {
		return i
	}
	if quoted {
		switch z.s[i] {
		case ',', '}', ']', '{':
			return i
		case '[': // http.Header 序列化後是字串陣列
			return z.array(i+1, key, emit)
		}
		if z.boundary(key) || authLiteral.MatchString(z.s[i:]) {
			return i
		}
	}
	end := z.bare(i)
	if v := strings.TrimRight(z.s[i:end], " \t"); v != "" {
		emit(i, i+len(v))
	}
	return end
}

// ends:值的位置上的 q 其實是鍵所在字串的結尾,沒有值。quoted 為 false 時鍵沒引號,key 不用看。
func (z authScan) ends(q, key quote, quoted bool) bool {
	return z.boundary(q) && !(quoted && z.boundary(key)) || quoted && q.c == key.c && q.k < key.k
}

// array 遮陣列裡連續的字串。
func (z authScan) array(i int, key quote, emit func(a, b int)) int {
	for {
		i = z.space(i)
		q, ok := z.quoteAt(i)
		if !ok || z.ends(q, key, true) {
			return i
		}
		i = z.space(z.quoted(q, emit))
		if i == len(z.s) || z.s[i] != ',' {
			return i
		}
		i++
	}
}

// space 跳過空白與 JSON 跳脫的 \t。
func (z authScan) space(i int) int {
	for i < len(z.s) {
		r, w := utf8.DecodeRuneInString(z.s[i:])
		if IsJSSpace(r) {
			i += w
			continue
		}
		j := z.slashes(i)
		if j == i || j == len(z.s) || z.s[j] != 't' {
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
	for i < len(z.s) {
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
				return i
			}
			_, i = z.closing(q)
		default:
			i++
		}
	}
	return i
}

// opens:沒引號的值裡,q 是不是參數的開頭。前面是 = 或 :(token="…"),或前面是空白、後面緊接內容(Bearer "…")。
func (z authScan) opens(start int, q quote) bool {
	before := strings.TrimRight(z.s[start:q.pos], " \t")
	if strings.HasSuffix(before, "=") || strings.HasSuffix(before, ":") {
		return true
	}
	return len(before) < q.pos-start && q.end() < len(z.s) && !strings.ContainsRune(" \t\r\n,}]:", rune(z.s[q.end()]))
}
