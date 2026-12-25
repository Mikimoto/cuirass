//go:build test

package entity

import (
	"bytes"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var testKey = bytes.Repeat([]byte{7}, 32)

func emptySession() SessionState {
	return SessionState{Budget: BudgetState{Turn: map[string]TurnState{}}, Mask: NewMaskSet(), Book: NewNumberBook(DefaultNumberBookMax)}
}

func fullSession() SessionState {
	book := NewNumberBook(DefaultNumberBookMax)
	book.Add([]float64{600000})
	book.AddData("x=600000")
	return SessionState{
		Messages: []Message{
			{Role: RoleUser, Content: []Part{{Type: PartText, Text: "hi"}}, Privacy: Local, Ts: 1},
			{Role: RoleAssistant, Content: []Part{{Type: PartText, Text: "a"}, {Type: PartToolCall, ID: "c1", Name: "t", Args: map[string]any{"n": 1.0}}}, Privacy: Local, Ts: 2, Provider: "stub", StopReason: "toolUse", Usage: &Usage{Input: 1, Output: 2}},
			{Role: RoleToolResult, ToolCallID: "c1", ToolName: "t", Content: []Part{{Type: PartText, Text: "600000"}}, Privacy: Local, Ts: 3},
		},
		Budget: BudgetState{Session: 3, Turn: map[string]TurnState{"main": {Calls: 1, PerTool: map[string]int{"t": 1}}}},
		Mask:   NewMaskSet(600000, 1.5),
		Book:   book,
	}
}

func mustEncode(t *testing.T, st SessionState) []byte {
	t.Helper()
	b, err := EncodeSession(testKey, st)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func payloadOf(blob []byte) []byte { return blob[1 : len(blob)-64] }

func msgJSON(t *testing.T, ms []Message) string {
	t.Helper()
	b, err := Stringify(ms)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSessionRoundTrip(t *testing.T) {
	check := func(t *testing.T, st SessionState) {
		got, why := DecodeSession(testKey, mustEncode(t, st))
		if why != "" {
			t.Fatal(why)
		}
		if len(st.Messages) == 0 {
			if len(got.Messages) != 0 {
				t.Fatal(got.Messages)
			}
		} else if msgJSON(t, got.Messages) != msgJSON(t, st.Messages) {
			t.Fatalf("訊息不同:%s", msgJSON(t, got.Messages))
		}
		if !reflect.DeepEqual(got.Budget, st.Budget) {
			t.Fatalf("額度不同:%+v", got.Budget)
		}
		if !slices.Equal(got.Mask.Values(), st.Mask.Values()) || !slices.Equal(got.Book.Values(), st.Book.Values()) {
			t.Fatal("數字不同")
		}
		if got.Book.Context(nil) != st.Book.Context(nil) {
			t.Fatal("工具資料不同")
		}
	}
	t.Run("empty", func(t *testing.T) {
		st := emptySession()
		check(t, st)
		p := payloadOf(mustEncode(t, st))
		for _, want := range []string{`"messages":[]`, `"mask":[]`, `"numbers":[]`, `"data":[]`} {
			if !bytes.Contains(p, []byte(want)) {
				t.Fatalf("payload 沒有 %s:%s", want, p)
			}
		}
	})
	t.Run("full", func(t *testing.T) { check(t, fullSession()) })
	t.Run("cap", func(t *testing.T) {
		nums := make([]string, 5001)
		for i := range nums {
			nums[i] = strconv.Itoa(i + 1)
		}
		p := `{"messages":[],"budget":{"session":0,"turn":{}},"mask":[],"numbers":[` + strings.Join(nums, ",") + `],"data":[]}`
		got, why := DecodeSession(testKey, sealSession(testKey, 1, []byte(p)))
		if why != "" {
			t.Fatal(why)
		}
		v := got.Book.Values()
		if len(v) != 5000 || v[0] != 2 {
			t.Fatalf("len=%d first=%v", len(v), v[0])
		}
	})
}

func TestSessionTamper(t *testing.T) {
	blob := mustEncode(t, fullSession())
	mut := func(f func([]byte) []byte) []byte { return f(bytes.Clone(blob)) }
	other := bytes.Repeat([]byte{8}, 32)
	p := payloadOf(blob)
	i := bytes.Index(p, []byte(`"local"`))
	if i < 0 {
		t.Fatal("payload 沒有 local")
	}
	dropped := bytes.Replace(p, []byte(`600000,`), nil, 1)
	if bytes.Equal(dropped, p) {
		t.Fatal("mask 沒有 600000")
	}
	cases := []struct {
		name string
		key  []byte
		blob []byte
		want string
	}{
		{"改 privacy", testKey, mut(func(b []byte) []byte { copy(b[1+i:], `"remot"`); return b }), "signature"},
		{"錯金鑰", other, blob, "signature"},
		{"截掉一個 byte", testKey, blob[:len(blob)-1], "signature"},
		{"只剩 64 bytes", testKey, blob[:64], "format"},
		{"空", testKey, []byte{}, "format"},
		{"nil", testKey, nil, "format"},
		{"未知版本", testKey, sealSession(testKey, 2, p), "version"},
		{"刪 mask 數字不重簽", testKey, append(append([]byte{1}, dropped...), blob[len(blob)-64:]...), "signature"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := DecodeSession(c.key, c.blob)
			if why != c.want {
				t.Fatalf("got %q want %q", why, c.want)
			}
			if got.Messages != nil || got.Mask != nil || got.Book != nil {
				t.Fatal("失敗時要回零值")
			}
		})
	}
}

func TestSessionBadContent(t *testing.T) {
	ok := map[string]string{
		"messages": `[]`, "budget": `{"session":0,"turn":{}}`, "mask": `[]`, "numbers": `[]`, "data": `[]`,
	}
	build := func(over map[string]string, drop string, extra string) []byte {
		var parts []string
		for _, k := range []string{"messages", "budget", "mask", "numbers", "data"} {
			if k == drop {
				continue
			}
			v := ok[k]
			if o, has := over[k]; has {
				v = o
			}
			parts = append(parts, strconv.Quote(k)+":"+v)
		}
		if extra != "" {
			parts = append(parts, extra)
		}
		return []byte("{" + strings.Join(parts, ",") + "}")
	}
	cases := map[string][]byte{
		"額度負數":               build(map[string]string{"budget": `{"session":-1,"turn":{}}`}, "", ""),
		"turn 未知鍵":           build(map[string]string{"budget": `{"session":0,"turn":{"main":{"calls":0,"perTool":{},"x":1}}}`}, "", ""),
		"calls 是字串":          build(map[string]string{"budget": `{"session":0,"turn":{"main":{"calls":"1","perTool":{}}}}`}, "", ""),
		"role system":        build(map[string]string{"messages": `[{"role":"system","content":[],"ts":1}]`}, "", ""),
		"part image":         build(map[string]string{"messages": `[{"role":"user","content":[{"type":"image"}],"ts":1}]`}, "", ""),
		"訊息未知鍵":              build(map[string]string{"messages": `[{"role":"user","content":[],"ts":1,"x":1}]`}, "", ""),
		"訊息是 null":           build(map[string]string{"messages": `[null]`}, "", ""),
		"text 是 null":        build(map[string]string{"messages": `[{"role":"user","content":[{"type":"text","text":null}],"ts":1}]`}, "", ""),
		"ts 是 null":          build(map[string]string{"messages": `[{"role":"user","content":[],"ts":null}]`}, "", ""),
		"role 是 null":        build(map[string]string{"messages": `[{"role":null,"content":[],"ts":1}]`}, "", ""),
		"usage.input 是 null": build(map[string]string{"messages": `[{"role":"assistant","content":[],"ts":1,"usage":{"input":null,"output":1}}]`}, "", ""),
		"Usage 大寫鍵":          build(map[string]string{"messages": `[{"role":"assistant","content":[],"ts":1,"Usage":{"input":null,"output":1}}]`}, "", ""),
		"Content 大寫鍵":        build(map[string]string{"messages": `[{"role":"user","Content":[{"type":"text","text":null}],"ts":1}]`}, "", ""),
		"Text 大寫鍵":           build(map[string]string{"messages": `[{"role":"user","content":[{"type":"text","Text":"a"}],"ts":1}]`}, "", ""),
		"Input 大寫鍵":          build(map[string]string{"messages": `[{"role":"assistant","content":[],"ts":1,"usage":{"Input":1,"output":1}}]`}, "", ""),
		"usage 重複鍵":          build(map[string]string{"messages": `[{"role":"assistant","content":[],"ts":1,"usage":{"Input":7},"usage":{}}]`}, "", ""),
		"usage 重複鍵含 null":    build(map[string]string{"messages": `[{"role":"assistant","content":[],"ts":1,"usage":{"input":null},"usage":{"input":1,"output":1}}]`}, "", ""),
		"跳脫後重複鍵":             build(map[string]string{"messages": `[{"role":"user","content":[],"ts":1,"t\u0073":2}]`}, "", ""),
		"privacy 是 null":     build(map[string]string{"messages": `[{"role":"user","content":[],"ts":1,"privacy":null}]`}, "", ""),
		"mask null":          build(map[string]string{"mask": `null`}, "", ""),
		"mask 字串":            build(map[string]string{"mask": `["1"]`}, "", ""),
		"numbers 含 null":     build(map[string]string{"numbers": `[null]`}, "", ""),
		"data 含數字":           build(map[string]string{"data": `[1]`}, "", ""),
		"少 data":             build(nil, "data", ""),
		"多頂層鍵":               build(nil, "", `"x":1`),
		"不是 JSON":            []byte(`{`),
		"頂層是陣列":              []byte(`[]`),
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			got, why := DecodeSession(testKey, sealSession(testKey, 1, p))
			if why != "content" {
				t.Fatalf("got %q", why)
			}
			if got.Messages != nil || got.Mask != nil || got.Book != nil {
				t.Fatal("失敗時要回零值")
			}
		})
	}
}

