package entity

import (
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 切到雲端時遮敏感數字(spec 6.4):遮蔽集合裡的數字換成 MASK。
// 純函式;數字抽取與比對沿用 output.go。寧可多遮:小數字撞到集合也遮。

// MASK 是遮蔽後的替代字串。
const MASK = "▇▇"

// MaskSet 是遮蔽集合:只增不減,每個數字同時存原值與 trunc。順序照加入順序(與 JS Set 相同)。
type MaskSet struct {
	seen map[float64]bool
	nums []float64
}

// NewMaskSet 對應 MaskSet.from。
func NewMaskSet(nums ...float64) *MaskSet {
	s := &MaskSet{}
	s.Add(nums)
	return s
}

// Add 略過 NaN 與 ±Inf。
func (s *MaskSet) Add(nums []float64) {
	if s.seen == nil {
		s.seen = map[float64]bool{}
	}
	for _, n := range nums {
		if math.IsNaN(n) || math.IsInf(n, 0) {
			continue
		}
		for _, v := range []float64{n, math.Trunc(n)} {
			if v == 0 {
				v = 0 // -0 與 0 視為同一個(JS Set 的 SameValueZero)
			}
			if !s.seen[v] {
				s.seen[v] = true
				s.nums = append(s.nums, v)
			}
		}
	}
}

func (s *MaskSet) Has(n float64) bool { return s.seen[n] }

func (s *MaskSet) Values() []float64 { return slices.Clone(s.nums) }

func (s *MaskSet) MarshalJSON() ([]byte, error) { return json.Marshal(s.Values()) }

func (s *MaskSet) UnmarshalJSON(b []byte) error {
	var nums []float64
	if err := json.Unmarshal(b, &nums); err != nil {
		return err
	}
	*s = MaskSet{}
	s.Add(nums)
	return nil
}

// hit:個位整數(1–9)只在集合裡剛好有它才算命中(Matches 的四捨五入會讓 4.5–5.5 都撞到 5);其餘沿用 Matches。
func hit(n float64, known []float64, isInt bool) bool {
	if isInt && math.Abs(n) < 10 {
		return n != 0 && slices.Contains(known, math.Abs(n))
	}
	return Matches(n, known)
}

// ExtractNumbers 刻意略過的(output guard 要少誤報,這裡要多遮):黏英文字(TWD600、600USD、1000shares)、
// K/M/B 後綴(450K、1.05M)、日期/序號裡的數字、個位整數。另跑一輪。
// 不照原式的 lookbehind (?<![\d.])(?<!\d,):接在「.」或「數字,」後面的數字(v.1234、5,1234)也要比對,寧可多遮。
// 掃描點一定落在非數字字元上(la 組吃掉的是非數字),本體開頭前面不會是數字,所以不需要 lookbehind。
// 後綴是可選的、而且後綴字母不是數字,不影響本體怎麼停,所以在 Go 裡手動接。
var looseRule = newLookRule(`(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)(?P<la>[^\d]|\z)`, nil, nil)

// groupRule:用分隔符號接起來的一整串數字(1.234.567,89、1 234 567、1'234'567、1_234_567)。
var groupRule = regexp.MustCompile(`\d+(?:[.,'’_ \x{a0}\x{2009}\x{202f}]\d+)+`)

// groupHit:整串去掉分隔符號後的整數,以及把最後一個 . 或 , 當小數點的值,任一個命中就算;mults 是整串後面的單位倍數。
func groupHit(run string, known, mults []float64) bool {
	i := strings.LastIndexAny(run, ".,")
	return hitUnit(onlyDigits(run), true, known, mults) || i >= 0 && hitUnit(onlyDigits(run[:i])+"."+onlyDigits(run[i+1:]), false, known, mults)
}

// hitUnit:digits(只有數字與一個小數點)本身命中,或乘上 mults 任一個倍數後命中(跟寬鬆規則的單位比對一樣)。
func hitUnit(digits string, isInt bool, known, mults []float64) bool {
	base := JSNumber(digits)
	return hit(base, known, isInt) || slices.ContainsFunc(mults, func(m float64) bool {
		return Matches(base*m, known) || matchesScaled(NumToken{Raw: digits, Base: base}, m, known)
	})
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if isDigit(r) {
			return r
		}
		return -1
	}, s)
}

