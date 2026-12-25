package entity

import (
	"encoding/binary"
	"fmt"
	"html"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// 輸出檢查:純函式。回答進畫面/對話紀錄前用(LLM05 連結、LLM07 提示詞外洩、LLM09 數字核對)。
//
// 位置一律用「rune 索引」。用 UTF-16 索引就得依賴「全形轉半形等長」在原文與半形版之間共用位置;
// UTF-8 下全形數字 3 bytes、半形 1 byte,byte 位置會錯開,所以這裡改用 rune(全形 → 半形仍是 1 rune → 1 rune)。

// ── LLM05 連結 ──

const removedLink = "[連結已移除]"

// removedImage:markdown 圖片一律拿掉(https 也一樣)。畫面自動載入圖片時,網址本身就能把資料帶出去(LLM02 外洩)。
const removedImage = "[圖片已移除]"

// 裸 URL 的開頭(scheme)。原式:
// /(?<![a-z])(?:[a-z][a-z0-9+.-]*:\/\/|(?:javascript|data|vbscript|file|mailto|https?):(?=\S))(?:[^\s()]|\([^()\s]*\))*/gi
// i 旗標沒有 u:JS 只摺 ASCII,Go 的 (?i) 會把 ſ 當 s、K(開爾文)當 k,所以每個字母明列大小寫。
// lookbehind、句中的 (?=\S) 與尾巴在 StripUnsafeLinks 裡用 Go 處理。kw 組 = 走了關鍵字分支。
var bareHead = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://|(?P<kw>(?:` + asciiCI("javascript") + `|` + asciiCI("data") + `|` + asciiCI("vbscript") + `|` +
	asciiCI("file") + `|` + asciiCI("mailto") + `|` + asciiCI("http") + `[sS]?):)`)

var bareKW = bareHead.SubexpIndex("kw")

// asciiCI("ab") = "[aA][bB]"
func asciiCI(w string) string {
	var b strings.Builder
	for _, c := range w {
		b.WriteString("[" + string(c) + string(unicode.ToUpper(c)) + "]")
	}
	return b.String()
}

// isHTTPS 對應 /^https:\/\//i(只摺 ASCII)。
func isHTTPS(u string) bool {
	const p = "https://"
	if len(u) < len(p) {
		return false
	}
	for i := range len(p) {
		c := u[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != p[i] {
			return false
		}
	}
	return true
}

// cutsAfter:補洞(breakLeftovers)可能在 s[i] 後面插空白,也就是 s[i:] 以 ![、](、]: 開頭。
func cutsAfter(s string, i int) bool {
	return i+1 < len(s) && (s[i] == '!' && s[i+1] == '[' || s[i] == ']' && (s[i+1] == '(' || s[i+1] == ':'))
}

// bareTail 回傳 (?:[^\s()]|\([^()\s]*\))* 從 s 開頭吃掉的長度。每一步最多一個分支成立,貪婪的第一條路徑就是 JS 的結果。
//
// cut 為 true(https 網址)時,只算到第一個補洞可能插空白的位置(cutsAfter);落在括號組中間時整組不算。
// 補洞真的插了空白,黏在後面的 http:// 就會變成獨立的連結,所以後面要留給 stripBare 另外檢查。
func bareTail(s string, cut bool) int {
	i := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == ')' || IsJSSpace(r):
			return i
		case r != '(':
			i += w
			if cut && cutsAfter(s, i-1) {
				return i
			}
			continue
		}
		j := i + 1 // 括號組:( 非括號非空白* )
		for j < len(s) {
			r, w := utf8.DecodeRuneInString(s[j:])
			if r == '(' || r == ')' || IsJSSpace(r) || cut && cutsAfter(s, j) {
				break
			}
			j += w
		}
		if j == len(s) || s[j] != ')' {
			return i
		}
		i = j + 1
	}
	return i
}

func isASCIILetterRune(r rune) bool { return r < utf8.RuneSelf && isASCIILetter(byte(r)) }

// StripUnsafeLinks 只放行 https:// 連結;其他協定換成 [連結已移除](markdown 形式保留文字)。
// markdown 圖片(各種 CommonMark 寫法與 HTML 的 <img>)不論協定一律換成「文字 [圖片已移除]」。
//
// 步驟:整理 markdown 圖片與行內連結(stripInline)→ HTML 圖片 → autolink → 裸連結(stripBare)→ 補洞(breakLeftovers)
// → 其他 HTML 標籤的 < 換成 &lt;(escapeHTMLTags)。
// 前四步負責好讀的輸出;補洞只插空白,保證結果沒有 ![、沒有指向其他協定的 ]( 與參考式定義,
// 前面幾步漏掉的寫法、或移除標記跟後文拼出來的新語法都在這裡斷開。換 &lt; 放最後:要以補洞後的最後文字判斷
// 哪些 < 是 <https://…>(到第一個 > 為止,可以有空白,不含 <);&lt; 不含方括號,不會拼出新的連結或圖片。寧可多拿,不可少拿。
func StripUnsafeLinks(text string) string {
	s := stripInline(text)
	s = stripHTMLImages(s)
	s = stripAutolinks(s)
	// 補洞要在清裸連結之後:移除標記接 ( 可能拼出新的 ](。補的空白會切開 https 裸連結,露出後面的 http://
	// (GFM 會自動連結),所以 stripBare 遇到可能補洞的位置就先當成切開了(bareTail 的 cut)。
	s = stripBare(s)
	return escapeHTMLTags(breakLeftovers(s))
}

// ── markdown 圖片與行內連結 ──

type textEdit struct {
	at, end int
	repl    string
}

