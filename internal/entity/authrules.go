package entity

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// 補充的 auth-header 規則共用的片段。值遮到行尾或引號為止:AWS4-HMAC-SHA256 這類值有很多段,
// 同一行也可能還有第二個標頭,只遮固定段數會露出後面的。
const (
	authSep = `(?:[` + jsWS + `]|\\t)*:(?:[` + jsWS + `]|\\t)*`
	authEsc = `\\u[0-9a-fA-F]{4}|\\[/\\]` // JSON 跳脫後仍屬於值的字元(& 是 \u0026)
	// 值裡的一個字元、雙引號與單引號裡的內容。單引號裡也不收 ":沒跳脫的 " 在 JSON 裡是字串的邊界。
	authChar = `(?:[^` + jsWS + `"'\\]|` + authEsc + `)`
	authDq   = `(?:[^"\\\r\n]|` + authEsc + `|\\t)*`
	authSq   = `(?:[^"'\\\r\n]|` + authEsc + `|\\t)*`
	// 引號後的第一個字。不能是 , } ] ::那個引號其實是 JSON 字串的收尾引號(字串剛好以 X_AUTHORIZATION: 結尾)。
	authFirst = `[^` + jsWS + `"'\\,}\]:]`
	// 一段。: 或 = 後面接引號時是下一個標頭或參數(token="…"),連引號裡的值一起算。
	authParam = authChar + `*[:=][ \t]*`
	authSeg   = `(?:(?:` + authParam + `(?:\\"(?:` + authFirst + authDq + `)?\\"|"(?:` + authFirst + authDq + `)?"|'(?:` + authFirst + authSq + `)?'))+` + authChar + `*` +
		`|` + authParam + `\\?["']` + authFirst + authChar + `*` +
		`|` + authChar + `+)`
	authRest = `(?:(?:[ \t]|\\t)+` + authSeg + `)*`
	// 引號後的值。
	authQuoted = authFirst + authChar + `*` + authRest
	// 鍵有引號、值沒有(YAML)。不收陣列與物件;true/false/null 與數字由 authAt 排除。
	authBare = `[^` + jsWS + `"'\\,}\]\[{]` + authChar + `*` + authRest
)

// authJSONLiteral:鍵有引號、值是 JSON 的 true/false/null 或數字。換掉就不是合法 JSON。
var authJSONLiteral = regexp.MustCompile(`(?i)^_?Authorization\\?["']` + authSep +
	`(?:true|false|null|-?[0-9][0-9.e+-]*)(?:[` + jsWS + `]*(?:[,}\]\\]|\z)|[ \t]*[\r\n])`)

// authAt:s[i] 起是鍵名 key,而且值不是 JSON 常值。值可以很長,所以要先確認起點才比對(見 lookRule.anchored)。
func authAt(s string, i int, key string) bool {
	return len(s)-i > len(key) && strings.EqualFold(s[i:i+len(key)], key) && !authJSONLiteral.MatchString(s[i:])
}

func authBefore(s string, i int) bool { return s[i] == '_' && authAt(s, i, "_authorization") }

// authPlainBefore 給沒有底線的 Authorization:前面要是字的邊界(有底線的已經由另一條規則遮過)。
func authPlainBefore(s string, i int) bool {
	if s[i]|0x20 != 'a' {
		return false
	}
	r, _, ok := prevRune(s, i)
	return !(ok && isWord(r)) && authAt(s, i, "authorization")
}

// authRules 是固定的標頭規則,各組是要保留的前綴(鍵、冒號、開頭的引號),同時只有一組有值。
var authRules = []lookRule{
	newLookRule(`(?i)(\b(?:Authorization|Proxy-Authorization)["']?[`+jsWS+`]*:[`+jsWS+`]*["']?)[^`+jsWS+`"'\\]+(?:[ \t]+[^`+jsWS+`"'\\]+)?`, nil, nil),
	newAnchoredRule(`(?i)(?:(_Authorization(?:\\?["'])?`+authSep+`\\?["'])`+authQuoted+
		`|(_Authorization\\?["']`+authSep+`)`+authBare+
		`|(_Authorization`+authSep+`)`+authSeg+authRest+`)`, authBefore, noRune),
	newAnchoredRule(`(?i)(?:(Authorization(?:(?:\\?["'])?`+authSep+`\\|\\["']`+authSep+`)["'])`+authQuoted+
		`|(Authorization\\["']`+authSep+`)`+authBare+`)`, authPlainBefore, noRune),
}

func noRune(rune) bool { return false }

// findAuth 遮 authRules 與掃描器(findAuthValues)的聯集。掃描器要猜引號的配對,會有猜錯的時候;
// authRules 不看引號配對,拿來墊底。兩邊都在原文上找,一邊遮掉的內容不會讓另一邊找不到鍵。
func findAuth(s string, emit func(a, b int)) {
	var spans [][2]int
	add := func(a, b int) {
		if a < b {
			spans = append(spans, [2]int{a, b})
		}
	}
	for _, r := range authRules {
		r.each(s, func(m []int) {
			a := max(m[3], 0)
			for g := 2; 2*g+1 < len(m); g++ {
				a = max(a, m[2*g+1])
			}
			add(a, m[1])
		})
	}
	findAuthValues(s, add)
	slices.SortFunc(spans, func(x, y [2]int) int { return x[0] - y[0] })
	spans = clipJSON(s, spans)
	for i := 0; i < len(spans); {
		a, b := spans[i][0], spans[i][1]
		for i++; i < len(spans) && spans[i][0] <= b; i++ {
			b = max(b, spans[i][1])
		}
		emit(a, b)
	}
}

// clipJSON 把合法 JSON(整段,或 JSONL 的一行)裡的範圍限制在一個字串之內:字串外的丟掉,
// 跨過字串結尾的切到結尾,遮完才會仍是合法 JSON。spans 依起點排序。
func clipJSON(s string, spans [][2]int) [][2]int {
	if len(spans) == 0 {
		return nil
	}
	var out [][2]int
	whole := json.Valid([]byte(s))
	for start, n := 0, 0; n < len(spans); {
		end := len(s)
		if i := strings.IndexByte(s[start:], '\n'); !whole && i >= 0 {
			end = start + i
		}
		first := n
		for n < len(spans) && spans[n][0] < end {
			n++
		}
		if in := spans[first:n]; len(in) > 0 && (whole || jsonLine(s[start:end])) {
			out = append(out, clipStrings(s[:end], start, in)...)
		} else {
			out = append(out, in...)
		}
		start = end + 1
	}
	return out
}

// jsonLine:單獨一行的數字或 true 不算 JSONL,它可能是上一行標頭的值。
func jsonLine(line string) bool {
	line = strings.TrimSpace(line)
	return line != "" && strings.IndexByte(`{["`, line[0]) >= 0 && json.Valid([]byte(line))
}

// clipStrings:s[i:] 是合法 JSON,spans 依起點排序。
func clipStrings(s string, i int, spans [][2]int) (out [][2]int) {
	a, b := 0, 0 // 目前的字串內容 s[a:b]
	for _, sp := range spans {
		for b < sp[0] { // 走到結尾不在起點之前的字串
			q := strings.IndexByte(s[i:], '"')
			if q < 0 {
				return out
			}
			a = i + q + 1
			for b = a; s[b] != '"'; b++ {
				if s[b] == '\\' {
					b++
				}
			}
			i = b + 1
		}
		if sp[0] >= a && sp[0] < b {
			out = append(out, [2]int{sp[0], min(sp[1], b)})
		}
	}
	return out
}