func TestSessionLockedRoundTrip(t *testing.T) {
	st := fullSession()
	st.Budget = BudgetState{Exhausted: true, Turn: map[string]TurnState{"main": {Calls: 2, PerTool: map[string]int{"t": 2}}}}
	got, why := DecodeSession(testKey, mustEncode(t, st))
	if why != "" {
		t.Fatal(why)
	}
	if !got.Budget.Exhausted || !reflect.DeepEqual(got.Budget.Turn, st.Budget.Turn) || len(got.Messages) != 3 {
		t.Fatalf("%+v", got.Budget)
	}
	p := `{"messages":[],"budget":{"session":null,"turn":{"main":{"calls":-1,"perTool":{}}}},"mask":[],"numbers":[],"data":[]}`
	if _, why := DecodeSession(testKey, sealSession(testKey, 1, []byte(p))); why != "content" {
		t.Fatalf("鎖死但 turn 壞:got %q", why)
	}
}

func TestSessionEncodeRejectsInvalid(t *testing.T) {
	st := emptySession()
	st.Messages = []Message{{Role: "system"}}
	if _, err := EncodeSession(testKey, st); err == nil {
		t.Fatal("未知 role 要回錯")
	}
	if _, err := EncodeSession(testKey[:31], emptySession()); err == nil {
		t.Fatal("短金鑰要回錯")
	}
	if _, err := EncodeSession(testKey, SessionState{}); err == nil {
		t.Fatal("缺 MaskSet、NumberBook 要回錯")
	}
}

