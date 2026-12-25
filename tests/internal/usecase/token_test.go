//go:build test

package usecase_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

func usedTokens(t *testing.T, b entity.BudgetState) int {
	t.Helper()
	if b.Tokens == nil {
		t.Fatal("用量應該已知")
	}
	return *b.Tokens
}

func usageEv(content []entity.Part, stop string, u *entity.Usage) LLMEvent {
	e := doneEv(content, entity.Local, stop)
	e.Message.Usage = u
	return e
}

func tokenCap(n int) func(*entity.Limits) { return func(l *entity.Limits) { l.TokensPerSession = &n } }

func TestTurnTokenCap(t *testing.T) {
	calls := 0
	p := &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
		calls++
		yield(usageEv([]entity.Part{{Type: entity.PartToolCall, ID: "c", Name: "t", Args: map[string]any{}}}, "toolUse", &entity.Usage{Input: 40, Output: 10}))
	}}
	h := newTurnH(turnOpts{provider: p, limits: tokenCap(100)})
	h.run(t, nil, userMsg("hi", entity.Local))
	eqStrs(t, h.rec.ends(), []string{"cap"})
	if calls != 2 || usedTokens(t, h.deps.Budget.Snapshot()) != 100 {
		t.Fatal(calls, usedTokens(t, h.deps.Budget.Snapshot()))
	}
	if a := h.rec.audit("cap"); a == nil || a.Reason != "本次對話 token 已達上限(100)" {
		t.Fatalf("%+v", a)
	}
	h.run(t, nil, userMsg("再問", entity.Local))
	if calls != 2 || !slices.Equal(h.rec.ends(), []string{"cap", "cap"}) {
		t.Fatal("下一輪也不送", calls, h.rec.ends())
	}
}

// 各種結局記的用量。
func TestTurnTokenCharge(t *testing.T) {
	text := []entity.Part{textPart("好")}
	run := func(u *entity.Usage, stop string) int {
		h := newTurnH(turnOpts{provider: &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
			if stop != "" {
				yield(usageEv(text, stop, u))
			}
		}}})
		h.run(t, nil, userMsg("hi", entity.Local))
		return usedTokens(t, h.deps.Budget.Snapshot())
	}
	if n := run(&entity.Usage{Input: 7, Output: 3}, "stop"); n != 10 {
		t.Error("用回報的值", n)
	}
	est := run(nil, "stop")
	if est < 100 || est >= 4096 { // 安全前言就超過 100
		t.Error("沒回報用估算", est)
	}
	for _, u := range []*entity.Usage{{}, {Input: -5, Output: -5}} {
		if n := run(u, "stop"); n != est {
			t.Error("0 與負數當沒回報", n, est)
		}
	}
	if n := run(&entity.Usage{Input: 7}, "stop"); n <= 7 || n > 7+est {
		t.Error("輸入、輸出分開看", n)
	}
	// 出錯:Anthropic 開頭先報 output 1,不能只算 1
	if n := run(&entity.Usage{Input: 7, Output: 1}, "error"); n != 7+4096 {
		t.Error("出錯", n)
	}
	if n := run(&entity.Usage{Input: 7, Output: 5000}, "error"); n != 5007 {
		t.Error("出錯但回報更多", n)
	}
	if n := run(nil, ""); n < 4096+100 {
		t.Error("沒有完成訊息", n)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	h := newTurnH(turnOpts{timeout: 20 * time.Millisecond, provider: &fakeLLM{privacy: entity.Local, stream: func(context.Context, LLMRequest, func(LLMEvent) bool) {
		close(started)
		<-release
	}}})
	h.run(t, nil, userMsg("hi", entity.Local))
	<-started
	if n := usedTokens(t, h.deps.Budget.Snapshot()); n < 4096+100 {
		t.Error("逾時的預扣不退", n)
	}
}

func TestTurnTokenAsk(t *testing.T) {
	calls := 0
	p := &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
		calls++
		yield(usageEv([]entity.Part{textPart("答")}, "stop", &entity.Usage{Input: 5, Output: 5}))
	}}
	var errs []error
	ask := func(ctx context.Context, s string, vc VerifyCtx) (string, error) {
		for range 2 {
			_, err := vc.Ask(ctx, "s", "u")
			errs = append(errs, err)
		}
		return s, errors.Join(errs...)
	}
	h := newTurnH(turnOpts{provider: p, limits: tokenCap(20), verifiers: []Verifier{ask}})
	out := h.run(t, nil, userMsg("hi", entity.Local))
	if calls != 2 || errs[0] != nil || errs[1] == nil || !strings.Contains(errs[1].Error(), "token") {
		t.Fatal(calls, errs)
	}
	if !out.Messages[len(out.Messages)-1].Unverified {
		t.Fatal("複核被擋要標記")
	}
	eqStrs(t, h.rec.ends(), []string{"done"})
}

