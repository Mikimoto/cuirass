//go:build test

package entity

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
)

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("\n got: %#v\nwant: %#v", got, want)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := Stringify(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fromJSON 模擬「不合型別」的訊息:Go 只能從 JSON 解進來。
func fromJSON[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func msg(role string, privacy Privacy, content []Part) Message {
	return Message{Role: role, Privacy: privacy, Ts: 1, Content: content}
}

func txt(s string) []Part { return []Part{{Type: PartText, Text: s}} }

func TestMask(t *testing.T) {
	setOf := NewMaskSet

	t.Run("maskText:命中集合的數字換成 MASK(千分位、trunc)", func(t *testing.T) {
		eq(t, MaskText("損益 +12,345 元,均價 1000.5", setOf(12345, 1000)), "損益 +"+MASK+" 元,均價 "+MASK)
	})
	t.Run("maskText:日期後接標點時,日期裡命中集合的數字照樣遮(第二輪不跳日期)", func(t *testing.T) {
		for _, c := range [][2]string{
			{"截至 2026-08-23，資料", "截至 " + MASK + "-08-" + MASK + "，資料"},
			{"截至 2026-08-23,資料", "截至 " + MASK + "-08-" + MASK + ",資料"},
			{"最後 2026-08-23.", "最後 " + MASK + "-08-" + MASK + "."},
			{"10/23, 之後", "10/" + MASK + ", 之後"},
		} {
			eq(t, MaskText(c[0], setOf(23, 2026)), c[1])
		}
	})
	t.Run("maskText:同一數字出現多次都遮、不在集合的不動", func(t *testing.T) {
		eq(t, MaskText("600 與 600,現價 1050", setOf(600)), MASK+" 與 "+MASK+",現價 1050")
	})
	t.Run("MaskSet:同時存原值與 trunc,略過非有限值;toJSON 與 from 來回", func(t *testing.T) {
		s := setOf(600.5, math.NaN())
		v := s.Values()
		slices.Sort(v)
		eq(t, v, []float64{600, 600.5})
		eq(t, s.Has(600), true)
		b, _ := json.Marshal(s)
		var back []float64
		_ = json.Unmarshal(b, &back)
		v = NewMaskSet(back...).Values()
		slices.Sort(v)
		eq(t, v, []float64{600, 600.5})
	})
	t.Run("maskText:萬、全形數字、黏英文字、個位整數", func(t *testing.T) {
		eq(t, MaskText("損益 45萬", setOf(450000)), "損益 "+MASK+"萬")
		mustContain(t, MaskText("持有 １，０００ 股", setOf(1000)), MASK)
		eq(t, MaskText("TWD600、600USD、450K、1.05M、1000shares", setOf(600, 450000, 1050000, 1000)),
			"TWD"+MASK+"、"+MASK+"USD、"+MASK+"K、"+MASK+"M、"+MASK+"shares")
		eq(t, MaskText("持有 5 股,第 3 名", setOf(5)), "持有 "+MASK+" 股,第 3 名")
	})

	t.Run("local 訊息:text、thinking、toolCall 參數都遮", func(t *testing.T) {
		m := msg(RoleAssistant, Local, []Part{
			{Type: PartThinking, Text: "損益 12345"},
			{Type: PartText, Text: "損益 12,345"},
			{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{
				"q": "持有 1000 股", "target": 600.0, "symbol": "2330", "n": []any{1000.0, map[string]any{"x": 600.0}}, "lookback": 20.0,
			}},
		})
		out := MaskMessages([]Message{m}, setOf(12345, 1000, 600), nil, nil)
		j := jsonOf(t, out)
		mustNotContain(t, j, "12345")
		mustNotContain(t, j, "12,345")
		eq(t, out[0].Content[2].Args, map[string]any{
			"q": "持有 " + MASK + " 股", "target": MASK, "symbol": "2330", "n": []any{MASK, map[string]any{"x": MASK}}, "lookback": 20.0,
		})
	})
	t.Run("remote 不遮", func(t *testing.T) {
		msgs := []Message{msg(RoleAssistant, Remote, txt("現價 1000"))}
		eq(t, MaskMessages(msgs, setOf(1000), nil, nil), msgs)
	})
	t.Run("沒有隱私標記的訊息當 local,會被遮", func(t *testing.T) {
		out := MaskMessages([]Message{{Role: RoleUser, Content: txt("持有 1234 股"), Ts: 1}}, NewMaskSet(1234), nil, nil)
		mustNotContain(t, TextOf(out[0]), "1234")
	})
	t.Run("toolCall 參數字串也遮", func(t *testing.T) {
		m := msg(RoleAssistant, Local, []Part{{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{"q": "1234"}}})
		mustNotContain(t, jsonOf(t, MaskMessages([]Message{m}, setOf(1234), nil, nil)), "1234")
	})
	t.Run("遮蔽後 toolCall 的 signature 保留(Gemini 重送要用;不是使用者資料)", func(t *testing.T) {
		m := msg(RoleAssistant, Local, []Part{{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{}, Signature: "SIG"}})
		eq(t, MaskMessages([]Message{m}, setOf(1), nil, nil)[0].Content[0].Signature, "SIG")
	})
	t.Run("toolCall 數字參數也遮", func(t *testing.T) {
		m := msg(RoleAssistant, Local, []Part{{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{"target": 1234.5}}})
		eq(t, MaskMessages([]Message{m}, setOf(1234.5), nil, nil)[0].Content[0].Args["target"], any(MASK))
	})
	t.Run("hideResult 回字串 → local toolResult 整則換成那一行;回 undefined 則照一般遮", func(t *testing.T) {
		tr := func(p Privacy, tool string) Message {
			m := msg(RoleToolResult, p, txt(`{"pnl":12345}`))
			m.ToolName = tool
			return m
		}
		hide := func(tool string) (string, bool) { return "(明細已隱藏)", tool == "portfolio" }
		eq(t, MaskMessages([]Message{tr(Local, "portfolio")}, setOf(12345), nil, hide)[0].Content, txt("(明細已隱藏)"))
		eq(t, TextOf(MaskMessages([]Message{tr(Local, "other")}, setOf(12345), nil, hide)[0]), `{"pnl":`+MASK+`}`)
		rr := tr(Remote, "portfolio")
		eq(t, MaskMessages([]Message{rr}, setOf(12345), nil, hide), []Message{rr})
	})
	t.Run("不改輸入", func(t *testing.T) {
		m := msg(RoleAssistant, Local, []Part{{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{"a": 1000.0}}, {Type: PartText, Text: "1000"}})
		before := jsonOf(t, m)
		MaskMessages([]Message{m}, setOf(1000), nil, nil)
		eq(t, jsonOf(t, m), before)
	})
	t.Run("dropLocal:local 與沒標記的丟掉,只留 remote", func(t *testing.T) {
		a, b, c := msg(RoleUser, Local, txt("a")), msg(RoleUser, "", txt("b")), msg(RoleUser, Remote, txt("c"))
		eq(t, DropLocal([]Message{a, b, c}), []Message{c})
	})
	t.Run("local 未知 part、text 不是字串的 part 丟掉", func(t *testing.T) {
		// 調整:Go 的 Part.Text 一定是字串,{"type":"text","text":1000} 在 JSON 解碼時就被拒(見下一段);
		// {type:"thinking"}(沒 text)在 Go 會變成空字串的 thinking 而保留,內容是空的、不外帶資料。
		m := fromJSON[Message](t, `{"role":"assistant","privacy":"local","ts":1,"content":[{"type":"image","data":"1000"},{"type":"text","text":"持有 1000"}]}`)
		eq(t, MaskMessages([]Message{m}, setOf(1000), nil, nil)[0].Content, []Part{{Type: PartText, Text: "持有 " + MASK}})
		var bad Message
		if json.Unmarshal([]byte(`{"role":"user","content":[{"type":"text","text":1000}]}`), &bad) == nil {
			t.Fatal("text 不是字串應該解碼失敗")
		}
	})
	t.Run("local 多餘欄位不外帶,errorMessage 遮數字;hideResult 分支同樣", func(t *testing.T) {
		// 調整:多餘欄位只能從 JSON 帶進來;解碼時就被 struct 丟掉。
		tr := fromJSON[Message](t, `{"role":"toolResult","privacy":"local","ts":1,"content":[{"type":"text","text":"x 1000"}],"toolName":"t","toolCallId":"c","isError":false,"details":{"n":1000},"structuredContent":{"n":1000}}`)
		a := fromJSON[Message](t, `{"role":"assistant","privacy":"local","ts":1,"content":[{"type":"text","text":"ok"}],"provider":"p","stopReason":"error","errorMessage":"失敗 1000","extra":1000}`)
		out := MaskMessages([]Message{tr, a}, setOf(1000), nil, func(tool string) (string, bool) { return "h", tool != "t" })
		mustNotContain(t, jsonOf(t, out), "1000")
		keys := []string{}
		for k := range fromJSON[map[string]any](t, jsonOf(t, out[0])) {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		eq(t, keys, []string{"content", "isError", "privacy", "role", "toolCallId", "toolName", "ts"})
		eq(t, out[1].ErrorMessage, "失敗 "+MASK)
		hid := jsonOf(t, MaskMessages([]Message{tr}, setOf(1000), nil, func(string) (string, bool) { return "h", true })[0])
		mustNotContain(t, hid, "1000")
		mustNotContain(t, hid, "details")
	})
	t.Run("local content 不是陣列 → 丟掉", func(t *testing.T) {
		// N/A:Content 型別是 []Part,不可能不是陣列。最接近的等價:這種 JSON 在解碼邊界就被拒。
		var m Message
		if json.Unmarshal([]byte(`{"role":"user","privacy":"local","ts":1,"content":"持有 1000 股"}`), &m) == nil {
			t.Fatal("content 不是陣列應該解碼失敗")
		}
	})
	t.Run("local part 的多餘欄位不外帶(欄位白名單)", func(t *testing.T) {
		m := fromJSON[Message](t, `{"role":"user","privacy":"local","ts":1,"content":[{"type":"text","text":"hi","secret":"12345"}]}`)
		out := MaskMessages([]Message{m}, NewMaskSet(), nil, nil)
		eq(t, jsonOf(t, out[0].Content), `[{"type":"text","text":"hi"}]`)
	})
}

// toolCall 的鍵名、ID、工具名稱也遮;ID 在同一個請求裡一對一換掉,配對不壞。
func TestMaskToolCallMeta(t *testing.T) {
	call := func(p Privacy, parts ...Part) Message { return msg(RoleAssistant, p, parts) }
	tc := func(id, name string, args map[string]any) Part {
		return Part{Type: PartToolCall, ID: id, Name: name, Args: args}
	}
	res := func(p Privacy, id, name string) Message {
		m := msg(RoleToolResult, p, txt("ok"))
		m.ToolCallID, m.ToolName = id, name
		return m
	}
	set := NewMaskSet(12345, 1000, 2024)
	tools := []string{"q", "get_2024"}

	t.Run("鍵名遮;撞名時依鍵排序加尾碼,結果固定", func(t *testing.T) {
		m := call(Local, tc("c", "q", map[string]any{"a12345": 1.0, "a1000": 2.0, "n": map[string]any{"v1000": "x"}}))
		eq(t, MaskMessages([]Message{m}, set, tools, nil)[0].Content[0].Args, map[string]any{
			"a" + MASK: 2.0, "a" + MASK + "_2": 1.0, "n": map[string]any{"v" + MASK: "x"},
		})
	})
	t.Run("尾碼不撞原本就有的鍵(原鍵排在後面時換它加尾碼)", func(t *testing.T) {
		m := call(Local, tc("c", "q", map[string]any{"a1000": 1.0, "a12345": 2.0, "a2024": 3.0, "a" + MASK + "_3": 4.0}))
		eq(t, MaskMessages([]Message{m}, set, tools, nil)[0].Content[0].Args, map[string]any{
			"a" + MASK: 1.0, "a" + MASK + "_2": 2.0, "a" + MASK + "_3": 3.0, "a" + MASK + "_3_2": 4.0,
		})
	})
	t.Run("ID 含敏感數字:call 與 result 換成同一個代號;沒命中的 ID 不動", func(t *testing.T) {
		out := MaskMessages([]Message{
			call(Local, tc("call_12345", "q", nil), tc("call_9", "q", nil)),
			res(Local, "call_12345", "q"), res(Local, "call_9", "q"),
		}, set, tools, nil)
		eq(t, out[0].Content[0].ID, "masked_call_1")
		eq(t, out[1].ToolCallID, "masked_call_1")
		eq(t, out[0].Content[1].ID, "call_9")
		eq(t, out[2].ToolCallID, "call_9")
	})
	t.Run("代號不會撞到請求裡現有的 ID", func(t *testing.T) {
		out := MaskMessages([]Message{
			call(Local, tc("masked_call_1", "q", nil), tc("x12345", "q", nil), tc("y1000", "q", nil)),
		}, set, tools, nil)
		eq(t, []string{out[0].Content[0].ID, out[0].Content[1].ID, out[0].Content[2].ID},
			[]string{"masked_call_1", "masked_call_2", "masked_call_3"})
	})
	t.Run("未宣告或含敏感數字的工具名換成佔位名,ID 一起換;hideResult 拿到原名", func(t *testing.T) {
		var seen []string
		hide := func(tool string) (string, bool) { seen = append(seen, tool); return "", false }
		out := MaskMessages([]Message{
			call(Local, tc("c1", "secret", nil), tc("c2", "get_2024", nil), tc("c3", "q", nil)),
			res(Local, "c1", "secret"), res(Local, "c2", "get_2024"),
		}, set, tools, hide)
		eq(t, []string{out[0].Content[0].Name, out[0].Content[1].Name, out[0].Content[2].Name}, []string{MaskedToolName, MaskedToolName, "q"})
		eq(t, []string{out[1].ToolName, out[2].ToolName}, []string{MaskedToolName, MaskedToolName})
		eq(t, []string{out[0].Content[0].ID, out[0].Content[1].ID, out[0].Content[2].ID}, []string{"masked_call_1", "masked_call_2", "c3"})
		eq(t, []string{out[1].ToolCallID, out[2].ToolCallID}, []string{"masked_call_1", "masked_call_2"})
		eq(t, seen, []string{"secret", "get_2024"})
	})
	t.Run("沒有遮蔽集合時,未宣告的工具名一樣換掉", func(t *testing.T) {
		out := MaskMessages([]Message{call(Local, tc("c1", "secret", nil))}, NewMaskSet(), nil, nil)
		eq(t, out[0].Content[0].Name, MaskedToolName)
	})
	t.Run("名稱也出現在 remote 訊息時不換(Rewrite 只降級一則時,Gemini 靠名稱配對)", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			tools []string
			set   *MaskSet
		}{{"lookup", []string{"other"}, NewMaskSet()}, {"get_2024", tools, set}} {
			out := MaskMessages([]Message{call(Local, tc(c.name+"-1", c.name, nil)), res(Remote, c.name+"-1", c.name)}, c.set, c.tools, nil)
			eq(t, []string{out[0].Content[0].Name, out[0].Content[0].ID}, []string{c.name, c.name + "-1"})
			eq(t, out[1].ToolName, c.name)
		}
	})
	t.Run("ID 也出現在 remote 訊息時不換(remote 那邊照樣原樣送出,換了反而配不起來)", func(t *testing.T) {
		out := MaskMessages([]Message{call(Remote, tc("call_12345", "q", nil)), res(Local, "call_12345", "q")}, set, tools, nil)
		eq(t, out[0].Content[0].ID, "call_12345")
		eq(t, out[1].ToolCallID, "call_12345")
	})
}

// 接在 . 或「數字,」後面的數字、歐式／空白／撇號／底線分組的數字也要遮;一般文字不受影響。
func TestMaskGroupedNumbers(t *testing.T) {
	for _, c := range []struct {
		in   string
		set  []float64
		want string
	}{
		{"版本 v.1234 號", []float64{1234}, "版本 v." + MASK + " 號"},
		{"5,1234 股", []float64{1234}, "5," + MASK + " 股"},
		{"12345,234 元", []float64{234}, "12345," + MASK + " 元"},
		{"v.1234USD", []float64{1234}, "v." + MASK + "USD"},
		{"5,1234USD", []float64{1234}, "5," + MASK + "USD"},
		{"12345,234USD", []float64{234}, "12345," + MASK + "USD"},
		{"金額 1.234.567,89 歐元", []float64{1234567.89}, "金額 " + MASK + " 歐元"},
		{"金額 1.234.567 歐元", []float64{1234567}, "金額 " + MASK + " 歐元"},
		{"金額 1,5 歐元", []float64{1.5}, "金額 " + MASK + " 歐元"},
		{"金額 1,234 5 歐元", []float64{1.2345}, "金額 " + MASK + " 歐元"},
		{"持有 1 234 567 股", []float64{1234567}, "持有 " + MASK + " 股"},
		{"持有 1\u00a0234\u202f567 股", []float64{1234567}, "持有 " + MASK + " 股"},
		{"CHF 1'234'567.50", []float64{1234567.5}, "CHF " + MASK},
		{"CHF 1’234’567", []float64{1234567}, "CHF " + MASK},
		{"n = 1_234_567", []float64{1234567}, "n = " + MASK},
		{"持有 １ ２３４ ５６７ 股", []float64{1234567}, "持有 " + MASK + " 股"},
		// 整串命中優先:不先被拆成幾段遮,留下其他段
		{"持有 1 234 567 股", []float64{1234567, 234}, "持有 " + MASK + " 股"},
		// 隔一個分隔符號就有別的數字:整串會把鄰居吃進來,要另外比對格式正確的分組子串
		{"Q3 1 234 567 €", []float64{1234567}, "Q3 " + MASK + " €"},
		{"Lot 7 1 234 567", []float64{1234567}, "Lot 7 " + MASK},
		{"價格 1.234.567,89 1.000,00", []float64{1234567.89}, "價格 " + MASK + " 1.000,00"},
		{"CHF 12 1'234'567.50", []float64{1234567.5}, "CHF 12 " + MASK},
		{"n = 1_234_567 2", []float64{1234567}, "n = " + MASK + " 2"},
		{"1 234 567 890", []float64{1234567}, MASK + " 890"},
		// 命中的數字把鄰居第一段當小數吃掉時,鄰居剩下的段也要照樣比對(各起點的命中範圍取聯集)
		{"1'234'567,2'345'678,3'456'789", []float64{1234567, 2345678, 3456789}, MASK},
		{"1 234 567,2 345 678,3 456 789", []float64{1234567, 2345678, 3456789}, MASK},
		{"1.234.567,2.345.678,3.456.789", []float64{1234567, 2345678, 3456789}, MASK},
		{"1_234_567,2_345_678,3_456_789", []float64{1234567, 2345678, 3456789}, MASK},
		// Copilot PR #22:分組子串命中(1,234)不能先換掉,讓整串帶倍數的金額比對不到、尾段外洩
		{"1,234,567,890K", []float64{1234, 1234567890000}, MASK + "K"},
		{"1,234,567,890K", []float64{1234}, MASK + ",567,890K"},
		// 原文看成一整串、前面命中換掉後才是獨立數字的,也要遮到(審查 PR #22 challenger)
		{"48,711K", []float64{48, 711000}, MASK + "," + MASK + "K"},
		{"98,603K", []float64{98, 603}, MASK + "," + MASK + "K"},
		{"26,48,711K", []float64{711000, 48, 26000}, "26," + MASK + "," + MASK + "K"},
		{"39.8K", []float64{39, 8, 80000}, MASK + "." + MASK + "K"},
		// 空白、點、撇號分組後面接單位,整串與接著單位的尾段照倍數比對(Copilot PR #22 第二輪)
		{"1 234 567K", []float64{1234567000}, MASK + "K"},
		{"1.234.567K", []float64{1234567000}, MASK + "K"},
		{"1'234'567K", []float64{1234567000}, MASK + "K"},
		{"1 234 567 K", []float64{1234567000}, MASK + " K"},
		{"1.234.567M", []float64{1234567000000}, MASK + "M"},
		{"1 234 567萬", []float64{12345670000}, MASK + "萬"},
		{"Q3 1 234 567K", []float64{1234567000}, "Q3 " + MASK + "K"},
		{"1.234,5K", []float64{1234500}, MASK + "K"},
		{"1 234 567K", []float64{1234567}, MASK + "K"},
		{"1 234 567K", []float64{7654321000}, "1 234 567K"},
		{"1,234,567.2,345,678.3,456,789", []float64{1234567, 2345678, 3456789}, MASK},
		{"1.234.567,7.654.321", []float64{1234567, 7654321}, MASK},
		{"1.234.567,1.234.567,1.234.567", []float64{1234567}, MASK},
		{"7 1,5 公斤", []float64{1.5}, "7 " + MASK + " 公斤"},
		// 一般文字照舊
		{"第 3 章 1.2 節,共 45 頁,2026-08-23", []float64{999}, "第 3 章 1.2 節,共 45 頁,2026-08-23"},
	} {
		if got := MaskText(c.in, NewMaskSet(c.set...)); got != c.want {
			t.Errorf("%q\n got: %q\nwant: %q", c.in, got, c.want)
		}
	}
}

// Go 才有的:Args 裡放了 JSON 以外的型別(struct、func)也不能漏遮。
func TestMaskValueUnknownTypes(t *testing.T) {
	m := msg(RoleAssistant, Local, []Part{{Type: PartToolCall, ID: "c", Name: "q", Args: map[string]any{
		"s": struct{ Note string }{"持有 1000 股"}, "n": 1000, "f": func() {},
	}}})
	j := jsonOf(t, MaskMessages([]Message{m}, NewMaskSet(1000), nil, nil))
	mustNotContain(t, j, "1000")
	mustContain(t, j, `"f":"`+MASK+`"`)
}

// 帶倍數的寫法:K/M/B 隔空白、中文複合單位、自訂單位都要遮;NumberVerifier 認得的,遮蔽一定認得。
func TestMaskUnits(t *testing.T) {
	sol := []NumberUnit{{Name: "SOL", Mult: 1e9}}
	for _, c := range []struct {
		in    string
		set   []float64
		units []NumberUnit
		want  string
	}{
		{"約 5 K", []float64{5000}, nil, "約 ▇▇ K"},
		{"約 5　k 元", []float64{5000}, nil, "約 ▇▇　k 元"},
		{"約 1.2 M", []float64{1234567}, nil, "約 ▇▇ M"}, // 單位尺度比對:1234567/1e6 照 1 位小數是 1.2
		{"共 5千萬", []float64{5e7}, nil, "共 ▇▇千萬"},
		{"共 3 百萬", []float64{3e6}, nil, "共 ▇▇ 百萬"},
		{"約 1.5億", []float64{152300000}, nil, "約 ▇▇億"},
		{"約 1.5 SOL", []float64{1523000000}, sol, "約 ▇▇ SOL"},
		{"約 1.5SOL", []float64{1523000000}, sol, "約 ▇▇SOL"},
		{"約 1.5 SOL", []float64{1523000000}, nil, "約 1.5 SOL"}, // 沒註冊就不換算
		{"約 1.5 sol", []float64{1523000000}, sol, "約 1.5 sol"}, // 分大小寫
		{"重 5 kg", []float64{5000}, nil, "重 5 kg"},             // 後面還有字母,不是 K 後綴
		{"約 5\nK", []float64{5000}, nil, "約 5\nK"},             // 換行不算同一行
		{"約 5萬", []float64{50}, nil, "約 ▇▇萬"},                  // 內建單位另試 ÷1000(千元資料),同 FindUnverified
		{"約 3億", []float64{300000}, nil, "約 ▇▇億"},
		{"約 50%", []float64{0.5}, nil, "約 ▇▇%"},                                       // % 另試比率
		{"約 5.000K", []float64{5000}, []NumberUnit{{Name: "K", Mult: 1024}}, "約 ▇▇K"}, // 註冊同名單位不能拿掉內建 K
		{"約 5K", []float64{5120}, []NumberUnit{{Name: "K", Mult: 1024}}, "約 ▇▇K"},
	} {
		if got := MaskText(c.in, NewMaskSet(c.set...), c.units...); got != c.want {
			t.Errorf("MaskText(%q, %v, %v) = %q, want %q", c.in, c.set, c.units, got, c.want)
		}
	}
	// MaskMessages 也帶單位
	msgs := []Message{{Role: RoleUser, Content: []Part{{Type: PartText, Text: "我有 1.5 SOL"}}}}
	if got := MaskMessages(msgs, NewMaskSet(1523000000), nil, nil, sol...)[0].Content[0].Text; got != "我有 ▇▇ SOL" {
		t.Errorf("MaskMessages 沒帶單位:%q", got)
	}
	// NumberVerifier 認得的帶單位數字(FindUnverified 對得上),遮蔽一定遮
	units := []NumberUnit{{Name: "SOL", Mult: 1e9}, {Name: "K", Mult: 1e3}}
	for _, s := range []string{"1.5 SOL", "2.0SOL", "3 K", "12.5K", "1.5億", "3萬", "7千元", "50%", "12.5％"} {
		for _, k := range []float64{1523000000, 2004000000, 3100, 12460, 152300000, 31000, 7000, 30, 150000, 7, 0.5, 0.125} {
			text := "約 " + s + " 左右"
			if len(ExtractNumbers(text, units...)) == 1 && len(FindUnverified(text, []float64{k}, units...)) == 0 &&
				MaskText(text, NewMaskSet(k), units...) == text {
				t.Errorf("%q 對得上 %v 卻沒遮", text, k)
			}
		}
	}
}
