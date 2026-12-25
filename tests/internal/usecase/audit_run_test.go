//go:build test

package usecase_test

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

func (r *turnRec) all() []entity.AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.audits)
}

func callStep(name string) stubp.Step { return stubp.Step{ToolCall: &stubp.Call{Name: name}} }

// 兩個 agent 共用一個 sink:各自的 run 不同,seq 各自是 1..N,turn 從 1 開始。
func TestAuditRunSeq(t *testing.T) {
	rec := &turnRec{}
	mk := func() *Agent {
		return mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("t"), {Text: "一"}, callStep("t"), {Text: "二"}}, nil)},
			Tools:     []entity.ToolDef{agentTool(nil)}, Audit: rec,
		})
	}
	a, b := mk(), mk()
	defer a.Dispose()
	defer b.Dispose()
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(a.RunID()) || a.RunID() == b.RunID() {
		t.Fatal(a.RunID(), b.RunID())
	}
	var wg sync.WaitGroup
	for _, x := range []*Agent{a, b} {
		wg.Go(func() {
			for range 2 {
				if err := x.Prompt(context.Background(), "一"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for _, x := range []*Agent{a, b} {
		var seqs []uint64
		var turns []int
		for _, e := range rec.all() {
			if e.Run == x.RunID() {
				seqs, turns = append(seqs, e.Seq), append(turns, e.Turn)
			}
		}
		if !slices.Equal(seqs, []uint64{1, 2}) || !slices.Equal(turns, []int{1, 2}) {
			t.Errorf("seq=%v turn=%v", seqs, turns)
		}
	}
}

// gapSink:第一筆 tool 寫入失敗(回 false 或 panic)。
type gapSink struct {
	turnRec
	fail func() bool
	once sync.Once
}

func (s *gapSink) Write(e entity.AuditEvent) (ok bool) {
	ok = true
	s.once.Do(func() { ok = s.fail() })
	return ok && s.turnRec.Write(e)
}

// 寫入失敗也用掉號碼:看得到跳號。
func TestAuditSeqGapOnFailure(t *testing.T) {
	for name, fail := range map[string]func() bool{"false": func() bool { return false }, "panic": func() bool { panic("x") }} {
		t.Run(name, func(t *testing.T) {
			rec := &gapSink{fail: fail}
			a := mustAgent(t, AgentOptions{
				Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("t"), callStep("t"), {Text: "完"}}, nil)},
				Tools:     []entity.ToolDef{agentTool(nil)}, Audit: rec,
			})
			defer a.Dispose()
			if err := a.Prompt(context.Background(), "一"); err != nil {
				t.Fatal(err)
			}
			if es := rec.all(); len(es) != 1 || es[0].Seq != 2 {
				t.Fatalf("%+v", es)
			}
		})
	}
}

// 第一輪的工具不理會中止,到第二輪進行中才連外、讀檔:稽核記第一輪。工具自己塞的 ctx 也蓋不掉。
func TestAuditTurnFollowsCall(t *testing.T) {
	for eff, kind := range map[entity.Effects]string{entity.EffectsNetwork: "egress_block", entity.EffectsFSRead: "fs_block"} {
		t.Run(kind, func(t *testing.T) { auditTurnFollowsCall(t, eff, kind) })
	}
}

func auditTurnFollowsCall(t *testing.T, eff entity.Effects, kind string) {
	dir, _ := fsDir(t)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	probe := func(tc entity.ToolCtx) {
		forged := entity.WithCaller(context.Background(), "fake", "fake", 99)
		_, _ = tc.HTTP(forged, "https://evil.example/x", entity.HTTPOptions{})
		_, _ = tc.FS(forged, filepath.Join(dir, "..", "x"))
	}
	mk := func(name string, f func(entity.ToolCtx)) entity.ToolDef {
		return agentTool(func(d *entity.ToolDef) {
			d.Name, d.Effects = name, eff
			d.Execute = func(_ context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				f(tc)
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})
	}
	rec := &turnRec{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("late"), callStep("now"), {Text: "完"}}, nil)},
		Tools: []entity.ToolDef{
			mk("late", func(tc entity.ToolCtx) { close(started); <-release; probe(tc); close(finished) }),
			mk("now", func(tc entity.ToolCtx) { close(release); <-finished; probe(tc) }),
		},
		Policy: PolicyOptions{ReadDirs: []string{dir}}, Audit: rec,
	})
	defer a.Dispose()
	first := promptAsync(a, "一")
	<-started
	a.Abort()
	awaitOK(t, first)
	awaitOK(t, promptAsync(a, "二"))
	want := map[string]int{"late": 1, "now": 2}
	n := 0
	for _, e := range rec.all() {
		if e.Turn != want[e.Tool] || e.Agent != "main" {
			t.Errorf("%+v", e)
		}
		if e.Kind == kind {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("擋下的稽核應有 2 筆:%+v", rec.all())
	}
}