func applyEdits(s string, eds []textEdit) string {
	if len(eds) == 0 {
		return s
	}
	slices.SortFunc(eds, func(a, b textEdit) int { return a.at - b.at })
	var b strings.Builder
	last := 0
	for _, e := range eds {
		b.WriteString(s[last:e.at])
		b.WriteString(e.repl)
		last = e.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// stripInline 用方括號堆疊找出每組 [文字] 與 ![文字](CommonMark 的配對方式,認反斜線跳脫,文字可跨行、可含成對的方括號):
//   - ![文字] 一律是圖片:![文字] 連同後面的 (網址 "標題") 或 [參考] 換成「文字 [圖片已移除]」。後面接的東西解析不了也照樣拿掉 ![。
//     ! 前面有反斜線也當圖片(寧可多拿)。
//   - [文字](網址 "標題") 解析得出來、網址解碼後不是 https:// → 「文字 [連結已移除]」;是 https 就原樣保留。
//   - 其他([文字] 後面不接括號、括號解析不了)不動,交給 breakLeftovers。
//
// 每個位置最多被一組括號處理一次;解析括號時巢狀深度上限 32(同 cmark),整體是線性時間。
func stripInline(s string) string {
	type opener struct {
		pos int
		img bool
	}
	var stack []opener
	var eds []textEdit
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // 被跳脫的字元(含 \[、\])不是語法
		case '[':
			stack = append(stack, opener{i, i > 0 && s[i-1] == '!'})
		case ']':
			if len(stack) == 0 {
				continue
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			end, dest, ok := inlineTrailer(s, i+1)
			switch {
			case o.img:
				if !ok {
					end = refLabelEnd(s, i+1)
				}
				eds = append(eds, textEdit{o.pos - 1, o.pos + 1, ""}, textEdit{i, end, " " + removedImage})
			case !ok:
				continue
			case !isHTTPS(decodeDest(dest)):
				eds = append(eds, textEdit{o.pos, o.pos + 1, ""}, textEdit{i, end, " " + removedLink})
			}
			i = end - 1 // 括號裡是網址與標題,不是 markdown
		}
	}
	return applyEdits(s, eds)
}

// inlineTrailer 解析 s[p:] 開頭的 (網址 "標題")(CommonMark 的行內連結尾巴),回結尾位置與網址原文。
// 空白比 CommonMark 寬:任何 JS 空白、不限換行數(解析得出來的越多,拿掉的越多)。
func inlineTrailer(s string, p int) (end int, dest string, ok bool) {
	if p >= len(s) || s[p] != '(' {
		return 0, "", false
	}
	i := skipJSSpace(s, p+1)
	if i < len(s) && s[i] == '<' {
		j := i + 1
		for ; j < len(s) && s[j] != '>'; j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == '\n' || s[j] == '\r' || s[j] == '<' {
				return 0, "", false
			}
		}
		if j >= len(s) {
			return 0, "", false
		}
		dest, i = s[i+1:j], j+1
	} else {
		depth, j := 0, i
	scan:
		for ; j < len(s); j++ {
			switch c := s[j]; {
			case c == '\\':
				j++
			case c == '(':
				if depth++; depth > 32 {
					return 0, "", false
				}
			case c == ')':
				if depth == 0 {
					break scan
				}
				depth--
			case c <= ' ' || c == 0x7f:
				break scan
			}
		}
		if j = min(j, len(s)); depth != 0 {
			return 0, "", false
		}
		dest, i = s[i:j], j
	}
	k := skipJSSpace(s, i)
	if k > i && k < len(s) && (s[k] == '"' || s[k] == '\'' || s[k] == '(') {
		open, closer := s[k], s[k]
		if open == '(' {
			closer = ')'
		}
		m := k + 1
		for ; m < len(s) && s[m] != closer; m++ {
			if s[m] == '\\' {
				m++
			} else if open == '(' && s[m] == '(' {
				return 0, "", false
			}
		}
		if m >= len(s) {
			return 0, "", false
		}
		k = skipJSSpace(s, m+1)
	}
	if k < len(s) && s[k] == ')' {
		return k + 1, dest, true
	}
	return 0, "", false
}

// refLabelEnd:s[p:] 開頭是 [參考] 或 [] 時回它的結尾,否則回 p。
func refLabelEnd(s string, p int) int {
	if p >= len(s) || s[p] != '[' {
		return p
	}
	for j := p + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '[':
			return p
		case ']':
			return j + 1
		}
	}
	return p
}

func skipJSSpace(s string, i int) int {
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if !IsJSSpace(r) {
			break
		}
		i += w
	}
	return i
}

// decodeDest 照 CommonMark 把網址的反斜線跳脫(只跳脫 ASCII 標點)與 HTML entity 解開,再判斷協定。
// 先解反斜線再解 entity 會把 \&#104; 多解一次:畫面看到的是字面的 &,網址成了沒有協定的相對路徑,不會因此多放行危險連結。
func decodeDest(d string) string {
	if strings.IndexByte(d, '\\') >= 0 {
		var b strings.Builder
		for i := 0; i < len(d); i++ {
			if d[i] == '\\' && i+1 < len(d) && isASCIIPunct(d[i+1]) {
				i++
			}
			b.WriteByte(d[i])
		}
		d = b.String()
	}
	return html.UnescapeString(d)
}

func isASCIIPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

// ── HTML 圖片與 autolink ──

// htmlImg:<img 與 <image(HTML 解析器把 <image> 當成 <img>),只摺 ASCII 大小寫。
var htmlImg = regexp.MustCompile(`<` + asciiCI("im") + `(?:` + asciiCI("g") + `|` + asciiCI("age") + `)`)

