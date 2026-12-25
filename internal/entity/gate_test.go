//go:build test

package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
)

var gatePolicy = Policy{Tools: []string{"t"}, Limits: DefaultLimits()}

func ruleReturning(reason string, block bool) ToolRule {
	return func(string, map[string]any, RuleCtx) (string, bool) { return reason, block }
}

func TestGate(t *testing.T) {
	args := map[string]any{}
	fresh := func() *Budget { return NewBudget(DefaultLimits(), nil) }

	t.Run("放行", func(t *testing.T) {
		if r := CheckToolCall("main", "t", args, gatePolicy, fresh(), Local, nil); r != (GateResult{OK: true}) {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("不在 tools 清單 → 擋(且不計數)", func(t *testing.T) {
		b := fresh()
		if r := CheckToolCall("main", "x", args, gatePolicy, b, Local, nil); r != (GateResult{Reason: "工具不在允許清單:x"}) {
			t.Fatalf("%+v", r)
		}
		if s := b.Snapshot().Session; s != 0 {
			t.Fatalf("session=%d", s)
		}
	})

	t.Run("超額 → cap", func(t *testing.T) {
		b := NewBudget(limitsWith(func(l *Limits) { l.PerTurn = 1 }), nil)
		CheckToolCall("main", "t", args, gatePolicy, b, Local, nil)
		if r := CheckToolCall("main", "t", args, gatePolicy, b, Local, nil); r.OK || !r.Cap {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("規則丟例外 → 擋,不放行", func(t *testing.T) {
		p := gatePolicy
		p.Rules = []ToolRule{func(string, map[string]any, RuleCtx) (string, bool) { panic(errors.New("boom")) }}
		if r := CheckToolCall("main", "t", args, p, fresh(), Local, nil); r != (GateResult{Reason: "規則檢查失敗"}) {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("第一個回字串的規則擋;規則看得到 privacy 與本輪次數", func(t *testing.T) {
		var seen [][]any
		p := gatePolicy
		p.Rules = []ToolRule{
			func(_ string, _ map[string]any, ctx RuleCtx) (string, bool) {
				seen = append(seen, []any{ctx.Privacy, ctx.TurnCount("t")})
				return "", false
			},
			ruleReturning("不行", true),
			ruleReturning("不會到", true),
		}
		if r := CheckToolCall("main", "t", args, p, fresh(), Remote, nil); r != (GateResult{Reason: "不行"}) {
			t.Fatalf("%+v", r)
		}
		if !reflect.DeepEqual(seen, [][]any{{Remote, 1}}) {
			t.Fatalf("seen=%v", seen)
		}
	})

	// ToolRule 回 (string, bool),所以「block=true 一律擋,reason 空字串給預設原因」。
	t.Run("規則回 undefined 以外的任何值都擋(空字串、null、物件)", func(t *testing.T) {
		for _, c := range []struct{ ret, want string }{{"", "規則擋下"}, {"null", "null"}, {"0", "0"}, {" ", " "}} {
			p := gatePolicy
			p.Rules = []ToolRule{ruleReturning(c.ret, true)}
			if r := CheckToolCall("main", "t", args, p, fresh(), Local, nil); r != (GateResult{Reason: c.want}) {
				t.Errorf("%q:%+v", c.ret, r)
			}
		}
		// block=false 才放行,不管 reason 寫什麼
		p := gatePolicy
		p.Rules = []ToolRule{ruleReturning("有原因但不擋", false)}
		if r := CheckToolCall("main", "t", args, p, fresh(), Local, nil); r != (GateResult{OK: true}) {
			t.Errorf("block=false:%+v", r)
		}
	})

	t.Run("允許清單或額度檢查丟例外 → 回擋,不往外丟", func(t *testing.T) {
		// nil 清單就是空清單,照樣擋
		p := gatePolicy
		p.Tools = nil
		if r := CheckToolCall("main", "t", args, p, fresh(), Local, nil); r.OK {
			t.Fatalf("nil tools:%+v", r)
		}
		// 額度無法使用:nil *Budget
		if r := CheckToolCall("main", "t", args, gatePolicy, nil, Local, nil); r != (GateResult{Reason: "規則檢查失敗"}) {
			t.Fatalf("nil budget:%+v", r)
		}
	})

	t.Run("被規則擋下的呼叫也計數", func(t *testing.T) {
		b := fresh()
		p := gatePolicy
		p.Rules = []ToolRule{ruleReturning("不行", true)}
		CheckToolCall("main", "t", args, p, b, Local, nil)
		if s := b.Snapshot().Session; s != 1 {
			t.Fatalf("session=%d", s)
		}
	})
}

// 規則 panic(任何值,含 nil)、nil 規則、規則裡再 panic 的 TurnCount → 一律擋,不往外丟,也不卡住 budget 的鎖。
func TestGateRulePanicIsBlock(t *testing.T) {
	b := NewBudget(DefaultLimits(), nil)
	panics := []ToolRule{
		func(string, map[string]any, RuleCtx) (string, bool) { panic("x") },
		func(string, map[string]any, RuleCtx) (string, bool) { panic(nil) },
		func(string, map[string]any, RuleCtx) (string, bool) { panic(errors.New("boom")) },
		func(_ string, a map[string]any, _ RuleCtx) (string, bool) { return a["missing"].(string), false }, // 型別斷言失敗
		func(string, map[string]any, RuleCtx) (string, bool) {
			var m map[string]int
			m["x"] = 1
			return "", false
		},
		nil,
	}
	for i, rule := range panics {
		p := gatePolicy
		p.Rules = []ToolRule{ruleReturning("", false), rule, ruleReturning("", false)}
		if r := CheckToolCall("main", "t", map[string]any{}, p, b, Local, nil); r != (GateResult{Reason: "規則檢查失敗"}) {
			t.Errorf("#%d:%+v", i, r)
		}
	}
	// 鎖沒卡住、計數照算
	if n := b.TurnCount("main", "t"); n != len(panics) {
		t.Fatalf("turnCount=%d", n)
	}
	if !CheckToolCall("main", "t", map[string]any{}, gatePolicy, b, Local, nil).OK {
		t.Fatal("panic 之後的正常呼叫應放行")
	}
}

// 差異測試:規則與步驟用小規格描述,兩邊各自解譯,比對每一步結果與最後的 snapshot。

type gateRuleSpec struct {
	Kind    string `json:"kind"` // pass / block / turnGt / privacy / name
	Reason  string `json:"reason"`
	Tool    string `json:"tool,omitempty"`
	N       int    `json:"n,omitempty"`
	Privacy string `json:"privacy,omitempty"`
}

type gateStep struct {
	Op    string `json:"op"` // call / reset / spend / count
	Agent string `json:"agent"`
	Tool  string `json:"tool,omitempty"`
}

type gateSpec struct {
	Limits struct {
		PerTurn    int            `json:"perTurn"`
		PerSession int            `json:"perSession"`
		PerTool    map[string]int `json:"perTool"`
	} `json:"limits"`
	Tools   []string        `json:"tools"`
	Privacy Privacy         `json:"privacy"`
	Rules   []gateRuleSpec  `json:"rules"`
	Steps   []gateStep      `json:"steps"`
	Restore json.RawMessage `json:"restore,omitempty"`
}

func (s gateSpec) rules() []ToolRule {
	var out []ToolRule
	for _, r := range s.Rules {
		out = append(out, func(name string, _ map[string]any, ctx RuleCtx) (string, bool) {
			switch r.Kind {
			case "block":
				return r.Reason, true
			case "turnGt":
				return r.Reason, ctx.TurnCount(r.Tool) > r.N
			case "privacy":
				return r.Reason, string(ctx.Privacy) == r.Privacy
			case "name":
				return r.Reason, name == r.Tool
			}
			return "", false
		})
	}
	return out
}

func gateJSON(r GateResult) map[string]any {
	if r.OK {
		return map[string]any{"ok": true}
	}
	m := map[string]any{"ok": false, "reason": r.Reason}
	if r.Cap {
		m["cap"] = true
	}
	return m
}

// runGateSpec 回 (每一步結果, snapshot, 是否用完)。
func runGateSpec(s gateSpec) ([]any, BudgetState) {
	l := DefaultLimits()
	l.PerTurn, l.PerSession, l.PerTool = s.Limits.PerTurn, s.Limits.PerSession, s.Limits.PerTool
	var st *BudgetState
	if s.Restore != nil {
		st = restoreJSON(string(s.Restore))
	}
	b := NewBudget(l, st)
	p := Policy{Tools: s.Tools, Limits: l, Rules: s.rules()}
	var steps []any
	for _, x := range s.Steps {
		switch x.Op {
		case "call":
			steps = append(steps, gateJSON(CheckToolCall(x.Agent, x.Tool, map[string]any{}, p, b, s.Privacy, nil)))
		case "reset":
			b.ResetTurn(x.Agent)
			steps = append(steps, nil)
		case "spend":
			steps = append(steps, b.Spend())
		case "count":
			steps = append(steps, b.TurnCount(x.Agent, x.Tool))
		}
	}
	snap := b.Snapshot()
	snap.Tokens = nil // golden 沒有 tokens:TS 版沒有這個計數
	return steps, snap
}

func pick[T any](r *rand.Rand, xs ...T) T { return xs[r.IntN(len(xs))] }

func randGateSpec(r *rand.Rand) gateSpec {
	var s gateSpec
	// 原型鍵(constructor、__proto__)是 JS 物件查表的已知漏洞,不放進 golden 測試(TestBudgetPrototypeKeyTool 鎖 Go 的正確行為)
	tools := []string{"a", "b", "c", "x", "工具"}
	s.Limits.PerTurn, s.Limits.PerSession = r.IntN(6), r.IntN(12)
	if r.IntN(2) == 0 {
		s.Limits.PerTool = map[string]int{pick(r, tools...): r.IntN(4)}
	}
	for _, tl := range tools[:4] {
		if r.IntN(2) == 0 {
			s.Tools = append(s.Tools, tl)
		}
	}
	if s.Tools == nil {
		s.Tools = []string{}
	}
	s.Privacy = pick(r, Local, Remote)
	reasons := []string{"", "不行", "擋下:全形 ＡＢＣ　１２３", "null"}
	for range r.IntN(4) {
		s.Rules = append(s.Rules, gateRuleSpec{
			Kind: pick(r, "pass", "block", "turnGt", "privacy", "name"), Reason: pick(r, reasons...),
			Tool: pick(r, tools...), N: r.IntN(4), Privacy: string(pick(r, Local, Remote)),
		})
	}
	for range 1 + r.IntN(15) {
		s.Steps = append(s.Steps, gateStep{
			Op: pick(r, "call", "call", "call", "call", "reset", "spend", "count"), Agent: pick(r, "main", "sub"), Tool: pick(r, tools...),
		})
	}
	if r.IntN(3) == 0 {
		cnt := func() string {
			if r.IntN(5) == 0 {
				return pick(r, "-1", "1.5", "null", `"0"`)
			}
			return pick(r, "0", "1", "2", "5")
		}
		turn := "{"
		for i := range r.IntN(3) {
			if i > 0 {
				turn += ","
			}
			turn += fmt.Sprintf(`%q:`, pick(r, "main", "sub"))
			turn += pick(r, fmt.Sprintf(`{"calls":%s,"perTool":{%q:%s}}`, cnt(), pick(r, tools...), cnt()),
				fmt.Sprintf(`{"calls":%s,"perTool":{}}`, cnt()), "null", `{"calls":0,"perTool":[]}`)
		}
		turn += "}"
		s.Restore = json.RawMessage(fmt.Sprintf(`{"session":%s,"turn":%s}`, cnt(), pick(r, turn, turn, turn, "null", "[]")))
	}
	return s
}

func TestGateGolden(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	var specs []gateSpec
	for range 2000 {
		specs = append(specs, randGateSpec(r))
	}
	cases := make([]goldenCase, len(specs))
	for i, s := range specs {
		b, _ := json.Marshal(s)
		cases[i] = goldenCase{Fn: "gate", Spec: b}
	}
	want := loadGolden(t, cases)
	fails, exhausted := 0, 0
	for i, s := range specs {
		steps, snap := runGateSpec(s)
		gb, _ := json.Marshal(map[string]any{"steps": steps, "snapshot": snap})
		got, wantM := normalize(t, gb).(map[string]any), normalize(t, want[i]).(map[string]any)
		if snap.Exhausted {
			// 用完時 golden 的壞計數是 Infinity(JSON 成 null),Go 沒存;只比 session 與非 count 步驟
			exhausted++
			for _, m := range []map[string]any{got, wantM} {
				m["snapshot"].(map[string]any)["turn"] = nil
				for j, x := range s.Steps {
					if x.Op == "count" {
						m["steps"].([]any)[j] = nil
					}
				}
			}
		}
		if !reflectEqual(got, wantM) {
			fails++
			if fails <= 10 {
				sb, _ := json.Marshal(s)
				t.Errorf("spec %s:\n  go: %s\n  golden: %s", sb, gb, want[i])
			}
		}
	}
	t.Logf("差異測試 %d 筆(其中還原後用完 %d 筆),不一致 %d 筆", len(specs), exhausted, fails)
}

// PastCalls:呼叫與結果照順序配對(id 跨回應會重複);notRun 的不算;最後一批還沒有結果的不算;對不上回錯。
func TestPastCalls(t *testing.T) {
	c := func(id, name string, args map[string]any) Part {
		return Part{Type: PartToolCall, ID: id, Name: name, Args: args}
	}
	asst := func(ps ...Part) Message { return Message{Role: RoleAssistant, Content: ps} }
	res := func(id, name string, notRun bool) Message {
		return Message{Role: RoleToolResult, ToolCallID: id, ToolName: name, NotRun: notRun}
	}
	user := Message{Role: RoleUser}
	eff := func(name string) Effects {
		return map[string]Effects{"read": EffectsFSRead, "send": EffectsNetwork}[name]
	}
	args := map[string]any{"p": map[string]any{"q": "a"}}
	msgs := []Message{
		user, asst(Part{Type: PartText, Text: "x"}, c("read-0", "read", args)), res("read-0", "read", false),
		asst(c("read-0", "read", map[string]any{"p": "b"}), c("gone-1", "gone", nil)), res("read-0", "read", true), res("gone-1", "gone", false),
		asst(), user, asst(c("send-0", "send", nil), c("read-1", "read", nil), c("send-2", "send", nil)), res("send-0", "send", false),
	}
	got, err := PastCalls(msgs, eff)
	want := []PastCall{
		{Tool: "read", Args: map[string]any{"p": map[string]any{"q": "a"}}, Effects: EffectsFSRead},
		{Tool: "gone", Args: map[string]any{}, Effects: ""},
		{Tool: "send", Args: map[string]any{}, Effects: EffectsNetwork},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	got[0].Args["p"].(map[string]any)["q"] = "改掉"
	if args["p"].(map[string]any)["q"] != "a" {
		t.Fatal("Args 要是深複本")
	}
	bad := map[string][]Message{
		"沒有呼叫的結果":    {user, res("a", "read", false)},
		"多一個結果":      {asst(c("a", "read", nil)), res("a", "read", false), res("a", "read", false)},
		"名稱不同":       {asst(c("a", "read", nil)), res("a", "send", false)},
		"id 不同":      {asst(c("a", "read", nil)), res("b", "read", false)},
		"順序不同":       {asst(c("a", "read", nil), c("b", "send", nil)), res("b", "send", false), res("a", "read", false)},
		"前一批少結果":     {asst(c("a", "read", nil), c("b", "send", nil)), res("a", "read", false), user, asst(c("c", "send", nil))},
		"notRun 也要對": {asst(c("a", "read", nil)), res("b", "read", true)},
		"參數不能複製":     {asst(c("a", "read", map[string]any{"f": func() {}})), res("a", "read", false)},
	}
	for name, m := range bad {
		if got, err := PastCalls(m, eff); err == nil || got != nil {
			t.Errorf("%s 應回錯:%+v", name, got)
		}
	}
}

// 規則的 Calls:拿得到先前的呼叫;整理失敗(回錯、panic、沒接)一律擋,規則放行、回別的原因或自己 recover 都一樣;
// 沒有規則呼叫 Calls 就不整理。
func TestGatePastCalls(t *testing.T) {
	want := []PastCall{{Tool: "read", Args: map[string]any{}, Effects: EffectsFSRead}}
	run := func(past func() ([]PastCall, error), rules ...ToolRule) GateResult {
		p := gatePolicy
		p.Rules = rules
		return CheckToolCall("main", "t", map[string]any{}, p, NewBudget(DefaultLimits(), nil), Local, past)
	}
	var got []PastCall
	see := func(_ string, _ map[string]any, ctx RuleCtx) (string, bool) { got = ctx.Calls(); return "", false }
	if r := run(func() ([]PastCall, error) { return want, nil }, see); !r.OK || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %+v", r, got)
	}
	swallow := func(_ string, _ map[string]any, ctx RuleCtx) (why string, block bool) {
		defer func() { _ = recover() }()
		ctx.Calls()
		return "", false
	}
	other := func(_ string, _ map[string]any, ctx RuleCtx) (string, bool) { ctx.Calls(); return "別的原因", true }
	for name, past := range map[string]func() ([]PastCall, error){
		"回錯":    func() ([]PastCall, error) { return want, errors.New("對不上") },
		"panic": func() ([]PastCall, error) { panic("x") },
		"沒接":    nil,
	} {
		for i, rule := range []ToolRule{see, swallow, other} {
			got = want
			if r := run(past, rule, ruleReturning("", false)); r != (GateResult{Reason: "規則檢查失敗"}) {
				t.Errorf("%s 規則 %d:%+v", name, i, r)
			}
			if i == 0 && got != nil {
				t.Errorf("%s:失敗時 Calls 要回 nil:%+v", name, got)
			}
		}
	}
	n := 0
	twice := func(_ string, _ map[string]any, ctx RuleCtx) (string, bool) {
		ctx.Calls()
		ctx.Calls()
		return "", false
	}
	if r := run(func() ([]PastCall, error) {
		if n++; n == 1 {
			return nil, errors.New("對不上")
		}
		return want, nil
	}, twice); r.OK {
		t.Error("第二次成功不能蓋掉第一次的失敗")
	}
	if r := run(func() ([]PastCall, error) { t.Error("沒人要就不該整理"); return nil, nil }, ruleReturning("", false)); !r.OK {
		t.Fatalf("%+v", r)
	}
}