// AgentOptions.Name:預設 main;不合法回錯;同意、主機呼叫、事件、稽核都收到這個名稱;換名稱還原不改變額度。
func TestAgentName(t *testing.T) {
	stub := func(steps ...stubp.Step) []LLMProvider { return []LLMProvider{stubOf("", "", steps, nil)} }
	for _, bad := range []string{"a b", "客服", "a\nb", string(make([]byte, 65))} {
		if _, err := NewAgent(AgentOptions{Name: bad, Providers: stub(), System: sys}, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil {
			t.Errorf("%q 應回錯", bad)
		}
	}
	var mu sync.Mutex
	got := map[string]string{}
	see := func(k, v string) { mu.Lock(); got[k] = v; mu.Unlock() }
	rec := &turnRec{}
	key := make([]byte, entity.SessionKeyMin)
	opts := AgentOptions{
		Name: "support", Audit: rec, SessionKey: key,
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) {
			d.HostCalls = []string{"h"}
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				_, err := tc.Host(ctx, "h", map[string]any{})
				return entity.ToolOutput{Content: "ok"}, err
			}
		})},
		HostCalls: map[string]entity.HostCall{"h": {
			Parameters: entity.Schema{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
			Run: func(_ context.Context, i entity.HostCallInfo, _ map[string]any) (any, error) {
				see("host", i.Agent)
				return "ok", nil
			},
		}},
		Policy: PolicyOptions{
			Confirm: func(string, map[string]any) bool { return true },
		},
		Consent: func(_ context.Context, r entity.ConsentRequest) (entity.ConsentAnswer, error) {
			see("consent", r.Agent)
			return entity.ConsentAnswer{OK: true, By: "u1"}, nil
		},
	}
	opts.Providers = stub(callStep("t"), stubp.Step{Text: "完"})
	a := mustAgent(t, opts)
	defer a.Dispose()
	a.On(func(e Event) { see("event", e.Agent) })
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"host", "consent", "event"} {
		if got[k] != "support" {
			t.Errorf("%s 收到 %q", k, got[k])
		}
	}
	es := rec.all()
	if len(es) < 3 {
		t.Fatalf("%+v", es)
	}
	for _, e := range es {
		if e.Agent != "support" || e.Turn != 1 {
			t.Errorf("%+v", e)
		}
	}
	blob, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	opts.Name, opts.Session, opts.Providers = "", blob, stub(callStep("t"), stubp.Step{Text: "完"})
	b := mustAgent(t, opts)
	defer b.Dispose()
	if err := b.Prompt(context.Background(), "二"); err != nil {
		t.Fatal(err)
	}
	if s := b.Budget(); s.Exhausted || s.Session != 2*a.Budget().Session {
		t.Errorf("%+v", s)
	}
	if e := rec.all()[len(es)]; e.Agent != "main" || e.Run == a.RunID() || e.Seq != 1 {
		t.Errorf("%+v", e)
	}
	// New 時寫的稽核也有 agent、run、seq,沒有 turn
	opts.Session = []byte("壞")
	c := mustAgent(t, opts)
	defer c.Dispose()
	last := rec.all()
	if e := last[len(last)-1]; e.Kind != "session_restore_failed" || e.Agent != "main" || e.Run != c.RunID() || e.Seq != 1 || e.Turn != 0 {
		t.Errorf("%+v", e)
	}
}