func TestSessionEncodeAfterInf(t *testing.T) {
	st := emptySession()
	st.Book.Add([]float64{math.Inf(1)})
	if _, err := EncodeSession(testKey, st); err != nil {
		t.Fatal(err)
	}
}

// 工具參數的數字要解回 float64(與 CloneJSON 過的紀錄相同),不能變成 json.Number
func TestSessionArgsStayFloat(t *testing.T) {
	got, why := DecodeSession(testKey, mustEncode(t, fullSession()))
	if why != "" {
		t.Fatal(why)
	}
	if _, ok := got.Messages[1].Content[1].Args["n"].(float64); !ok {
		t.Fatalf("%T", got.Messages[1].Content[1].Args["n"])
	}
}

// usage、args、content 是指標、map、slice,null 解成 nil 與沒給相同,還原要接受
func TestSessionNullableFields(t *testing.T) {
	p := `{"messages":[{"role":"assistant","content":[{"type":"toolCall","id":"c","name":"t","args":null}],"ts":1,"usage":null},{"role":"user","content":null,"ts":2}],"budget":{"session":0,"turn":{}},"mask":[],"numbers":[],"data":[]}`
	got, why := DecodeSession(testKey, sealSession(testKey, 1, []byte(p)))
	if why != "" || len(got.Messages) != 2 {
		t.Fatalf("why=%q n=%d", why, len(got.Messages))
	}
	st := emptySession()
	st.Messages = []Message{{Role: RoleUser, Ts: 1}}
	if _, why := DecodeSession(testKey, mustEncode(t, st)); why != "" {
		t.Fatalf("nil content 存檔還原失敗:%q", why)
	}
}

