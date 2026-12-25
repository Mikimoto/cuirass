//go:build test

package usecase_test

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

// pastRec 記下每次規則看到的先前呼叫:「這次的工具<先前的工具(參數 p),…」。
type pastRec struct {
	mu  sync.Mutex
	got []string
}

func (r *pastRec) rule(name string, _ map[string]any, ctx entity.RuleCtx) (string, bool) {
	s := name + "<"
	for _, c := range ctx.Calls() {
		p, _ := c.Args["p"].(string)
		s += c.Tool + ":" + p + ":" + string(c.Effects) + ","
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, s)
	return "", name == "blocked"
}

func (r *pastRec) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	got := r.got
	r.got = nil
	return got
}

func pastTool(name string, eff entity.Effects, run func(context.Context)) entity.ToolDef {
	return agentTool(func(d *entity.ToolDef) {
		d.Name, d.Effects = name, eff
		d.Parameters = entity.Schema{"type": "object", "additionalProperties": false, "properties": map[string]any{"p": map[string]any{"type": "string"}}}
		d.Execute = func(ctx context.Context, _ map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			if run != nil {
				run(ctx)
			}
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
}

// batches 每次回應一批工具呼叫;id 每次都從 0 重新編號(同 Google provider)。
func batches(bs ...[]string) *fakeLLM {
	i := 0
	return &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
		if i >= len(bs) || bs[i] == nil {
			i++
			yield(doneEv([]entity.Part{textPart("完")}, entity.Local, "stop"))
			return
		}
		var ps []entity.Part
		for n, s := range bs[i] {
			ps = append(ps, entity.Part{Type: entity.PartToolCall, ID: s + "-" + string(rune('0'+n)), Name: s, Args: map[string]any{"p": string(rune('A' + i))}})
		}
		i++
		yield(doneEv(ps, entity.Local, "toolUse"))
	}}
}

// 規則看得到:同一批排在前面的、前幾次回應與前幾輪的;id 重複也配到自己的參數;被規則擋下的不算;執行中被中止的算,同一批還沒跑的不算。
func TestRuleSeesPastCalls(t *testing.T) {
	rec, started := &pastRec{}, make(chan struct{})
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{batches([]string{"read", "blocked", "send"}, []string{"read"}, nil, []string{"hang", "send"}, []string{"send"})},
		Tools: []entity.ToolDef{pastTool("read", entity.EffectsFSRead, nil), pastTool("blocked", entity.EffectsNone, nil),
			pastTool("send", entity.EffectsNetwork, nil), pastTool("hang", entity.EffectsNone, func(ctx context.Context) { close(started); <-ctx.Done() })},
		Policy: PolicyOptions{Rules: []entity.ToolRule{rec.rule}},
	})
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	eqStrs(t, rec.take(), []string{"read<", "blocked<read:A:fs-read,", "send<read:A:fs-read,", "read<read:A:fs-read,send:A:network,"})
	const first = "read:A:fs-read,send:A:network,read:B:fs-read,"
	second := promptAsync(a, "二")
	<-started
	a.Abort()
	awaitOK(t, second)
	eqStrs(t, rec.take(), []string{"hang<" + first})
	awaitOK(t, promptAsync(a, "三"))
	eqStrs(t, rec.take(), []string{"send<" + first + "hang:D:none,"})
}

// Save 再還原後,規則看到的一樣;已經沒註冊的工具 Effects 是空字串。
func TestRulePastCallsAfterRestore(t *testing.T) {
	opts := func(p *fakeLLM, r *pastRec, session []byte, tools ...entity.ToolDef) AgentOptions {
		return AgentOptions{Providers: []LLMProvider{p}, Tools: tools, Policy: PolicyOptions{Rules: []entity.ToolRule{r.rule}},
			Audit: &sessAudit{}, SessionKey: sessKey, Session: session}
	}
	rec := &pastRec{}
	send := pastTool("send", entity.EffectsNetwork, nil)
	a := mustAgent(t, opts(batches([]string{"read", "blocked", "send"}), rec, nil,
		pastTool("read", entity.EffectsFSRead, nil), pastTool("blocked", entity.EffectsNone, nil), send))
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	blob, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	rec.take()
	b := mustAgent(t, opts(batches([]string{"send"}), rec, blob, send))
	defer b.Dispose()
	awaitOK(t, promptAsync(b, "二"))
	if got := rec.take(); !slices.Equal(got, []string{"send<read:A:,send:A:network,"}) {
		t.Fatal(got)
	}
}

// Calls 的內容固定在這次檢查當下:規則回來後才在別的 goroutine 呼叫,或留到下一輪再呼叫,都一樣,也不搶資料(-race)。
func TestRulePastCallsFixed(t *testing.T) {
	var kept []entity.RuleCtx
	var wg sync.WaitGroup
	rule := func(_ string, _ map[string]any, ctx entity.RuleCtx) (string, bool) {
		want := len(kept)
		kept = append(kept, ctx)
		wg.Go(func() {
			for range 200 {
				if n := len(ctx.Calls()); n != want {
					t.Errorf("第 %d 次檢查看到 %d 筆", want, n)
					return
				}
				runtime.Gosched()
			}
		})
		return "", false
	}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{batches([]string{"read", "read"}, nil, []string{"read", "read"})},
		Tools:     []entity.ToolDef{pastTool("read", entity.EffectsFSRead, nil)},
		Policy:    PolicyOptions{Rules: []entity.ToolRule{rule}},
	})
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	awaitOK(t, promptAsync(a, "二"))
	wg.Wait()
	for i, ctx := range kept {
		if n := len(ctx.Calls()); n != i {
			t.Errorf("留到最後:第 %d 次檢查看到 %d 筆", i, n)
		}
	}
	if len(kept) != 4 {
		t.Fatal(len(kept))
	}
}

