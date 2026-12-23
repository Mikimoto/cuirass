package entity

import (
	"encoding/json"
	"regexp"
	"strings"
)

const authKey = "authorization"

// authHeader:鍵、冒號與值的開頭引號。鍵的引號與空白在 JSON 裡可能有跳脫(\"、\t),值也可能從下一行開始。
var authHeader = regexp.MustCompile(`(?i)` + authKey + `(?:\\*["'])?` + authGap + `:` + authGap + `(?:\\*["'])?`)

const authGap = `(?:[` + jsWS + `]|\\+[tnr])*`

// jsonEscapeTail:前文以 JSON 跳脫結尾。\nAuthorization 的 n 是換行,不是前一個字。
var jsonEscapeTail = regexp.MustCompile(`\\(?:[bfnrt]|u[0-9a-fA-F]{4})$`)

// isAuthKey:s[i:] 是不是鍵名。前面緊接英數字時是別的字(preauthorization)。
func isAuthKey(s string, i int) bool {
	if i < 0 || i+len(authKey) > len(s) || !strings.EqualFold(s[i:i+len(authKey)], authKey) {
		return false
	}
	r, _, ok := prevRune(s, i)
	return !ok || r == '_' || !isWord(r) || jsonEscapeTail.MatchString(s[max(0, i-6):i])
}

// findAuth 依序回報每個 Authorization 類標頭:[a:v) 是要保留的鍵與開頭的引號,[v:b) 是要遮的值。
// 引號配對光看前後文分不出來(Basic dXNlcjE=" 的 = 也像參數的開頭),所以不看引號,一律遮到行尾。
// 合法 JSON(整段或單獨一行)才知道字串在哪裡結束,只遮字串裡的內容,遮完仍是合法 JSON。
func findAuth(s string, emit func(a, v, b int)) {
	if !authHeader.MatchString(s) {
		return
	}
	if json.Valid([]byte(s)) {
		authJSON(s, 0, len(s), emit)
		return
	}
	for i := 0; i < len(s); {
		m := authHeader.FindStringIndex(s[i:])
		if m == nil {
			return
		}
		at := i + m[0]
		start := strings.LastIndexByte(s[:at], '\n') + 1
		end := indexFrom(s, at, '\n')
		if i+m[1] <= end && json.Valid([]byte(s[start:end])) {
			authJSON(s, start, end, emit)
			i = end
			continue
		}
		i = max(end, authText(s, i, end, false, emit))
	}
}

// authText 找 s[i:end] 裡的鍵,遮到行尾。inJSON 時 s[i:end] 是一個 JSON 字串的內容,換行是 \n、\r 跳脫,
// 值不會超出 end;否則值可以從下一行開始。回傳處理到哪裡。
func authText(s string, i, end int, inJSON bool, emit func(a, v, b int)) int {
	limit := len(s)
	if inJSON {
		limit = end
	}
	done := i   // 已經遮到這裡
	closer := 0 // 上次找到的 ],不重找
	for i < end {
		m := authHeader.FindStringIndex(s[i:limit])
		if m == nil || i+m[0] >= end {
			break
		}
		a, v := i+m[0], i+m[1]
		i = v
		if !isAuthKey(s, a) {
			continue
		}
		b := done
		if v >= done {
			b = lineEnd(s, v, limit, inJSON)
		}
		if v < limit && s[v] == '[' { // 縮排過的陣列,值在後面幾行
			if closer < v {
				closer = indexFrom(s[:limit], v, ']')
			}
			if closer >= b {
				b = lineEnd(s, closer, limit, inJSON)
			}
		}
		if b == done {
			continue
		}
		if v < done { // 鍵已經遮了,從下一行接著遮
			a, v = done, done+1
			if inJSON {
				v++ // \n 是兩個字元
			}
		}
		if w := strings.TrimRight(s[v:b], " \t\r"); w != "" {
			emit(max(a, done), v, v+len(w))
		}
		done, end = b, max(end, b) // 值在後面幾行時,那幾行也可能有下一個鍵
	}
	return max(i, done)
}

func lineEnd(s string, i, limit int, inJSON bool) int {
	if !inJSON {
		return indexFrom(s[:limit], i, '\n')
	}
	for ; i < limit; i++ {
		if s[i] == '\\' {
			if s[i+1] == 'n' || s[i+1] == 'r' {
				return i
			}
			i++
		}
	}
	return limit
}

// indexFrom 回傳 s[i:] 第一個 c 的位置,沒有就是 len(s)。
func indexFrom(s string, i int, c byte) int {
	if n := strings.IndexByte(s[i:], c); n >= 0 {
		return i + n
	}
	return len(s)
}

// authJSON 走過合法 JSON s[i:end] 的每個字串。鍵名是標頭時,遮它的字串值,或陣列裡的每個字串(巢狀的也算);
// 數字、true、物件不動。其他字串的內容當成一段文字。
func authJSON(s string, i, end int, emit func(a, v, b int)) {
	key := -1  // 還沒遇到值的標頭鍵,或陣列裡上一個遮掉的位置
	depth := 0 // 在標頭鍵的陣列裡幾層
	for ; i < end; i++ {
		switch s[i] {
		case '[', '{':
			if depth > 0 || key >= 0 && s[i] == '[' {
				depth++
			} else {
				key = -1
			}
		case ']', '}':
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				key = -1
			}
		case ',':
			if depth == 0 {
				key = -1
			}
		case '"':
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
			isName := next < end && s[next] == ':'
			switch {
			case key >= 0 && !isName:
				if a < i {
					emit(key, a, i)
					key = i
				}
			case depth == 0 && isName && i-len(authKey) >= a && isAuthKey(s[:i], i-len(authKey)):
				authText(s, a, i, true, emit) // 鍵名是一整句時,裡面也可能有標頭
				key = i
			default:
				authText(s, a, i, true, emit)
				if key >= 0 {
					key = i // 鍵名裡可能遮過,下一個值從這裡之後算
				}
			}
		}
	}
}