// 一輪裡各種寫入點寫的每一筆都有執行編號、不重複的序號、輪次與 agent:漏填的欄位編譯照過,只有這裡抓得到。
func TestAuditEveryRecordTagged(t *testing.T) {
	dir, file := fsDir(t)
	tool := func(name string, eff entity.Effects, f func(context.Context, entity.ToolCtx) string) entity.ToolDef {
		return agentTool(func(d *entity.ToolDef) {
			d.Name, d.Effects, d.HostCalls = name, eff, []string{"h"}
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: f(ctx, tc)}, nil
			}
		})
	}
	rec := &turnRec{}
	limits := LimitsOptions{ToolTimeoutMs: ip(300), PerTool: map[string]int{"capped": 1}}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", entity.Remote, []stubp.Step{
			callStep("all"), callStep("net"), callStep("slow"), callStep("denied"), callStep("capped"), callStep("capped"), // 到上限,這輪結束
			{Text: "完"},
		}, nil)},
		Tools: []entity.ToolDef{
			tool("net", entity.EffectsNetwork, func(ctx context.Context, tc entity.ToolCtx) string {
				_, _ = tc.HTTP(ctx, "https://evil.example/x", entity.HTTPOptions{})
				return ""
			}),
			tool("all", entity.EffectsFSWrite, func(ctx context.Context, tc entity.ToolCtx) string {
				_, _ = tc.FS(ctx, filepath.Join(dir, "..", "x"))
				_ = tc.Write(ctx, file, "新")
				_ = tc.Write(ctx, filepath.Join(dir, "..", "x"), "新")
				_, _ = tc.Host(ctx, "h", map[string]any{"order": "A1"})
				return "token sk-abcdefghijklmnopqrstuvwx"
			}),
			tool("slow", entity.EffectsNone, func(ctx context.Context, _ entity.ToolCtx) string { <-ctx.Done(); return "" }),
			tool("capped", entity.EffectsNone, func(context.Context, entity.ToolCtx) string { return "" }),
			tool("denied", entity.EffectsFSWrite, func(context.Context, entity.ToolCtx) string { return "" }),
		},
		HostCalls: map[string]entity.HostCall{"h": {
			Parameters: hostSchema(),
			Run:        func(context.Context, entity.HostCallInfo, map[string]any) (any, error) { return "ok", nil },
		}},
		Policy: PolicyOptions{ReadDirs: []string{dir}, WriteDirs: []string{dir}, Limits: limits},
		Consent: func(_ context.Context, r entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{OK: r.Tool == "all", By: "u1"}, nil
		},
		Masking:   &Masking{Snapshot: func() ([]float64, error) { return nil, errors.New("壞") }},
		Verifiers: []Verifier{func(context.Context, string, VerifyCtx) (string, error) { return "", errors.New("壞") }},
		Audit:     rec,
	})
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	n := len(rec.all())
	awaitOK(t, promptAsync(a, "二"))
	kinds, seqs := map[string]bool{}, map[uint64]bool{}
	for i, e := range rec.all() {
		turn := 1
		if i >= n {
			turn = 2
		}
		if e.Run != a.RunID() || e.Seq == 0 || seqs[e.Seq] || e.Turn != turn || e.Agent != "main" {
			t.Errorf("%+v", e)
		}
		kinds[e.Kind], seqs[e.Seq] = true, true
	}
	for _, k := range []string{"tool", "block", "cap", "egress_block", "fs_block", "fs_write", "host_call", "tool_timeout",
		"redacted", "consent_granted", "consent_denied", "mask_fallback", "output_flag"} {
		if !kinds[k] {
			t.Errorf("沒寫到 %s:%v", k, kinds)
		}
	}
}

