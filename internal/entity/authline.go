package entity

import (
	"encoding/json"
	"regexp"
	"strings"
)

// 出現 authorization 就整行遮。憑證的寫法太多(陣列、tuple、名稱和值分開寫),認語法總會漏,所以不認,寧可多遮。

const (
	authLineAfter = 2    // 關鍵字後面再遮幾個有內容的行
	authLineMax   = 2000 // 超過這個長度的行(壓縮過的 JS、整份文件一行)只遮關鍵字附近
	authLineNear  = 1000 // 長行裡關鍵字前後各遮多少
	// 長行切在這些字元旁邊。JSON 的跳脫不含它們,也都是 ASCII,切在這裡不會切斷跳脫或多位元組字元。
	authLineStop = " \t,;(){}"
)

var (
	authWord = regexp.MustCompile(`(?i)` + authKey)
	// authName:整個字串就是標頭名稱。前面可以是 HTTP 標頭名稱允許的任何字元(RFC 9110 的 tchar)
	authName = regexp.MustCompile("(?i)^\\s*[\\w!#$%&'*+.^`|~-]*" + authKey + `\s*:?\s*$`)
)

// authMask 記原文 s 的哪些位元組要遮。left 是接下來還要遮幾個有內容的行。
type authMask struct {
	s    string
	hide []bool
	left int
}

// authLines 回報原文的哪些位元組要遮;沒有關鍵字時是 nil。
func authLines(s string) []bool {
	if !authWord.MatchString(s) {
		return nil
	}
	m := &authMask{s: s, hide: make([]bool, len(s))}
	if json.Valid([]byte(s)) {
		m.json(0, len(s), false)
		return m.hide
	}
	for a := 0; a < len(s); {
		b := indexFrom(s, a, '\n')
		m.textLine(a, b)
		a = b + 1
	}
	return m.hide
}

// textLine 處理不是整段 JSON 的文字裡的一行。這一行自己是 JSON(JSONL)時只遮字串內容。
func (m *authMask) textLine(a, b int) {
	line := strings.TrimLeft(m.s[a:b], " \t\r")
	if line != "" && strings.IndexByte(`{["`, line[0]) >= 0 && json.Valid([]byte(line)) {
		all := line[0] != '"' && m.left > 0
		if all {
			m.left--
		}
		m.json(a, b, all)
		return
	}
	for a < b {
		end := indexFrom(m.s[:b], a, '\r')
		m.line(a, end, &m.left)
		a = end + 1
	}
}

// line 處理一行 s[a:b]:有關鍵字,或還在前一個關鍵字後面的行裡,就遮。
func (m *authMask) line(a, b int, left *int) {
	for a < b && (m.s[a] == ' ' || m.s[a] == '\t') {
		a++
	}
	for a < b && (m.s[b-1] == ' ' || m.s[b-1] == '\t') {
		b--
	}
	hit := authWord.MatchString(m.s[a:b])
	switch {
	case hit:
		*left = authLineAfter
	case *left == 0 || strings.Trim(strings.ReplaceAll(m.s[a:b], `\t`, ""), " \t") == "":
		return
	default:
		*left--
	}
	if b-a <= authLineMax {
		m.cover(a, b)
		return
	}
	if !hit {
		m.near(a, a, a+authLineNear, b)
		return
	}
	for i, done := a, a; i < b; {
		w := authWord.FindStringIndex(m.s[i:b])
		if w == nil {
			return
		}
		if to := min(i+w[1]+authLineNear, b); to > done {
			done = m.near(done, max(done, i+w[0]-authLineNear), to, b)
		}
		i += w[1]
	}
}

// near 遮長行的 s[a:b],兩端延伸到最近的停止字元,但不超出 [lo:hi)。回傳遮到哪裡。
func (m *authMask) near(lo, a, b, hi int) int {
	a = lo + strings.LastIndexAny(m.s[lo:a], authLineStop) + 1
	if n := strings.IndexAny(m.s[b:hi], authLineStop); n >= 0 {
		hi = b + n
	}
	m.cover(a, hi)
	return hi
}

func (m *authMask) cover(a, b int) {
	for i := a; i < b; i++ {
		m.hide[i] = true
	}
}

// authFrame 是 JSON 走到的一層物件或陣列。
type authFrame struct {
	array bool
	all   bool     // 每個字串值都遮
	under bool     // 鍵名有關鍵字,等它的值
	named bool     // 有一個值剛好是標頭名稱
	left  int      // 陣列:接下來還要遮幾個字串裡的行
	owner int      // 陣列屬於哪個物件(frames 的索引),-1 是沒有
	strs  [][2]int // 物件:裡面的字串值
}

// json 走過合法 JSON s[i:end],遮字串值的內容,不動鍵名與結構。all 是全部的字串值都遮。
func (m *authMask) json(i, end int, all bool) {
	// 最外層當成陣列:單獨一個字串的 left 接著前後行算
	frames := []authFrame{{array: true, all: all, owner: -1, left: m.left}}
	for ; i < end; i++ {
		f := &frames[len(frames)-1]
		switch m.s[i] {
		case '[', '{':
			array := m.s[i] == '['
			owner := len(frames)
			if array {
				owner = f.owner
			}
			child := authFrame{array: array, all: f.all || f.under && array, owner: owner}
			f.under = false
			frames = append(frames, child)
		case ']', '}':
			if f.named {
				for _, sp := range f.strs {
					m.cover(sp[0], sp[1])
				}
			}
			frames = frames[:len(frames)-1]
		case ',':
			f.under = false
		case '"':
			a := i + 1
			for i = a; m.s[i] != '"'; i++ {
				if m.s[i] == '\\' {
					i++
				}
			}
			next := i + 1
			for next < end && strings.IndexByte(" \t\r\n", m.s[next]) >= 0 {
				next++
			}
			if next < end && m.s[next] == ':' {
				f.under = authWord.MatchString(m.s[a:i])
				continue
			}
			if f.owner >= 0 {
				o := &frames[f.owner]
				o.strs = append(o.strs, [2]int{a, i})
			}
			f.named = f.named || !f.array && authName.MatchString(m.s[a:i])
			switch {
			case f.all || f.under:
				m.cover(a, i)
			case f.array:
				m.stringLines(a, i, &f.left)
			default:
				m.stringLines(a, i, new(int))
			}
		}
	}
	m.left = frames[0].left
}

// stringLines 把 JSON 字串的內容 s[a:b] 依 \n、\r 跳脫分成行。
func (m *authMask) stringLines(a, b int, left *int) {
	for i := a; i < b; i++ {
		if m.s[i] != '\\' {
			continue
		}
		if c := m.s[i+1]; c == 'n' || c == 'r' {
			m.line(a, i, left)
			a = i + 2
		}
		i++
	}
	m.line(a, b, left)
}

// hideAuthLines 把 out 裡來自 line 標記的原文遮掉,回傳遮了幾段。org 是 out 每個位元組在原文的位置。
// 夾在中間或緊鄰的替代文字(-1,別的規則遮過的)併進同一段。
func hideAuthLines(out string, org []int, line []bool) (string, int) {
	var b strings.Builder
	n := 0
	for i := 0; i < len(out); {
		end, hit := i, false
		for end < len(out) && (org[end] < 0 || line[org[end]]) {
			hit = hit || org[end] >= 0
			end++
		}
		if hit {
			b.WriteString("[REDACTED:auth-line]")
			n++
		} else {
			end = max(end, i+1)
			b.WriteString(out[i:end])
		}
		i = end
	}
	return b.String(), n
}