// badRawMessages 的合法鍵名要和 struct 的 json 標籤一致:少了會誤殺合法存檔,多了會放過未知鍵
// notRun 只在 true 時寫;存檔再還原值不變;沒有這個鍵的舊存檔還原成 false,null 是壞存檔。
func TestSessionNotRun(t *testing.T) {
	st := emptySession()
	call := func(id string) Part { return Part{Type: PartToolCall, ID: id, Name: "t", Args: map[string]any{}} }
	res := func(id string, notRun bool) Message {
		return Message{Role: RoleToolResult, ToolCallID: id, ToolName: "t", Content: []Part{}, Ts: 1, NotRun: notRun}
	}
	st.Messages = []Message{{Role: RoleAssistant, Content: []Part{call("a"), call("b")}, Ts: 1}, res("a", true), res("b", false)}
	blob := mustEncode(t, st)
	if n := bytes.Count(blob, []byte("notRun")); n != 1 {
		t.Fatalf("notRun 出現 %d 次", n)
	}
	got, why := DecodeSession(testKey, blob)
	if why != "" || !got.Messages[1].NotRun || got.Messages[2].NotRun {
		t.Fatal(why, got.Messages)
	}
	if !badRawMessages([]byte(`[{"role":"toolResult","notRun":null}]`)) || badRawMessages([]byte(`[{"role":"toolResult","notRun":true}]`)) {
		t.Fatal("notRun 是 null 才算壞")
	}
}

func TestSessionKeysMatchTags(t *testing.T) {
	for _, c := range []struct {
		typ  reflect.Type
		keys map[string]bool
	}{{reflect.TypeFor[Message](), messageKeys}, {reflect.TypeFor[Part](), partKeys}, {reflect.TypeFor[Usage](), usageKeys}} {
		tags := map[string]bool{}
		for f := range c.typ.Fields() {
			tags[strings.Split(f.Tag.Get("json"), ",")[0]] = true
		}
		if !maps.Equal(tags, c.keys) {
			t.Errorf("%s:標籤 %v,鍵名 %v", c.typ.Name(), slices.Sorted(maps.Keys(tags)), slices.Sorted(maps.Keys(c.keys)))
		}
	}
}

// args 的鍵是無效 UTF-8 時,不同的鍵會序列化成同一個 U+FFFD:args 是 map,重複鍵只留一份不會繞過檢查,不能誤殺
func TestSessionArgsInvalidUTF8Keys(t *testing.T) {
	st := emptySession()
	st.Messages = []Message{{Role: RoleAssistant, Ts: 1, Content: []Part{{Type: PartToolCall, ID: "c", Name: "t", Args: map[string]any{"\xff": 1.0, "\xfe": 2.0}}}}}
	if _, why := DecodeSession(testKey, mustEncode(t, st)); why != "" {
		t.Fatal(why)
	}
}