// maxGroups:分組子串最多幾段(6 段 = 10^18,超過 float64 能精確表示的範圍,再長的只剩整串比對)。
const maxGroups = 6

// groupSpans 回傳 run 裡要遮的位置(相對 run 的 byte 區間,遞增、不重疊)。mults 是 run 後面的單位倍數(unitAfter),
// 只有整串與接到最後一段的子串緊接著單位,才照倍數比對。
// 整串命中 → 整串。否則從每一段開始,試格式正確的分組子串:第一段 1–3 位、後面每段剛好 3 位、分隔符號一致,
// 可再接一個不同於分組符號的 . 或 , 與小數段;單一段接 . 或 , 與小數段也算。每個起點取命中的最長那個,各起點的範圍取聯集。
// 整串會把隔一個分隔符號的鄰近數字也接進來(Q3 1 234 567、1.234.567,89 1.000,00),只比整串會漏。
// ponytail: 每個起點最多延伸 maxGroups 段,總量線性;更長的分組數字只靠整串比對。
func groupSpans(run string, known, mults []float64) [][2]int {
	if groupHit(run, known, mults) {
		return [][2]int{{0, len(run)}}
	}
	// groupRule 保證「一段數字、一個分隔符號」交錯
	var gs [][2]int
	var seps []rune
	for i := 0; ; {
		j := i
		for j < len(run) && isDigit(rune(run[j])) {
			j++
		}
		gs = append(gs, [2]int{i, j})
		if j == len(run) {
			break
		}
		r, w := utf8.DecodeRuneInString(run[j:])
		seps = append(seps, r)
		i = j + w
	}
	seg := func(i int) string { return run[gs[i][0]:gs[i][1]] }
	tailMults := func(e int) []float64 { // 只有接到最後一段的子串後面緊接著單位
		if e == len(gs)-1 {
			return mults
		}
		return nil
	}
	var out [][2]int
	for s := 0; s < len(gs); s++ {
		last := -1 // 從 s 開始、命中的最長子串的最後一段
		digits := seg(s)
		for e := s; e < s+maxGroups && e < len(gs); e++ {
			if e > s {
				if len(seg(s)) > 3 || seps[e-1] != seps[s] || len(seg(e)) != 3 {
					break
				}
				digits += seg(e)
				if hitUnit(digits, true, known, tailMults(e)) {
					last = e
				}
			}
			if d := e < len(seps) && (seps[e] == '.' || seps[e] == ','); d && (e == s || seps[e] != seps[s]) &&
				hitUnit(digits+"."+seg(e+1), false, known, tailMults(e+1)) {
				last = e + 1
			}
		}
		if last < 0 {
			continue
		}
		// 每個起點都試、命中範圍取聯集:命中的數字可能把鄰居第一段當成小數吃掉(1.234.567,2.345.678),
		// 從命中後面才接著找會漏掉鄰居剩下的段。起點遞增,跟上一個範圍重疊就合併。
		if n := len(out); n > 0 && gs[s][0] < out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], gs[last][1])
		} else {
			out = append(out, [2]int{gs[s][0], gs[last][1]})
		}
	}
	return out
}

var suffixMult = map[byte]float64{'k': 1e3, 'K': 1e3, 'm': 1e6, 'M': 1e6, 'b': 1e9, 'B': 1e9}

func isASCIILetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

type span struct{ at, n int }

// unionSpans 排序並合併重疊或相接的 span,給 spliceAll 用。
func unionSpans(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return a.at - b.at })
	var out []span
	for _, sp := range spans {
		if n := len(out); n > 0 && sp.at <= out[n-1].at+out[n-1].n {
			out[n-1].n = max(out[n-1].n, sp.at+sp.n-out[n-1].at)
			continue
		}
		out = append(out, sp)
	}
	return out
}