// hook 用 runtime.Goexit 結束這輪(例如誤用 t.FailNow):執行過的呼叫沒進紀錄,agent 停用,不能再問也不能存檔。
func TestTurnGoexitDisposes(t *testing.T) {
	n, ran := 0, 0
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{batches([]string{"read", "send"}, []string{"send"})},
		Tools:     []entity.ToolDef{pastTool("read", entity.EffectsFSRead, nil), pastTool("send", entity.EffectsNetwork, func(context.Context) { ran++ })},
		Policy: PolicyOptions{Rules: []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) {
			if n++; n == 2 {
				runtime.Goexit()
			}
			return "", false
		}}},
		Audit: &sessAudit{}, SessionKey: sessKey,
	})
	defer a.Dispose()
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Prompt(context.Background(), "一") }()
	<-done
	if err := a.Prompt(context.Background(), "二"); err == nil || err.Error() != "agent 已停用" {
		t.Errorf("Prompt:%v", err)
	}
	if _, err := a.Save(); err == nil || err.Error() != "agent 已停用" {
		t.Errorf("Save:%v", err)
	}
	if ran != 0 {
		t.Error("send 不該執行")
	}
}

// provider 交出 done 之後馬上改自己的資料(內容、參數、用量),不影響也不搶(-race)對話紀錄:
// 規則看到的、送出去的都是交出當下的內容。
func TestProviderMessageNotShared(t *testing.T) {
	n := 0
	var seen, sent []any
	p := &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, req LLMRequest, yield func(LLMEvent) bool) {
		n++
		for _, m := range req.Messages {
			if m.Role == entity.RoleAssistant {
				sent = append(sent, m.Content[0].Args["p"])
			}
		}
		if n == 40 {
			yield(doneEv([]entity.Part{textPart("完")}, entity.Local, "stop"))
			return
		}
		args := map[string]any{"p": "old"}
		ev := doneEv([]entity.Part{{Type: entity.PartToolCall, ID: "a", Name: "read", Args: args}}, entity.Local, "toolUse")
		ev.Message.Usage = &entity.Usage{Input: 1, Output: 1}
		yield(ev)
		args["p"] = "new"
		ev.Message.Content[0].Name = "send"
		ev.Message.Usage.Output = 1 << 30
		ev.Message.StopReason = "error"
	}}
	big := 1000
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{p}, Tools: []entity.ToolDef{pastTool("read", entity.EffectsFSRead, nil)},
		Policy: PolicyOptions{
			Limits: LimitsOptions{MaxModelCallsPerTurn: &big, PerTurn: &big, PerSession: &big},
			Rules: []entity.ToolRule{func(_ string, _ map[string]any, ctx entity.RuleCtx) (string, bool) {
				for _, c := range ctx.Calls() {
					seen = append(seen, c.Tool+":"+c.Args["p"].(string))
				}
				return "", false
			}},
		},
	})
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	bad := func(want any) func(any) bool { return func(v any) bool { return v != want } }
	if n != 40 || len(seen) != 38*39/2 || len(sent) != 39*40/2 || slices.ContainsFunc(seen, bad("read:old")) || slices.ContainsFunc(sent, bad("old")) {
		t.Fatal(n, len(seen), len(sent), seen, sent)
	}
}

// 參數不能複製(含 MarshalJSON panic):這次回應當成出錯,工具不執行;錯誤不帶參數內容;壞參數不進對話紀錄,之後照常能用。
func TestProviderArgsUncopyable(t *testing.T) {
	for name, v := range map[string]any{"func": func() {}, "panic": panicJSON{}, "壞數字": json.Number("SECRET")} {
		ran := false
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{&fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
				yield(doneEv([]entity.Part{{Type: entity.PartToolCall, ID: "a", Name: "read", Args: map[string]any{"p": v}}}, entity.Local, "toolUse"))
			}}},
			Tools: []entity.ToolDef{pastTool("read", entity.EffectsFSRead, func(context.Context) { ran = true })},
		})
		var ends []string
		a.On(func(e Event) {
			if e.Type == "turn_end" {
				ends = append(ends, e.Reason)
			}
		})
		awaitOK(t, promptAsync(a, "一"))
		if ran || !slices.Equal(ends, []string{"error"}) {
			t.Error(name, ran, ends)
		}
		msgs := a.Messages()
		if len(msgs) != 2 || msgs[1].StopReason != "error" || msgs[1].ErrorMessage != "模型回應的工具參數不能複製" {
			t.Errorf("%s:%+v", name, msgs)
		}
		a.Dispose()
	}
}

type panicJSON struct{}

func (panicJSON) MarshalJSON() ([]byte, error) { panic("壞") }