func TestAgentTokenLimit(t *testing.T) {
	mk := func(n int, st *entity.BudgetState) (*Agent, error) {
		return NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "好"}, {Text: "好"}}, nil)}, System: sys,
			Restore: st, Policy: PolicyOptions{Limits: LimitsOptions{TokensPerSession: &n}}}, newClient, newFS, newWrite, InProcessRunnerFactory)
	}
	for _, bad := range []int{-1, 1 << 53} {
		if _, err := mk(bad, nil); err == nil || !strings.Contains(err.Error(), "policy.limits.tokensPerSession 必須是非負整數") {
			t.Fatal(bad, err)
		}
	}
	a, err := mk(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := recOf(a)
	for range 2 {
		if err := a.Prompt(context.Background(), "一"); err != nil {
			t.Fatal(err)
		}
	}
	eqStrs(t, r.ends(), []string{"done", "cap"})
	st := a.Budget()
	if a, err = mk(1, &st); err != nil {
		t.Fatal(err)
	}
	r = recOf(a)
	_ = a.Prompt(context.Background(), "二")
	eqStrs(t, r.ends(), []string{"cap"})
}

// provider 的 MaxTokens 是負數(有些服務當成不限)或很大時,預扣不能把先前的用量清掉;出錯時輸出照樣算上限。
type maxTokensLLM struct {
	*fakeLLM
	max int
}

func (p maxTokensLLM) MaxTokens() int { return p.max }

func TestTurnTokenOddMaxTokens(t *testing.T) {
	for _, max := range []int{-1, 1<<53 - 1, 1 << 62} {
		calls, stop := 0, "stop"
		p := maxTokensLLM{&fakeLLM{privacy: entity.Local, stream: func(_ context.Context, req LLMRequest, yield func(LLMEvent) bool) {
			if want := map[bool]int{true: 1<<53 - 1, false: max}[max < 0 || max > 1<<53-1]; req.MaxTokens != want {
				t.Errorf("MaxTokens=%d:送出 %d", max, req.MaxTokens) // 計數與請求要用同一個數字
			}
			calls++
			yield(usageEv([]entity.Part{textPart("好")}, stop, &entity.Usage{Input: 500, Output: 100}))
		}}, max}
		h := newTurnH(turnOpts{provider: p, limits: func(l *entity.Limits) { tokenCap(1000)(l); l.MaxOutputTokens = 1<<53 - 1 }})
		for range 4 {
			h.run(t, nil, userMsg("hi", entity.Local))
		}
		if n := usedTokens(t, h.deps.Budget.Snapshot()); calls != 2 || n != 1200 {
			t.Errorf("MaxTokens=%d:送了 %d 次,用量 %d", max, calls, n)
		}
	}
	p := maxTokensLLM{&fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
		yield(usageEv(nil, "error", &entity.Usage{Input: 7}))
	}}, -1}
	h := newTurnH(turnOpts{provider: p})
	h.run(t, nil, userMsg("hi", entity.Local))
	if n := usedTokens(t, h.deps.Budget.Snapshot()); n != 7+4096 {
		t.Error("負數時用 MaxOutputTokens", n)
	}
}

// 設了上限時一次只送一個:同時 20 個 Ask,也只有一次會超出。
func TestTurnTokenParallelAsk(t *testing.T) {
	var calls atomic.Int32
	p := &fakeLLM{privacy: entity.Local, stream: func(_ context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
		calls.Add(1)
		time.Sleep(time.Millisecond)
		yield(usageEv([]entity.Part{textPart("答")}, "stop", &entity.Usage{Input: 1000, Output: 1}))
	}}
	v := func(ctx context.Context, s string, vc VerifyCtx) (string, error) {
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { _, _ = vc.Ask(ctx, "s", "u") })
		}
		wg.Wait()
		return s, nil
	}
	h := newTurnH(turnOpts{provider: p, verifiers: []Verifier{v}, limits: func(l *entity.Limits) { tokenCap(1500)(l); l.MaxOutputTokens = 1 }})
	h.run(t, nil, userMsg("hi", entity.Local))
	if n := usedTokens(t, h.deps.Budget.Snapshot()); calls.Load() != 2 || n != 2002 {
		t.Fatal(calls.Load(), n)
	}
}

// 排隊時 Ask 的 ctx 就結束:只有已送出的那一個算用量,其他的不送也不預扣。
func TestTurnTokenQueuedAskCancelled(t *testing.T) {
	for range 50 {
		var calls atomic.Int32
		p := &fakeLLM{privacy: entity.Local, stream: func(ctx context.Context, _ LLMRequest, yield func(LLMEvent) bool) {
			if calls.Add(1) > 1 {
				<-ctx.Done()
				return
			}
			yield(usageEv([]entity.Part{textPart("答")}, "stop", &entity.Usage{Input: 5, Output: 5}))
		}}
		v := func(ctx context.Context, s string, vc VerifyCtx) (string, error) {
			actx, cancel := context.WithTimeout(ctx, 2*time.Millisecond)
			defer cancel()
			var wg sync.WaitGroup
			for range 10 {
				wg.Go(func() { _, _ = vc.Ask(actx, "s", "u") })
			}
			wg.Wait()
			return s, nil
		}
		h := newTurnH(turnOpts{provider: p, verifiers: []Verifier{v}, limits: tokenCap(1000000)})
		h.run(t, nil, userMsg("hi", entity.Local))
		if n := usedTokens(t, h.deps.Budget.Snapshot()); calls.Load() > 2 || n > 2*4096 {
			t.Fatalf("送了 %d 次,用量 %d", calls.Load(), n)
		}
	}
}