// spliceAll 把遞增、不重疊的 span(rune 索引)一次換成 MASK。
// 每命中一次就 slice 重組整串會變成 O(n) × 命中數 = 二次方;這裡單趟重建。
func spliceAll(rs []rune, spans []span) []rune {
	if len(spans) == 0 {
		return rs
	}
	out := make([]rune, 0, len(rs))
	last := 0
	for _, sp := range spans {
		out = append(out, rs[last:sp.at]...)
		out = append(out, []rune(MASK)...)
		last = sp.at + sp.n
	}
	return append(out, rs[last:]...)
}

var (
	leadSpace = regexp.MustCompile(`^` + sameLineSpace)
	cjkPrefix = map[rune]float64{'十': 10, '百': 100, '千': 1e3}
)

// unitAfter:數字後面(可隔同一行空白)的倍數;沒有回 nil。
// 整段 ASCII 字母等於註冊單位 → 它的倍數;單一字母 K/M/B(大小寫都算)→ 1e3/1e6/1e9,註冊了同名單位也照試(兩個都回);
// 中文 萬、億、千元,以及 十/百/千 接 萬/億(「5千萬」)。寧可多遮:「5 m」也當 5e6 試。
func unitAfter(rest string, custom map[string]float64) []float64 {
	rest = rest[len(leadSpace.FindString(rest)):]
	n := 0
	for n < len(rest) && isASCIILetter(rest[n]) {
		n++
	}
	if n > 0 {
		var ms []float64
		if v, ok := custom[rest[:n]]; ok {
			ms = append(ms, v)
		}
		if v, ok := suffixMult[rest[0]]; ok && n == 1 {
			ms = append(ms, v)
		}
		return ms
	}
	if strings.HasPrefix(rest, "千元") {
		return []float64{1e3}
	}
	r, w := utf8.DecodeRuneInString(rest)
	p := 1.0
	if v, ok := cjkPrefix[r]; ok {
		p = v
		r, _ = utf8.DecodeRuneInString(rest[w:])
	}
	switch r {
	case '萬':
		return []float64{p * 1e4}
	case '億':
		return []float64{p * 1e8}
	}
	return nil
}

// MaskText 把命中集合的數字 token 換成 MASK。units 是自訂單位(呼叫端已驗過);第一輪照 FindUnverified 的規則比對(tokenMatches)。
func MaskText(text string, set *MaskSet, units ...NumberUnit) string {
	known := set.Values()
	custom := make(map[string]float64, len(units))
	for _, u := range units {
		custom[u.Name] = u.Mult
	}
	// 每一輪都在兩份文字上比對,命中範圍取聯集後一次換掉:
	//   - 原文:分組子串先換掉的話,整串帶倍數的金額(1,234,567,890K,由寬鬆規則比對)就比對不到,尾段會留下來。
	//   - 前面幾輪命中的字逐字換成 ▇ 的文字(字數不變,位置對得上):48,711K 的 48 換掉後,711K 才是獨立的數字。
	var spans []span
	tr, hr := []rune(text), []rune(Half(text))
	h := string(hr)
	idx := runeIndexer{s: h}
	for _, m := range groupRule.FindAllStringIndex(h, -1) {
		for _, g := range groupSpans(h[m[0]:m[1]], known, unitAfter(h[m[1]:], custom)) {
			at := idx.index(m[0] + g[0])
			spans = append(spans, span{at, idx.index(m[0]+g[1]) - at})
		}
	}
	for _, src := range []string{text, blankSpans(tr, spans)} {
		for _, t := range ExtractNumbers(src, units...) {
			if tokenMatches(t, known, units) {
				spans = append(spans, span{t.Index, utf8.RuneCountInString(t.Raw)})
			}
		}
	}
	for _, src := range []string{h, blankSpans(hr, spans)} {
		idx := runeIndexer{s: src} // 只能往前走,每份文字各建一個
		looseRule.each(src, func(m []int) {
			digits := src[m[2]:m[3]]
			base := JSNumber(strings.ReplaceAll(digits, ",", ""))
			scaled := func(mult float64) bool {
				return Matches(base*mult, known) || matchesScaled(NumToken{Raw: digits, Base: base}, mult, known)
			}
			if hit(base, known, !strings.Contains(digits, ".")) || slices.ContainsFunc(unitAfter(src[m[1]:], custom), scaled) {
				spans = append(spans, span{idx.index(m[0]), utf8.RuneCountInString(digits)})
			}
		})
	}
	return string(spliceAll([]rune(text), unionSpans(spans)))
}