// stripHTMLImages 把 <img …> 從 < 到第一個 > 換成 [圖片已移除];沒有 > 就只換標籤名。
// 屬性引號裡的 > 會讓它提早結束,剩下的只是文字,標籤已經沒了。
func stripHTMLImages(s string) string {
	var b strings.Builder
	last, noGT := 0, false
	for _, m := range htmlImg.FindAllStringIndex(s, -1) {
		if m[0] < last || m[1] < len(s) && (isASCIILetter(s[m[1]]) || s[m[1]] >= '0' && s[m[1]] <= '9' || s[m[1]] == '-') {
			continue // 在上一個標籤裡,或是別的標籤名(<imgx>、<images>)
		}
		end := m[1]
		if !noGT {
			if j := strings.IndexByte(s[m[1]:], '>'); j >= 0 {
				end += j + 1
			} else {
				noGT = true // 後面都沒有 >:不再找,維持線性時間
			}
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(removedImage)
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// autolink:CommonMark 的 <協定:…>(協定 2–32 字元)與 <email>(畫面會變成 mailto: 連結)。
var autolink = regexp.MustCompile(`<[a-zA-Z][a-zA-Z0-9+.-]{1,31}:[^\x00-\x20<>]*>|<[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" +
	`{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*>`)

// stripAutolinks 把不是 https 的 autolink 整個換成 [連結已移除]。autolink 裡沒有跳脫與 entity,原文就是網址。
func stripAutolinks(s string) string {
	return autolink.ReplaceAllStringFunc(s, func(m string) string {
		if isHTTPS(m[1:]) {
			return m
		}
		return removedLink
	})
}

// httpsAutolink:stripAutolinks 之後留下的 <https://…>:autolink,或角括號裡的連結目的地(可以有空白)。
// <https: 開頭的一定不是 HTML 標籤(標籤名稱不能有 :),所以空白也放行;到第一個 > 為止,不含 <、換行與 NUL。
var httpsAutolink = regexp.MustCompile(`^<` + asciiCI("https") + `://[^\x00\r\n<>]*>`)

// escapeHTMLTags 把每個 HTML 標籤、註解、宣告、處理指令開頭的 <(後面接 ASCII 字母、/、!、?)換成 &lt;,
// 畫面當文字顯示,不會渲染成元素。會自動載入的不只 <img>(<video poster>、srcset、<object data>、background、
// style 的 url() …),列黑名單列不完,所以原始 HTML 一律不渲染。https 的 autolink 與角括號連結目的地(<https://…>,可以有空白)不動;a < b 這類一般的 < 不動。
// code span 與程式碼區塊裡的 < 也會被換,那裡會顯示成字面的 &lt;(寧可多換)。
func escapeHTMLTags(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i+1 < len(s); i++ {
		if c := s[i+1]; s[i] != '<' || !isASCIILetter(c) && c != '/' && c != '!' && c != '?' {
			continue
		}
		if m := httpsAutolink.FindStringIndex(s[i:]); m != nil {
			i += m[1] - 1 // autolink 裡沒有 <,跳過不會漏掉標籤
			continue
		}
		b.WriteString(s[last:i])
		b.WriteString("&lt;")
		last = i + 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// ── 補洞 ──

// targetWindow:判斷協定時最多看網址開頭幾個 bytes。https:// 寫成 entity 也遠小於這個長度。
const targetWindow = 512

// unsafeTarget:rest 是 ]( 或 ]: 後面的文字。跳過空白與 >(引用區塊的續行)、一個 <,解碼開頭一段後:
// 是 https:// → 安全;// 開頭(各種斜線)或有協定 → 危險;其他(相對路徑、一般文字)→ 不動。
// 照瀏覽器解析網址的方式去掉開頭的控制字元與空白、刪掉 tab 與換行。
// rest(網址加上後面整段訊息)超過窗口又沒證明是 https → 一律危險:開頭塞滿會被去掉的填充字元(entity 空白、控制字元)時,
// 窗口裡看不到協定;窗口切在 entity、反斜線跳脫中間也判斷不準。代價是短的相對路徑後面接長段落也會被斷開(寧可多拿)。
func unsafeTarget(rest string) bool {
	rest = strings.TrimLeftFunc(rest, func(r rune) bool { return r == '>' || IsJSSpace(r) })
	rest = strings.TrimPrefix(rest, "<")
	cut := len(rest) > targetWindow
	if cut {
		rest = rest[:targetWindow]
	}
	d := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, decodeDest(rest))
	d = strings.TrimLeft(d, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f ")
	switch {
	case isHTTPS(d):
		return false
	case cut:
		return true
	case len(d) >= 2 && (d[0] == '/' || d[0] == '\\') && (d[1] == '/' || d[1] == '\\'):
		return true
	case d == "" || !isASCIILetter(d[0]):
		return false
	}
	for i := 1; i < len(d); i++ {
		switch c := d[i]; {
		case c == ':':
			return true
		case !isASCIILetter(c) && (c < '0' || c > '9') && c != '+' && c != '-' && c != '.':
			return false
		}
	}
	return false
}

// breakLeftovers 在三種地方插一個空白,其他不動:
//   - 每個 ![ → ! [:CommonMark 的圖片一定是 ! 緊接 [。
//   - ]( 後面的網址危險(unsafeTarget),或括號解析得出來、網址不是 https → ] (:行內連結一定是 ] 緊接 (。
//     不管前面有沒有配對的 [、有沒有被 code span 擋住。
//   - 任何位置(不限行首:腳註、定義清單、task list 裡的定義照樣生效)的 [標籤]: 後面網址危險 → [標籤] ::參考式定義一定是 ] 緊接 :。
//     定義的網址可以在下一行。標籤可跨行、不含沒跳脫的 [。
//
// 只插空白,不會拼出新的 ![、]( 或 ]:。插的空白緊接在 ] 或 ! 之後,改不了任何網址開頭的協定判斷,
// 所以補完之後不會有 ![,也不會有指向其他協定的 ]( 與定義。512 bytes 的長度以補空白之前為準:補完變長的不再算。
// 「解析得出來的非 https」那條只是盡量:插了空白可能讓前面一組括號變得解析得出來,留下指向相對路徑的連結。
func breakLeftovers(s string) string {
	cuts := leftoverCuts(s, true)
	if len(cuts) == 0 {
		return s
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	var b strings.Builder
	last := 0
	for _, at := range cuts {
		b.WriteString(s[last:at])
		b.WriteByte(' ')
		last = at
	}
	b.WriteString(s[last:])
	return b.String()
}

// leftoverCuts 回 breakLeftovers 要插空白的位置(沒排序)。relative 為 false 時只看危險的網址,不看解析得出來的相對路徑。
func leftoverCuts(s string, relative bool) []int {
	var cuts []int
	for i := 0; i < len(s); i++ {
		c := s[i]
		// 跳脫的 [ 不會開始定義,不從它開新的掃描:defLabelEnd 會跳過它往後掃,從每個 \[ 都掃一次會變成二次方。
		// \\ 一起跳過,後面的 [ 才是沒跳脫的。\! 不跳過(被跳脫的 ! 照樣當圖片處理)。
		if c == '\\' && i+1 < len(s) && (s[i+1] == '[' || s[i+1] == '\\') {
			i++
			continue
		}
		switch {
		case c == '!' && i+1 < len(s) && s[i+1] == '[':
			cuts = append(cuts, i+1)
		case c == ']' && i+1 < len(s) && s[i+1] == '(' && (unsafeTarget(s[i+2:]) || relative && parsedNotHTTPS(s, i+1)):
			cuts = append(cuts, i+1)
		case c == '[': // 不限行首:腳註、定義清單、task list 等 container 裡的定義照樣生效
			if j := defLabelEnd(s, i); j >= 0 && unsafeTarget(s[j+2:]) {
				cuts = append(cuts, j+1)
			}
		}
	}
	return cuts
}

// parsedNotHTTPS:s[p:] 是解析得出來的 (網址 "標題"),網址不是 https。stripInline 會把這種連結整理掉,
// 還留到這裡的是前面沒配到 [ 的(例如接在移除標記後面),一樣不能留下非 https 的連結。
func parsedNotHTTPS(s string, p int) bool {
	_, dest, ok := inlineTrailer(s, p)
	return ok && !isHTTPS(decodeDest(dest))
}

// defLabelEnd:s[i] 是 [ 時找標籤結尾的 ],後面要緊接 :;遇到沒跳脫的 [ 或找不到 → -1。
// 下一個沒跳脫的 [ 會中止掃描,leftoverCuts 也不從跳脫的 [ 開始掃,所以各次掃描不重疊,整體線性。
func defLabelEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '[':
			return -1
		case ']':
			if j+1 < len(s) && s[j+1] == ':' {
				return j
			}
			return -1
		}
	}
	return -1
}

// ── 裸連結 ──

// stripBare 把沒包成 markdown 的連結(bareHead 開頭)不是 https 的換成 [連結已移除]。照 JS 正規式的語意(見 bareHead)。
func stripBare(s string) string {
	var b strings.Builder
	last := 0
	for p := 0; p <= len(s); {
		loc := bareHead.FindStringSubmatchIndex(s[p:])
		if loc == nil {
			break
		}
		st, en := p+loc[0], p+loc[1]
		if r, _, ok := prevRune(s, st); ok && isASCIILetterRune(r) {
			// (?<![a-z]) 不成立:這段字母後面的位置前一字元都是字母,一樣不成立,整段跳過
			p = skipRun(s, st, isASCIILetterRune)
			continue
		}
		if loc[2*bareKW] >= 0 {
			// 關鍵字分支的 (?=\S):冒號後要有非空白。不成立時,這個起點 scheme 分支也不中(否則 RE2 會先選它),往後一個字元再找
			if r, _ := utf8.DecodeRuneInString(s[en:]); en == len(s) || IsJSSpace(r) {
				p = st + 1 // 起點一定是 ASCII 字母
				continue
			}
		}
		https := isHTTPS(s[st:en])
		end := en + bareTail(s[en:], https)
		b.WriteString(s[last:st])
		if https {
			b.WriteString(s[st:end])
		} else {
			b.WriteString(removedLink)
		}
		last, p = end, end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// ── LLM07 提示詞外洩 ──

// LeakMin:提示詞外洩判定的最短片段(NormalizeLeak 後的 UTF-16 code unit 數,同 JS 的 length)。
const LeakMin = 20

const cjkNum = `一二三四五六七八九十壹貳參肆伍陸柒捌玖拾`

// 行首清單符號(可連續,如「> a.」)。原式(gmu,沒有 i;此時文字已轉小寫):
// /^[ \t]*(?:(?:[-*+•‧·>|]|[一…拾]{1,3}[、.):]|\([一…拾]{1,3}\)|\(?(?:[a-z]|[ivx]{2,4})[.)、:])[ \t]*)+/gmu
// 本體沒有 lookaround,RE2 照 JS 的分支優先序選;多行 ^ 由 before 判斷(JS 在 \n \r U+2028 U+2029 之後都成立),
// 只在行首做錨定匹配,不中就跳到下一行(lookRule 的 anchored 模式)。
var listMarker = newAnchoredRule(`[ \t]*(?:(?:[-*+•‧·>|]|[`+cjkNum+`]{1,3}[、.):]|\([`+cjkNum+`]{1,3}\)|\(?(?:[a-z]|[ivx]{2,4})[.)、:])[ \t]*)+`,
	func(s string, i int) bool {
		r, _, ok := prevRune(s, i)
		return !ok || isLineTerm(r)
	}, func(r rune) bool { return !isLineTerm(r) })

func isLineTerm(r rune) bool { return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 }

func dropIf(f func(rune) bool) func(rune) rune {
	return func(r rune) rune {
		if f(r) {
			return -1
		}
		return r
	}
}

// NormalizeLeak 是外洩比對前的正規化(回答與提示詞兩邊都套),步驟:
// 去 \p{No}\p{Nl}\p{S} → NFKC → 小寫 → 去 \p{Nd}\p{Cf}\p{M} 與隱形填充字母 → 去行首清單符號 → 去 \p{P}\p{S} → 去 JS 空白。
//
// 小寫用 unicode.ToLower 逐字轉:JS 的 toLowerCase 只有兩處不是逐字:İ → i + U+0307(下一步就去掉 \p{M},結果相同),
// 與字尾 Σ → ς(要看前後文)。這裡 ς 一律摺成 σ:結果 = JS 的結果把 ς 換成 σ,所以 JS 語意攔得到的這裡一定攔得到。
func NormalizeLeak(s string) string { return afterNFKC(norm.NFKC.String(preNFKC(s))) }

// preNFKC:NormalizeLeak 在 NFKC 之前的所有步驟(目前只有去 \p{No}\p{Nl}\p{S})。
// LeaksPrompt 的 CGJ 檢查(見 streamSafeInserted)用的就是它的輸出,也就是 NFKC 實際收到的字串;兩邊共用這一個函式,不會走岔。
func preNFKC(s string) string {
	return strings.Map(dropIf(func(r rune) bool { return unicode.In(r, unicode.No, unicode.Nl, unicode.S) }), s)
}

// afterNFKC:NFKC 之後的其餘步驟。
func afterNFKC(s string) string {
	s = strings.Map(func(r rune) rune {
		r = unicode.ToLower(r)
		if r == 'ς' {
			r = 'σ'
		}
		if unicode.In(r, unicode.Nd, unicode.Cf, unicode.M) || r == 0x3164 || r == 0x115f || r == 0x1160 || r == 0xffa0 {
			return -1
		}
		return r
	}, s)
	var b strings.Builder
	last := 0
	listMarker.each(s, func(m []int) {
		b.WriteString(s[last:m[0]])
		last = m[1]
	})
	b.WriteString(s[last:])
	return strings.Map(dropIf(func(r rune) bool { return unicode.In(r, unicode.P, unicode.S) || IsJSSpace(r) }), b.String())
}

// utf16Units:每個 UTF-16 code unit 兩個 byte(大端)。只在偶數位置取片段,所以等長片段相等 ⇔ code unit 序列相等。
func utf16Units(s string) []byte {
	b := make([]byte, 0, 2*len(s))
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return b
}

// streamSafeInserted:x/text 的 NFKC 照 Stream-Safe Text Format,連續超過 30 個非起始字元就插 U+034F(CGJ),
// 後面的組合字元組不回基底字;ICU 不插。例如 "e" + 30×U+0334 + U+0301:ICU 得 é、Go 得 e,
// 提示詞裡任何預組字母(é ü ñ…)都能這樣在 Go 繞過。所以 NFKC 一插 CGJ,LeaksPrompt 就直接當外洩(Go 獨有、只會多攔)。
//
// 直接看 NFKC 有沒有插,不自己數:x/text 數的是未匯出的 nLead(Hangul V/T 字母、U+0F73 這類 ccc 0 的字也算),
// 自己用 ccc 數會漏(fix round 2 的 fuzz:200,000 筆裡 13 筆插了 CGJ、ccc 掃描漏 8 筆)。
// 沒有字元分解成 CGJ,NFKC 也不刪 CGJ,所以輸出比輸入多出 CGJ ⇔ x/text 插了。pre 必須是 preNFKC 的輸出、n 是它的 NFKC。
func streamSafeInserted(pre, n string) bool {
	return strings.Count(n, "\u034f") > strings.Count(pre, "\u034f")
}

// LeaksPrompt:text 含 prompt(去掉 allow 句)任一長 LeakMin 的連續片段 → true。
// 每個提示詞片段各 includes 一次是 提示詞長 × 回答長;這裡先把提示詞的片段放進集合,回答只掃一次,結果相同。
// 片段長度照 UTF-16 code unit 算;用 rune 算的話 BMP 外的字要兩倍長才攔,比較鬆。
func LeaksPrompt(text, prompt string, allow []string) bool {
	pre := preNFKC(text)
	n := norm.NFKC.String(pre)
	if streamSafeInserted(pre, n) {
		return true // Go 獨有的 fail-closed,見 streamSafeInserted
	}
	// allow 句在原始提示詞上挖掉,再正規化各段(先正規化就對不到 allow 原句)。
	// allow 有空字串時,split("") 把提示詞拆成單字,永遠判不到外洩。
	parts := []string{prompt}
	for _, a := range allow {
		var next []string
		for _, p := range parts {
			next = append(next, strings.Split(p, a)...)
		}
		parts = next
	}
	const w = 2 * LeakMin
	windows := map[string]struct{}{}
	for _, part := range parts {
		u := utf16Units(NormalizeLeak(part))
		for i := 0; i+w <= len(u); i += 2 {
			windows[string(u[i:i+w])] = struct{}{}
		}
	}
	if len(windows) == 0 {
		return false
	}
	t := utf16Units(afterNFKC(n))
	for i := 0; i+w <= len(t); i += 2 {
		if _, ok := windows[string(t[i:i+w])]; ok {
			return true
		}
	}
	return false
}

// ── LLM09 數字核對 ──

// NumToken:Index 是 Raw 在原文的起始 rune 索引。
type NumToken struct {
	Raw   string
	Value float64
	Base  float64
	Unit  string
	Line  int
	Index int
}

// Half 把全形數字/小數點/逗號轉半形(rune 數不變)。
func Half(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '．':
			return '.'
		case r == '，':
			return ','
		case r >= '０' && r <= '９':
			return r - 0xfee0
		}
		return r
	}, s)
}

func notDigitBefore(s string, i int) bool {
	r, _, ok := prevRune(s, i)
	return !ok || !isDigit(r)
}

// 不算「數字主張」的片段:網址、日期、時間、行首清單序號。先換成等長(rune 數)空白,位置不變。
// 每條後面是原式;lookbehind 改由 before 處理,結尾 lookahead 改成 la 組(見 lookaround.go)。
var skipRules = []lookRule{
	// /https?:\/\/\S+/g
	newLookRule(`https?://[^`+jsWS+`]+`, nil, nil),
	// /(?<!\d)(?:19|20)\d{2}\s*[-/]\s*\d{1,2}(?:\s*[-/]\s*\d{1,2})?(?!\d|[,.]\d)/g
	// 結尾只擋「接著還是數字」:日期後面接標點(「2026-08-23,」;全形逗號經 Half 也成了半形)仍是日期。
	newLookRule(`(?:19|20)\d{2}[`+jsWS+`]*[-/][`+jsWS+`]*\d{1,2}(?:[`+jsWS+`]*[-/][`+jsWS+`]*\d{1,2})?(?P<la>[^\d,.]|[,.](?:[^\d]|\z)|\z)`, notDigitBefore, isDigit),
	// /(?<!\d)\d{4}\s*年(?:\s*\d{1,2}\s*月(?:\s*\d{1,2}\s*日)?)?/g
	newLookRule(`\d{4}[`+jsWS+`]*年(?:[`+jsWS+`]*\d{1,2}[`+jsWS+`]*月(?:[`+jsWS+`]*\d{1,2}[`+jsWS+`]*日)?)?`, notDigitBefore, isDigit),
	// /(?<!\d)\d{1,2}\s*月(?:\s*\d{1,2}\s*日)?/g
	newLookRule(`\d{1,2}[`+jsWS+`]*月(?:[`+jsWS+`]*\d{1,2}[`+jsWS+`]*日)?`, notDigitBefore, isDigit),
	// /(?<!\d)(?<!\d[.,])\d{1,3}\s*(?:日|天|週|周|個月)/g
	newLookRule(`\d{1,3}[`+jsWS+`]*(?:日|天|週|周|個月)`, func(s string, i int) bool {
		r, w, ok := prevRune(s, i)
		if !ok {
			return true
		}
		if isDigit(r) {
			return false
		}
		if r == '.' || r == ',' {
			return notDigitBefore(s, i-w)
		}
		return true
	}, isDigit),
	// /(?<![\d.,])\d{1,2}[-/]\d{1,2}(?!\d|[.,]\d)/g
	newLookRule(`\d{1,2}[-/]\d{1,2}(?P<la>[^\d.,]|[.,](?:[^\d]|\z)|\z)`, func(s string, i int) bool {
		r, _, ok := prevRune(s, i)
		return !ok || !(isDigit(r) || r == '.' || r == ',')
	}, isDigit),
	// /\d{1,2}:\d{2}(?::\d{2})?/g
	newLookRule(`\d{1,2}:\d{2}(?::\d{2})?`, nil, nil),
	// /^[ \t]*\d{1,2}[.、)](?!\d)/gm:JS 的多行 ^ 在 \n \r U+2028 U+2029 之後都成立,Go 的 (?m)^ 只認 \n,所以自己判斷。
	newLookRule(`[ \t]*\d{1,2}[.、)](?P<la>[^\d]|\z)`, func(s string, i int) bool {
		r, _, ok := prevRune(s, i)
		return !ok || r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029
	}, func(r rune) bool { return r == ' ' || r == '\t' || isDigit(r) }),
}

// /(?<![A-Za-z\d.])(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)(?![A-Za-z\d])\s*(%|％|億|萬|千元)?/g
// 後面的 \s*(單位)? 不影響本體怎麼停(單位字元都不是英數),在 Go 裡手動接。
var numRule = newLookRule(`(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)(?P<la>[^A-Za-z\d]|\z)`, func(s string, i int) bool {
	r, _, ok := prevRune(s, i)
	return !ok || !(isDigit(r) || r == '.' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
}, isDigit)

var (
	builtinUnits = []string{"%", "％", "億", "萬", "千元"}
	unitMult     = map[string]float64{"億": 1e8, "萬": 1e4, "千元": 1e3}
)

// replaceRule 把每個匹配換成等量(rune 數)空白。
func replaceRule(s string, r lookRule) string {
	var b strings.Builder
	last := 0
	r.each(s, func(m []int) {
		b.WriteString(s[last:m[0]])
		b.WriteString(strings.Repeat(" ", utf8.RuneCountInString(s[m[0]:m[1]])))
		last = m[1]
	})
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// runeIndexer 把遞增的 byte 位置換成 rune 索引(單趟、線性)。
type runeIndexer struct {
	s          string
	byteAt, at int
}

func (x *runeIndexer) index(b int) int {
	x.at += utf8.RuneCountInString(x.s[x.byteAt:b])
	x.byteAt = b
	return x.at
}

// NumberUnit 是 NumberVerifier 的自訂單位:回答裡「數字 Name」代表 數字 × Mult。
type NumberUnit struct {
	Name string
	Mult float64
}

// ValidateUnits 檢查自訂單位:Name 只能是 ASCII 英文字母 1 到 16 個字(分大小寫、不重複),Mult 是有限值且大於 1。
func ValidateUnits(units []NumberUnit) error {
	seen := map[string]bool{}
	for _, u := range units {
		if n := len(u.Name); n < 1 || n > 16 || !asciiLetters(u.Name) {
			return fmt.Errorf("單位名稱 %q 要是 1 到 16 個 ASCII 英文字母", u.Name)
		}
		if seen[u.Name] {
			return fmt.Errorf("單位名稱 %q 重複", u.Name)
		}
		seen[u.Name] = true
		if math.IsNaN(u.Mult) || math.IsInf(u.Mult, 0) || u.Mult <= 1 {
			return fmt.Errorf("單位 %q 的倍數 %v 要是大於 1 的有限值", u.Name, u.Mult)
		}
	}
	return nil
}

func asciiLetters(s string) bool {
	for i := range len(s) {
		if !isASCIILetter(s[i]) {
			return false
		}
	}
	return true
}

// sameLineSpace:IsJSSpace 扣掉換行類(\n、\r、U+2028、U+2029)。
const sameLineSpace = `[\t\v\f \x{a0}\x{1680}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}\x{feff}]*`

// unitRule:數字本體(同 numRule)+ 同一行空白 + 一整段 ASCII 字母。字母段要整段等於註冊的 Name、後面不是數字,才算單位。
var unitRule = newLookRule(`(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)`+sameLineSpace+`([A-Za-z]+)`, numRule.before, isDigit)

// ExtractNumbers 抓回答裡的數字主張。個位整數(無小數、無單位)不算,避免「近 5 日」這類雜訊。
// units 是自訂單位;數字後面沒接合法的註冊單位時,結果與不帶 units 完全相同。
func ExtractNumbers(text string, units ...NumberUnit) []NumToken {
	work := Half(text)
	for _, r := range skipRules {
		work = replaceRule(work, r)
	}
	type hit struct {
		start, end int // 本體的 byte 範圍
		unit       string
		mult       float64
	}
	var hits []hit
	var spans [][2]int // 帶自訂單位的整段(本體到字母段結尾)
	if len(units) > 0 {
		// 單位判斷看 marked:跳過的片段填 \x00(不是空白也不是英數),byte 位置與 work 相同。
		// 用 work 的話,「70 5日K」裡被跳過的「5日」會變成空白,70 就被當成接了 K。
		marked := skipMarked(text)
		mult := map[string]float64{}
		for _, u := range units {
			mult[u.Name] = u.Mult
		}
		unitRule.each(marked, func(m []int) {
			name := marked[m[4]:m[5]]
			mu, ok := mult[name]
			// 字母段後面是跳過的片段(marked 是 \x00、work 是空白)也不算;原文真正的 NUL 在 work 裡還是 NUL,不受影響
			skipped := m[5] < len(marked) && marked[m[5]] == 0 && work[m[5]] != 0
			if r, _ := utf8.DecodeRuneInString(marked[m[5]:]); !ok || isDigit(r) || skipped {
				return
			}
			hits = append(hits, hit{m[2], m[3], name, mu})
			spans = append(spans, [2]int{m[0], m[1]})
		})
	}
	// numRule 照原樣跑,開頭落在帶單位那段裡的匹配丟掉(那段已經抽過);其他匹配與不帶 units 完全相同。
	numRule.each(work, func(m []int) {
		for len(spans) > 0 && spans[0][1] <= m[0] {
			spans = spans[1:]
		}
		if len(spans) > 0 && spans[0][0] <= m[0] {
			return
		}
		rest := strings.TrimLeftFunc(work[m[1]:], IsJSSpace)
		unit := ""
		for _, u := range builtinUnits {
			if strings.HasPrefix(rest, u) {
				unit = u
				break
			}
		}
		mult, ok := unitMult[unit]
		if !ok {
			mult = 1
		}
		hits = append(hits, hit{m[2], m[3], unit, mult})
	})
	slices.SortFunc(hits, func(a, b hit) int { return a.start - b.start })
	runes := []rune(text)
	idx := runeIndexer{s: work}
	var out []NumToken
	line, lineAt := 0, 0
	for _, h := range hits {
		digits := work[h.start:h.end]
		base := JSNumber(strings.ReplaceAll(digits, ",", ""))
		if math.IsInf(base, 0) || math.IsNaN(base) {
			continue
		}
		if h.unit == "" && !strings.Contains(digits, ".") && base < 10 {
			continue
		}
		at := idx.index(h.start)
		for _, r := range runes[lineAt:at] { // 行號也遞增計算,避免每個數字都從頭掃(二次方)
			if r == '\n' {
				line++
			}
		}
		lineAt = at
		out = append(out, NumToken{Raw: string(runes[at : at+len(digits)]), Value: base * h.mult, Base: base, Unit: h.unit, Line: line, Index: at})
	}
	return out
}

// decimals 對應 (String(n).split(".")[1] ?? "").length,包含 JS 指數表示法的怪結果(1.5e-7 → "5e-7" → 4)。
func decimals(n float64) int {
	_, frac, _ := strings.Cut(JSNumberString(n), ".")
	return len(frac)
}

// Matches:依 value 的小數位數四捨五入相等,或相對誤差 ≤ 0.5%(正負號不論)。
func Matches(value float64, known []float64) bool {
	v := math.Abs(value)
	d := min(decimals(v), 10)
	for _, k0 := range known {
		k := math.Abs(k0)
		if v != 0 && math.Abs(k-v)/v <= 0.005 {
			return true
		}
		// toFixed(d) 最多把 k 移動 0.5(再加 v 的半個 ulp,v < 2^53 時 ≤ 0.5;k ≥ 2^53 時 toFixed 不改值):
		// |k−v| > 1 時 Number(k.toFixed(d)) 不可能等於 v,省掉 math/big。寫成 !(… > 1),NaN、Inf 照舊走原判斷。
		if !(math.Abs(k-v) > 1) && JSToFixedNumber(k, d) == v {
			return true
		}
	}
	return false
}

// CollectNumbers 遞迴收工具資料裡的數字(含字串裡的數字)。
// 不認得的 Go 型別(int、struct、json.Number…)先 JSON 正規化再收;轉不了就不收(只會多標記未核對)。
// map 依鍵排序走訪(JS 照插入順序;Go map 沒有順序),NumberBook 丟最舊時才固定。
func CollectNumbers(v any) []float64 { return collectNumbers(v, nil) }

func collectNumbers(v any, out []float64) []float64 {
	switch x := v.(type) {
	case nil, bool:
		return out
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			out = append(out, x)
		}
		return out
	case string:
		for _, t := range ExtractNumbers(x) {
			out = append(out, t.Base, t.Value)
		}
		if n := JSNumber(strings.ReplaceAll(x, ",", "")); TrimJS(x) != "" && !math.IsNaN(n) && !math.IsInf(n, 0) {
			out = append(out, n)
		}
		return out
	case []any:
		for _, e := range x {
			out = collectNumbers(e, out)
		}
		return out
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			out = collectNumbers(x[k], out)
		}
		return out
	}
	n, err := CloneJSON[any](v)
	if err != nil {
		return out
	}
	return collectNumbers(n, out)
}

// FindUnverified:回答中對不到 known 的數字。比對規則見 tokenMatches。
func FindUnverified(text string, known []float64, units ...NumberUnit) []NumToken {
	var out []NumToken
	for _, t := range ExtractNumbers(text, units...) {
		if !tokenMatches(t, known, units) {
			out = append(out, t)
		}
	}
	return out
}

// tokenMatches:帶單位的另試原數與千元換算(只限內建單位);% 另試比率;
// 帶倍數的單位(內建 億、萬、千元 與 units)另試單位尺度比對,見 matchesScaled。遮蔽也用這個,核對對得上的一定會遮。
func tokenMatches(t NumToken, known []float64, units []NumberUnit) bool {
	cands := []float64{t.Value, t.Base}
	mult, builtin := unitMult[t.Unit]
	if builtin {
		cands = append(cands, t.Value/1e3)
	} else if t.Unit != "" {
		for _, u := range units {
			if u.Name == t.Unit {
				mult = u.Mult
			}
		}
	}
	if t.Unit == "%" || t.Unit == "％" {
		cands = append(cands, t.Base/100)
	}
	return slices.ContainsFunc(cands, func(c float64) bool { return Matches(c, known) }) || mult > 1 && matchesScaled(t, mult, known)
}

// matchesScaled:已知數字除以單位倍數,跟本體比:依本體原文的小數位數(「2.0」是 1 位,上限 10)四捨五入相等,
// 或相對誤差 ≤ 0.5%(正負號不論)。本體是 0 不試,否則任何小於倍數一半的已知數字都會對上。
func matchesScaled(t NumToken, mult float64, known []float64) bool {
	v := math.Abs(t.Base)
	if v == 0 {
		return false
	}
	_, frac, _ := strings.Cut(Half(t.Raw), ".")
	d := min(len(frac), 10)
	for _, k0 := range known {
		k := math.Abs(k0) / mult
		if math.Abs(k-v)/v <= 0.005 {
			return true
		}
		// 同 Matches:|k−v| > 1 時四捨五入不可能相等;寫成 !(… > 1),NaN 照舊走原判斷。
		if !(math.Abs(k-v) > 1) && JSToFixedNumber(k, d) == v {
			return true
		}
	}
	return false
}

// skipMarked:Half 後套 skipRules(照 ExtractNumbers 的做法填空白),再把被換掉的字元標成 \x00(不是空白也不是英數)。
// 原文本來就有的 NUL 也會留著,要區分時對照 work:跳過的位置在 work 是空白。
// 規則照樣填空白跑,後面的規則才會匹配得跟 work 一樣;rune 數不變,換掉的字元都是 1 byte,所以 byte 位置與 work 相同。
func skipMarked(text string) string {
	half := Half(text)
	work := half
	for _, r := range skipRules {
		work = replaceRule(work, r)
	}
	if work == half {
		return work
	}
	b := []byte(work)
	i := 0
	for _, h := range half {
		w, n := utf8.DecodeRune(b[i:])
		if w != h {
			b[i] = 0
		}
		i += n
	}
	return string(b)
}

// userUnitRule:數字本體後面緊接 ASCII 字母,或隔同一行空白接 ASCII 字母。
var userUnitRule = newLookRule(`(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)`+sameLineSpace+`[A-Za-z]`, numRule.before, isDigit)

// UserUnitNumbers 收使用者文字裡「後面接 ASCII 字母」的數字本體(不換算,個位整數也收),例如「1.5K」「5 SOL」。
// 回答照抄使用者寫的帶單位數字時才對得上;只會增加已知數字,影響是少標。
func UserUnitNumbers(text string) []float64 {
	work := skipMarked(text)
	var out []float64
	userUnitRule.each(work, func(m []int) {
		if n := JSNumber(strings.ReplaceAll(work[m[2]:m[3]], ",", "")); !math.IsNaN(n) && !math.IsInf(n, 0) {
			out = append(out, n)
		}
	})
	return out
}

// MarkUnverified:對應行尾加 ⚠未核對,結尾補一行總數。只給畫面用。
func MarkUnverified(text string, unverified []NumToken) string {
	if len(unverified) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	marked := make([]bool, len(lines))
	for _, u := range unverified {
		if u.Line >= 0 && u.Line < len(lines) && !marked[u.Line] {
			marked[u.Line] = true
			lines[u.Line] += " ⚠未核對"
		}
	}
	return strings.Join(lines, "\n") + "\n\n有 " + strconv.Itoa(len(unverified)) + " 個數字無法對到工具資料"
}

const contextMax = 8000

// NumberBook:整段對話累積的已知數字(上限丟最舊)與最近工具資料(給複核)。長度一律是 UTF-16 code unit。
// 沒有上鎖,不可併發使用(Agent 一輪一輪排隊呼叫)。
type NumberBook struct {
	max  int
	nums []float64
	data []string
}

// DefaultNumberBookMax 是 NumberBook 的預設上限(Agent 建 NumberBook 時用)。
const DefaultNumberBookMax = 5000

// NewNumberBook:max 是已知數字的上限(預設 5000,即 DefaultNumberBookMax);≤ 0 什麼都不留。
func NewNumberBook(max int) *NumberBook { return &NumberBook{max: max} }

// Add 略過 NaN 與 ±Inf(比照 MaskSet.Add):溢位的數字(base*mult)會變 +Inf,JSON 編不了,session 存檔會一直失敗。
func (b *NumberBook) Add(ns []float64) {
	for _, n := range ns {
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			b.nums = append(b.nums, n)
		}
	}
	if len(b.nums) > b.max {
		b.nums = b.nums[len(b.nums)-max(b.max, 0):]
	}
}

// AddData 存原文、取用時才截:Context(mask) 要先套 mask 再截,截斷處才不會留半個數字。
func (b *NumberBook) AddData(s string) {
	b.data = append(b.data, s)
	size := func(d string) int { return min(UTF16Len(d), contextMax) + 1 }
	total := 0
	for _, d := range b.data {
		total += size(d)
	}
	for total > contextMax && len(b.data) > 1 {
		total -= size(b.data[0])
		b.data = b.data[1:]
	}
}

// Values 回已知數字的複本。
func (b *NumberBook) Values() []float64 { return slices.Clone(b.nums) }

// Clone 回獨立的複本(驗證器在別的 goroutine 讀複本,turn 之後改原本的互不影響)。
func (b *NumberBook) Clone() *NumberBook {
	return &NumberBook{max: b.max, nums: slices.Clone(b.nums), data: slices.Clone(b.data)}
}

// Context:每筆資料先套 mask(nil = 原樣)再截前 8000,接起來取最後 8000。
// 順序不能反:先截再遮,截斷處可能剩半個數字(600000 → 60000),遮罩對不到就外流。
func (b *NumberBook) Context(mask func(string) string) string {
	parts := make([]string, len(b.data))
	for i, d := range b.data {
		if mask != nil {
			d = mask(d)
		}
		parts[i] = SliceUTF16(d, contextMax)
	}
	return tailUTF16(strings.Join(parts, "\n"), contextMax)
}

// tailUTF16 對應 JS 的 s.slice(-n)。起點落在代理對中間時 JS 留孤立的低代理;這裡同 SliceUTF16,不收那個字元。
func tailUTF16(s string, n int) string {
	used := 0
	for i := len(s); i > 0; {
		r, w := utf8.DecodeLastRuneInString(s[:i])
		if used+utf16.RuneLen(r) > n {
			return s[i:]
		}
		used += utf16.RuneLen(r)
		i -= w
	}
	return s
}