// 第一輪驗證器的 Ask 被放棄,到第二輪才遮蔽失敗:mask_fallback 記第一輪。
func TestAuditAbandonedAskKeepsTurn(t *testing.T) {
	inAsk, release, asked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	rec := &turnRec{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", entity.Remote, []stubp.Step{{Text: "一"}, {Text: "二"}}, nil)},
		Masking: &Masking{Snapshot: func() ([]float64, error) {
			if calls.Add(1) != 2 { // 第 2 次是第一輪的 Ask
				return nil, nil
			}
			close(inAsk)
			<-release
			return nil, errors.New("壞")
		}},
		Verifiers: []Verifier{func(ctx context.Context, text string, vc VerifyCtx) (string, error) {
			if text == "二" {
				close(release)
				<-asked
				return text, nil
			}
			defer close(asked)
			_, err := vc.Ask(ctx, "s", "u")
			return text, err
		}},
		Audit: rec,
	})
	defer a.Dispose()
	first := promptAsync(a, "一")
	<-inAsk
	a.Abort()
	awaitOK(t, first)
	awaitOK(t, promptAsync(a, "二"))
	n := 0
	for _, e := range rec.all() {
		if e.Kind == "mask_fallback" {
			n++
			if e.Turn != 1 {
				t.Errorf("%+v", e)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%+v", rec.all())
	}
}

// 同一個 agent 併發寫入:序號不重複、不跳號。
func TestAuditSeqConcurrent(t *testing.T) {
	const n = 1000
	rec := &turnRec{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("t"), {Text: "完"}}, nil)},
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) {
			d.Effects = entity.EffectsNetwork
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				var wg sync.WaitGroup
				for range 50 {
					wg.Go(func() {
						for range n / 50 {
							_, _ = tc.HTTP(ctx, "https://evil.example/x", entity.HTTPOptions{})
						}
					})
				}
				wg.Wait()
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})},
		Audit: rec,
	})
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	seen := map[uint64]bool{}
	for _, e := range rec.all() {
		if seen[e.Seq] || e.Seq < 1 || e.Seq > n+1 {
			t.Fatalf("序號重複或跳號:%d", e.Seq)
		}
		seen[e.Seq] = true
	}
	if len(seen) != n+1 { // 加上 tool 那一筆
		t.Fatal(len(seen))
	}
}

// 輪次:排隊中被取消的不占;輪到之後 TurnTimeout hook panic 的那次占一個。
func TestAuditTurnNumbering(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var boom atomic.Bool
	rec := &turnRec{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("t"), {Text: "一"}, callStep("t"), {Text: "二"}}, nil)},
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				once.Do(func() { close(started); <-release })
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})},
		TurnTimeout: func(ProviderInfo) time.Duration {
			if boom.Load() {
				panic("壞")
			}
			return 0
		},
		Audit: rec,
	})
	defer a.Dispose()
	first := promptAsync(a, "一")
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan error, 1)
	go func() { queued <- a.Prompt(ctx, "取消") }()
	waitQueue(t, a, 2)
	cancel()
	if err := await(t, queued); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	awaitOK(t, first)
	boom.Store(true)
	if err := a.Prompt(context.Background(), "壞"); err == nil {
		t.Fatal("hook panic 應回錯")
	}
	boom.Store(false)
	awaitOK(t, promptAsync(a, "二"))
	var turns []int
	for _, e := range rec.all() {
		turns = append(turns, e.Turn)
	}
	if !slices.Equal(turns, []int{1, 3}) {
		t.Fatal(turns)
	}
}

type recRunner struct {
	ToolRunner
	turns []int
}

func (r *recRunner) Run(ctx context.Context, tr ToolRun) RunResult {
	r.turns = append(r.turns, tr.Turn)
	return r.ToolRunner.Run(ctx, tr)
}

// runner 自己寫稽核(沙箱的 sandbox_crash 等),輪次要從 ToolRun 拿到。
func TestAuditTurnReachesRunner(t *testing.T) {
	r := &recRunner{ToolRunner: InProcessRunner()}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{callStep("t"), {Text: "一"}, callStep("t"), {Text: "二"}}, nil)},
		System:    sys, Tools: []entity.ToolDef{agentTool(nil)},
	}, newClient, newFS, newWrite, func([]string, entity.AuditSink) (ToolRunner, error) { return r, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	awaitOK(t, promptAsync(a, "一"))
	awaitOK(t, promptAsync(a, "二"))
	if !slices.Equal(r.turns, []int{1, 2}) {
		t.Fatal(r.turns)
	}
}