// blankSpans 把 spans 範圍內的字逐字換成 ▇(不是數字,字數不變),讓後面的比對看到換掉之後的邊界。
func blankSpans(rs []rune, spans []span) string {
	out := slices.Clone(rs)
	for _, sp := range spans {
		for i := sp.at; i < sp.at+sp.n && i < len(out); i++ {
			out[i] = '▇'
		}
	}
	return string(out)
}

// maskValue:toolCall args 裡的字串與鍵名 MaskText,命中的數字換成 MASK 字串(歷史訊息,不再驗 schema)。
// Go 的 any 可能裝任意型別;不認得的先 JSON 正規化再遮,連 JSON 都轉不了就整個換成 MASK(fail-closed)。
func maskValue(v any, set *MaskSet, units []NumberUnit) any {
	switch x := v.(type) {
	case nil, bool:
		return x
	case string:
		return MaskText(x, set, units...)
	case float64:
		if hit(x, set.Values(), x == math.Trunc(x) && !math.IsInf(x, 0)) {
			return MASK
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskValue(e, set, units)
		}
		return out
	case map[string]any:
		// 鍵名也遮。遮完撞名時依原鍵排序加 _2、_3…,結果固定(Go map 沒有順序),值不會互蓋。
		// next 記每個 base 下一個要試的尾碼:試過被占的不再試,N 個鍵撞同一個 base 也是線性。
		out := make(map[string]any, len(x))
		next := map[string]int{}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			base := MaskText(k, set, units...)
			key := base
			for _, dup := out[key]; dup; _, dup = out[key] {
				i := max(next[base], 2)
				next[base] = i + 1
				key = base + "_" + strconv.Itoa(i)
			}
			out[key] = maskValue(x[k], set, units)
		}
		return out
	}
	n, err := CloneJSON[any](v)
	if err != nil {
		return MASK
	}
	return maskValue(n, set, units)
}

// MaskedToolName 是 local 訊息裡工具名稱的佔位名:名稱不是這次宣告的工具、或含遮蔽集合裡的數字時換成它。
const MaskedToolName = "masked_tool"

// MaskMessages 只動 PrivacyOf(m) == local 的訊息(沒標記也是 local);回新切片,不改輸入。
//   - local 訊息依角色用欄位白名單重建(struct 本身就是白名單;多餘欄位進不來);ErrorMessage 用 MaskText。
//   - local toolResult:hideResult(toolName) 回 ok → 整則 content 換成那一行。hideResult 拿到的是原名。
//   - text、thinking → MaskText;toolCall.Args → maskValue(鍵名也遮)。thinking 也遮:換模型時會被當一般文字送出。
//   - 工具名稱(toolCall 與 toolResult 一樣處理,Gemini 靠名稱配對):在 tools 裡、MaskText 不改它才留,否則換成 MaskedToolName;
//     也出現在 remote 訊息的名稱不換。
//   - tool call ID:含遮蔽集合的數字、或配對的工具名被換掉(Gemini 的 ID 由名稱組成)時,換成 masked_call_N。
//     同一個 ID 在整個請求裡換成同一個代號,代號不撞請求裡現有的 ID;也出現在 remote 訊息的 ID 不換
//     (remote 那則照樣原樣送出,換了反而配不起來)。
//   - 無法辨識的 part、無法辨識的 role → 丟掉(fail-closed)。
//
// hideResult 可為 nil。它若 panic 會往上傳,由呼叫端(送出管線)當成遮蔽失敗處理。units 轉給 MaskText。
func MaskMessages(messages []Message, set *MaskSet, tools []string, hideResult func(tool string) (string, bool), units ...NumberUnit) []Message {
	// 也出現在 remote 訊息的名稱不換:remote 那則原樣送出,換了 call 與 result 的名稱就對不上(Gemini 靠名稱配對)。
	remoteName := map[string]bool{}
	for _, m := range messages {
		if PrivacyOf(m) != Remote {
			continue
		}
		if m.Role == RoleToolResult {
			remoteName[m.ToolName] = true
		}
		for _, p := range m.Content {
			if p.Type == PartToolCall {
				remoteName[p.Name] = true
			}
		}
	}
	name := func(n string) string {
		if remoteName[n] || slices.Contains(tools, n) && MaskText(n, set, units...) == n {
			return n
		}
		return MaskedToolName
	}
	// 先走一遍收 ID:哪些要換(依第一次出現的順序)、哪些出現在 remote 訊息、現有的全部 ID。
	all, remote, leak := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var order []string
	note := func(m Message, id, tool string) {
		all[id] = true
		if PrivacyOf(m) == Remote {
			remote[id] = true
		} else if !leak[id] && (MaskText(id, set, units...) != id || name(tool) != tool) {
			leak[id] = true
			order = append(order, id)
		}
	}
	for _, m := range messages {
		if m.Role == RoleToolResult {
			note(m, m.ToolCallID, m.ToolName)
		}
		for _, p := range m.Content {
			if p.Type == PartToolCall {
				note(m, p.ID, p.Name)
			}
		}
	}
	alias := map[string]string{}
	n := 0
	for _, id := range order {
		if remote[id] {
			continue
		}
		for {
			n++
			if a := "masked_call_" + strconv.Itoa(n); !all[a] {
				alias[id] = a
				break
			}
		}
	}
	callID := func(id string) string {
		if a, ok := alias[id]; ok {
			return a
		}
		return id
	}
	maskParts := func(ps []Part) []Part {
		out := []Part{}
		for _, p := range ps {
			switch p.Type {
			case PartText:
				out = append(out, Part{Type: PartText, Text: MaskText(p.Text, set, units...)})
			case PartThinking:
				out = append(out, Part{Type: PartThinking, Text: MaskText(p.Text, set, units...), Signature: p.Signature})
			case PartToolCall:
				args, _ := maskValue(p.Args, set, units).(map[string]any)
				out = append(out, Part{Type: PartToolCall, ID: callID(p.ID), Name: name(p.Name), Args: args, Signature: p.Signature})
			}
		}
		return out
	}
	out := []Message{}
	for _, m := range messages {
		if PrivacyOf(m) == Remote {
			out = append(out, m)
			continue
		}
		base := Message{Role: m.Role, Privacy: m.Privacy, Ts: m.Ts}
		switch m.Role {
		case RoleToolResult:
			base.ToolCallID, base.ToolName, base.IsError = callID(m.ToolCallID), name(m.ToolName), m.IsError
			if hideResult != nil {
				if line, ok := hideResult(m.ToolName); ok {
					base.Content = []Part{{Type: PartText, Text: line}}
					out = append(out, base)
					continue
				}
			}
			base.Content = maskParts(m.Content)
		case RoleUser:
			base.Content = maskParts(m.Content)
		case RoleAssistant:
			base.Content = maskParts(m.Content)
			base.Provider, base.StopReason = m.Provider, m.StopReason
			if m.Usage != nil {
				u := *m.Usage
				base.Usage = &u
			}
			base.ErrorMessage = MaskText(m.ErrorMessage, set, units...)
		default:
			continue
		}
		out = append(out, base)
	}
	return out
}

// DropLocal 是 fail-closed 退路:local(含沒標記)的訊息整則丟掉。
func DropLocal(messages []Message) []Message {
	out := []Message{}
	for _, m := range messages {
		if PrivacyOf(m) == Remote {
			out = append(out, m)
		}
	}
	return out
}
