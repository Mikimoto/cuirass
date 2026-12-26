//go:build test

package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/repository"
	"github.com/Mikimoto/cuirass/internal/repository/providers"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

func agentTool(over func(*entity.ToolDef)) entity.ToolDef {
	t := entity.ToolDef{
		Name: "t", Description: "d",
		Parameters: entity.Schema{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
		Effects:    entity.EffectsNone,
		Execute: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: map[string]any{"price": 512.5}, Details: map[string]any{"price": 512.5}}, nil
		},
	}
	if over != nil {
		over(&t)
	}
	return t
}

func stubOf(name string, privacy entity.Privacy, script []stubp.Step, onReq func(LLMRequest)) *stubp.Provider {
	return stubp.New(stubp.Options{Name: name, Privacy: privacy, Script: &script, OnRequest: onReq})
}

func sys() string { return "sys" }

// newClient 是根套件交給 NewAgent 的工廠(同 cuirass.New)。
func newClient(hosts []string, headers map[string]map[string]string, audit entity.AuditSink) entity.HTTPClient {
	return repository.NewHTTPClient(repository.HTTPClientOptions{Hosts: hosts, Headers: headers, Audit: audit})
}

// newFS 是根套件交給 NewAgent 的檔案 reader 工廠(同 cuirass.New)。
var newFS = repository.NewFSReader

// newWrite 是根套件交給 NewAgent 的檔案 writer 工廠(同 cuirass.New)。
var newWrite = repository.NewFSWriter

func mustAgent(t *testing.T, o AgentOptions) *Agent {
	t.Helper()
	if o.System == nil {
		o.System = sys
	}
	a, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// glog:多個 gated provider 共用的紀錄。
type glog struct {
	mu    sync.Mutex
	lines []string
}

func (l *glog) add(s string) { l.mu.Lock(); l.lines = append(l.lines, s); l.mu.Unlock() }
func (l *glog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// gatedLLM:每次 stream 先等 gate 放行(或 ctx 結束),再回一句文字。
type gatedLLM struct {
	name  string
	log   *glog
	mu    sync.Mutex
	gates []chan struct{}
}

func (g *gatedLLM) Name() string            { return g.name }
func (g *gatedLLM) Model() string           { return g.name }
func (g *gatedLLM) Privacy() entity.Privacy { return entity.Local }
func (g *gatedLLM) ContextWindow() int      { return 1000 }
func (g *gatedLLM) MaxTokens() int          { return 4096 }
func (g *gatedLLM) Stream(ctx context.Context, req LLMRequest) iter.Seq[LLMEvent] {
	return func(yield func(LLMEvent) bool) {
		text := ""
		for _, p := range req.Messages[len(req.Messages)-1].Content {
			text += p.Text
		}
		g.log.add(g.name + ":start:" + text)
		ch := make(chan struct{})
		g.mu.Lock()
		g.gates = append(g.gates, ch)
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done(): // 收掉,免得 goroutine 留到測試結束
			return
		}
		g.log.add(g.name + ":end:" + text)
		yield(LLMEvent{Type: LLMEventDone, Message: &entity.Message{
			Role: entity.RoleAssistant, Content: []entity.Part{textPart("回 " + text)}, Privacy: entity.Local, Ts: 1, Provider: g.name, StopReason: "stop",
		}})
	}
}

func (g *gatedLLM) started(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.mu.Lock()
		k := len(g.gates)
		g.mu.Unlock()
		if k >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s:等不到第 %d 個 stream(現在 %d)", g.name, n, k)
		}
		time.Sleep(time.Millisecond)
	}
}

func (g *gatedLLM) release(i int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.gates[i])
}

func gated(name string, log *glog) *gatedLLM { return &gatedLLM{name: name, log: log} }

func promptAsync(a *Agent, text string) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- a.Prompt(context.Background(), text) }()
	return ch
}

func await(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Prompt 沒有返回")
		return nil
	}
}

func awaitOK(t *testing.T, ch <-chan error) {
	t.Helper()
	if err := await(t, ch); err != nil {
		t.Fatal(err)
	}
}

// waitQueue 等佇列(排隊中 + 執行中)長度到 n。
func waitQueue(t *testing.T, a *Agent, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		k := a.QueueLen()
		if k == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("佇列長度等不到 %d(現在 %d)", n, k)
		}
		time.Sleep(time.Millisecond)
	}
}

func recOf(a *Agent) *turnRec {
	r := &turnRec{}
	a.On(r.on)
	return r
}

func roles(ms []entity.Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Role)
	}
	return out
}

func ip(n int) *int { return &n }

func TestAgent(t *testing.T) {
	t.Run("輪中呼叫 prompt → 排隊,依序執行", func(t *testing.T) {
		log := &glog{}
		g := gated("a", log)
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}})
		p1 := promptAsync(a, "一")
		g.started(t, 1)
		p2 := promptAsync(a, "二")
		waitQueue(t, a, 2)
		time.Sleep(10 * time.Millisecond)
		eqStrs(t, log.get(), []string{"a:start:一"})
		g.release(0)
		awaitOK(t, p1)
		g.started(t, 2)
		g.release(1)
		awaitOK(t, p2)
		eqStrs(t, log.get(), []string{"a:start:一", "a:end:一", "a:start:二", "a:end:二"})
		eqStrs(t, roles(a.Messages()), []string{"user", "assistant", "user", "assistant"})
	})

	t.Run("abort 後 session 可再 prompt", func(t *testing.T) {
		g := gated("a", &glog{})
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}})
		r := recOf(a)
		p1 := promptAsync(a, "一")
		g.started(t, 1)
		a.Abort()
		awaitOK(t, p1)
		eqStrs(t, r.ends(), []string{"aborted"})
		p2 := promptAsync(a, "二")
		g.started(t, 2)
		g.release(1)
		awaitOK(t, p2)
		eqStrs(t, r.ends(), []string{"aborted", "done"})
	})

	t.Run("abort 只中止目前這輪,排隊中的輪照跑", func(t *testing.T) {
		g := gated("a", &glog{})
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}})
		r := recOf(a)
		p1 := promptAsync(a, "一")
		g.started(t, 1)
		p2 := promptAsync(a, "二")
		waitQueue(t, a, 2)
		a.Abort()
		awaitOK(t, p1)
		g.started(t, 2)
		g.release(1)
		awaitOK(t, p2)
		eqStrs(t, r.ends(), []string{"aborted", "done"})
	})

	t.Run("setProvider 在輪中呼叫 → 下一輪才生效", func(t *testing.T) {
		log := &glog{}
		ga, gb := gated("a", log), gated("b", log)
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{ga, gb}})
		p1 := promptAsync(a, "一")
		ga.started(t, 1)
		if !a.SetProvider("b") || a.Provider().Name != "a" || a.SetProvider("nope") {
			t.Fatal(a.Provider())
		}
		ga.release(0)
		awaitOK(t, p1)
		p2 := promptAsync(a, "二")
		gb.started(t, 1)
		gb.release(0)
		awaitOK(t, p2)
		if a.Provider().Name != "b" {
			t.Fatal(a.Provider())
		}
		eqStrs(t, log.get(), []string{"a:start:一", "a:end:一", "b:start:二", "b:end:二"})
	})

	t.Run("閒置時 setProvider 立刻生效", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("a", "", nil, nil), stubOf("b", "", nil, nil)}})
		if !a.SetProvider("b") || a.Provider().Name != "b" || a.Provider().ContextWindow != 200000 || a.Provider().MaxTokens != 4096 {
			t.Fatal(a.Provider())
		}
	})

	t.Run("一輪丟例外不卡住佇列", func(t *testing.T) {
		var n atomic.Int32
		hold := make(chan struct{})
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "好"}}, nil)},
			TurnTimeout: func(ProviderInfo) time.Duration {
				if n.Add(1) == 1 {
					<-hold // 等 p2 排進來再丟(p1、p2 都排好後 p1 才失敗)
					panic("壞掉")
				}
				return 0
			},
		})
		p1 := promptAsync(a, "一")
		waitQueue(t, a, 1)
		p2 := promptAsync(a, "二")
		waitQueue(t, a, 2)
		close(hold)
		if err := await(t, p1); err == nil || !strings.Contains(err.Error(), "壞掉") {
			t.Fatal(err)
		}
		awaitOK(t, p2)
		eqStrs(t, roles(a.Messages()), []string{"user", "assistant"})
	})

	t.Run("dispose 後 prompt 被拒", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}})
		a.Dispose()
		if err := a.Prompt(context.Background(), "一"); err == nil || err.Error() != "agent 已停用" {
			t.Fatal(err)
		}
	})

	reg := func(tools []entity.ToolDef, mod func(*AgentOptions)) error {
		o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: tools}
		if mod != nil {
			mod(&o)
		}
		_, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
		return err
	}
	wantErr := func(t *testing.T, err error, msg string) {
		t.Helper()
		if err == nil || err.Error() != msg {
			t.Fatalf("got %v, want %q", err, msg)
		}
	}

	t.Run("沒有沙箱時註冊 fs/exec 工具 → 丟錯", func(t *testing.T) {
		for _, e := range []entity.Effects{entity.EffectsExec, entity.EffectsFS} {
			withConsent := func(o *AgentOptions) { o.Consent, o.Audit = allowConsent, &turnRec{} }
			wantErr(t, reg([]entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = e })}, withConsent), "這個平台沒有沙箱，不支援 fs/exec 工具")
		}
	})

	t.Run("schema 沒有 additionalProperties:false → 丟錯", func(t *testing.T) {
		err := reg([]entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Parameters = entity.Schema{"type": "object"} })}, nil)
		wantErr(t, err, "工具 t 的 schema 必須是 additionalProperties:false")
		if !errors.Is(err, entity.ErrSchemaNotClosed) {
			t.Fatal(err)
		}
	})

	t.Run("工具名重複、名稱不合法、policy.tools 有未註冊工具 → 丟錯", func(t *testing.T) {
		wantErr(t, reg([]entity.ToolDef{agentTool(nil), agentTool(nil)}, nil), "工具名重複:t")
		wantErr(t, reg([]entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Name = `a" x="` })}, nil), `工具名不合法:"a\" x=\""`)
		wantErr(t, reg([]entity.ToolDef{agentTool(nil)}, func(o *AgentOptions) { o.Policy.Tools = []string{"t", "u"} }), "policy.tools 含未註冊的工具:u")
		wantErr(t, reg(nil, func(o *AgentOptions) { o.InitialProvider = "nope" }), "找不到 provider:nope")
	})

	t.Run("limits 明寫 undefined → 用預設值,上限不失效", func(t *testing.T) {
		var execs atomic.Int32
		script := make([]stubp.Step, 30)
		for i := range script {
			script[i] = stubp.Step{ToolCall: &stubp.Call{Name: "t"}}
		}
		tool := agentTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				execs.Add(1)
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("", "", script, nil)}, Tools: []entity.ToolDef{tool},
			Policy: PolicyOptions{Limits: LimitsOptions{PerTurn: nil, MaxModelCallsPerTurn: nil, ToolResultBytes: nil}},
		})
		if err := a.Prompt(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if execs.Load() != 20 {
			t.Fatal(execs.Load())
		}
	})

	// 「limits 給 NaN、負數、非整數、Infinity、非數字 → 拒絕建立」見 TestAgentLimitsValidation

	t.Run("hideResult 的工具資料不經數字複核送到 remote(hideResult 丟例外也一樣)", func(t *testing.T) {
		hides := []func(string) (string, bool){
			func(tool string) (string, bool) { return "(持股已隱藏)", tool == "portfolio" },
			func(string) (string, bool) { panic("x") },
		}
		for i, hide := range hides {
			var mu sync.Mutex
			var reqs []LLMRequest
			script := []stubp.Step{{ToolCall: &stubp.Call{Name: "portfolio"}}, {Text: "好"}, {Text: "你的報酬 12.34%"}, {Text: "[]"}}
			local := stubp.New(stubp.Options{Name: "local", Privacy: entity.Local, Script: &script})
			remote := stubp.New(stubp.Options{Name: "remote", Privacy: entity.Remote, Script: &script, OnRequest: func(r LLMRequest) {
				mu.Lock()
				reqs = append(reqs, r)
				mu.Unlock()
			}})
			pf := agentTool(func(d *entity.ToolDef) {
				d.Name = "portfolio"
				d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
					return entity.ToolOutput{Content: "x", Details: map[string]any{"holdings": []any{map[string]any{"name": "SECRETNAME", "shares": 1000}}}}, nil
				}
			})
			a := mustAgent(t, AgentOptions{
				Providers: []LLMProvider{local, remote}, Tools: []entity.ToolDef{pf},
				Masking: &Masking{HideResult: hide}, Verifiers: []Verifier{NumberVerifier(0)},
			})
			if err := a.Prompt(context.Background(), "持股?"); err != nil {
				t.Fatal(err)
			}
			a.SetProvider("remote")
			if err := a.Prompt(context.Background(), "報酬?"); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			if len(reqs) != 2 { // 回答 + 複核
				t.Fatal(i, len(reqs))
			}
			if s := jsonStr(t, reqs); strings.Contains(s, "SECRETNAME") {
				t.Fatal(i, s)
			}
			mu.Unlock()
		}
	})

	t.Run("Anthropic 串流在 tool_use 結束後斷掉 → 下一輪請求的每個 tool_use 都有 tool_result", func(t *testing.T) {
		sse := func(evs ...string) string {
			var b strings.Builder
			for _, e := range evs {
				b.WriteString("data: " + e + "\n\n")
			}
			return b.String()
		}
		type block struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ToolUseID string `json:"tool_use_id"`
		}
		type body struct {
			Messages []struct {
				Role    string  `json:"role"`
				Content []block `json:"content"`
			} `json:"messages"`
		}
		var mu sync.Mutex
		var bodies []body
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var b body
			_ = json.Unmarshal(raw, &b)
			mu.Lock()
			bodies = append(bodies, b)
			first := len(bodies) == 1
			mu.Unlock()
			if first { // 沒有 message_delta(stop_reason):串流提前結束
				_, _ = io.WriteString(w, sse(`{"type":"message_start","message":{"usage":{"input_tokens":1}}}`,
					`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu_1","name":"t"}}`,
					`{"type":"content_block_stop","index":0}`))
				return
			}
			_, _ = io.WriteString(w, sse(`{"type":"message_start","message":{}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`, `{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`))
		}))
		defer srv.Close()
		p, err := providers.CreateProvider(repository.ProviderConfig{Name: "a", API: "anthropic-messages", Model: "m", BaseURL: srv.URL, APIKey: "k"},
			providers.CreateDeps{HTTP: srv.Client()})
		if err != nil {
			t.Fatal(err)
		}
		var execs atomic.Int32
		tool := agentTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				execs.Add(1)
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{p}, Tools: []entity.ToolDef{tool}})
		r := recOf(a)
		if err := a.Prompt(context.Background(), "一"); err != nil {
			t.Fatal(err)
		}
		eqStrs(t, r.ends(), []string{"error"})
		if execs.Load() != 0 { // 沒完成的回應不執行工具
			t.Fatal(execs.Load())
		}
		if err := a.Prompt(context.Background(), "二"); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		msgs := bodies[1].Messages
		var uses []string
		for i, m := range msgs {
			for _, b := range m.Content {
				if b.Type != "tool_use" {
					continue
				}
				uses = append(uses, b.ID)
				if i+1 >= len(msgs) || !slices.ContainsFunc(msgs[i+1].Content, func(x block) bool { return x.Type == "tool_result" && x.ToolUseID == b.ID }) {
					t.Fatal("沒有配對的 tool_result:", b.ID)
				}
			}
		}
		eqStrs(t, uses, []string{"tu_1"})
	})

	t.Run("policy.tools 未填 = 全部工具;填了用子集", func(t *testing.T) {
		u := agentTool(func(d *entity.ToolDef) { d.Name = "u" })
		tools := []entity.ToolDef{agentTool(nil), u}
		eqStrs(t, mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, Tools: tools}).ActiveTools(), []string{"t", "u"})
		eqStrs(t, mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, Tools: tools, Policy: PolicyOptions{Tools: []string{"u"}}}).ActiveTools(), []string{"u"})
		// 非 nil 的空切片 = 不開任何工具(不是「全部」)
		if got := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, Tools: tools, Policy: PolicyOptions{Tools: []string{}}}).ActiveTools(); len(got) != 0 {
			t.Fatal(got)
		}
	})

	t.Run("使用者訊息的 privacy = 送出當下 provider 的 privacy", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{
			stubOf("l", "", []stubp.Step{{Text: "a"}}, nil), stubOf("r", entity.Remote, []stubp.Step{{Text: "b"}}, nil),
		}})
		_ = a.Prompt(context.Background(), "一")
		a.SetProvider("r")
		_ = a.Prompt(context.Background(), "二")
		var got []string
		for _, m := range a.Messages() {
			if m.Role == entity.RoleUser {
				got = append(got, string(m.Privacy))
			}
		}
		eqStrs(t, got, []string{"local", "remote"})
	})

	t.Run("工具透過 ctx.http 連線 → 白名單外的主機被擋", func(t *testing.T) {
		errText := ""
		tool := agentTool(func(d *entity.ToolDef) {
			d.Effects = entity.EffectsNetwork
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				if _, err := tc.HTTP(ctx, "https://evil.example/x", entity.HTTPOptions{}); err != nil {
					errText = err.Error()
				}
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})
		rec := &turnRec{}
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}, nil)},
			Tools:     []entity.ToolDef{tool}, Policy: PolicyOptions{Hosts: []string{"api.example.com"}}, Audit: rec,
		})
		_ = a.Prompt(context.Background(), "一")
		if errText != "blocked host" || !slices.Contains(rec.kinds(), "egress_block") {
			t.Fatal(errText, rec.kinds())
		}
	})

	t.Run("turnTimeoutMs 依 provider 決定", func(t *testing.T) {
		hang := &fakeLLM{privacy: entity.Local, stream: func(ctx context.Context, _ LLMRequest, _ func(LLMEvent) bool) { <-ctx.Done() }}
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{hang},
			TurnTimeout: func(p ProviderInfo) time.Duration {
				if p.Name == "scripted" {
					return 20 * time.Millisecond
				}
				return 0
			},
		})
		r := recOf(a)
		_ = a.Prompt(context.Background(), "一")
		eqStrs(t, r.ends(), []string{"timeout"})
	})

	t.Run("remote → local 切換後,先前 local 輪的數字送 remote 時被遮", func(t *testing.T) {
		var mu sync.Mutex
		var last LLMRequest
		remote := stubOf("r", entity.Remote, []stubp.Step{{Text: "嗨"}, {Text: "好"}}, func(r LLMRequest) { mu.Lock(); last = r; mu.Unlock() })
		local := stubOf("l", entity.Local, []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "價格 512.5 元"}}, nil)
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{remote, local}, Tools: []entity.ToolDef{agentTool(nil)},
			Masking: &Masking{Collect: func(_ string, details any) ([]float64, error) { return entity.CollectNumbers(details), nil }},
		})
		_ = a.Prompt(context.Background(), "你好")
		a.SetProvider("l")
		_ = a.Prompt(context.Background(), "查價")
		ms := a.Messages()
		if s := jsonStr(t, ms[len(ms)-1].Content); !strings.Contains(s, "512.5") {
			t.Fatal(s)
		}
		a.SetProvider("r")
		_ = a.Prompt(context.Background(), "再說一次")
		mu.Lock()
		sent := jsonStr(t, last.Messages)
		mu.Unlock()
		if strings.Contains(sent, "512.5") || !strings.Contains(sent, entity.MASK) {
			t.Fatal(sent)
		}
	})
}

// roundTrip 記錄經過的請求;回 200。
type recTransport struct {
	mu    sync.Mutex
	hosts []string
}

func (r *recTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.hosts = append(r.hosts, req.URL.Host)
	r.mu.Unlock()
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
}

// 注入 Transport 後白名單照樣生效:白名單外的主機根本不會到 Transport;白名單內的走注入的 Transport。
func TestAgentEgressWithInjectedTransport(t *testing.T) {
	tr := &recTransport{}
	results := map[string]string{}
	tool := agentTool(func(d *entity.ToolDef) {
		d.Effects = entity.EffectsNetwork
		d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			for _, u := range []string{"https://evil.example/x", "https://api.example.com/ok", "http://api.example.com/plain"} {
				res, err := tc.HTTP(ctx, u, entity.HTTPOptions{})
				if err != nil {
					results[u] = err.Error()
				} else {
					results[u] = res.Body
				}
			}
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	rec := &turnRec{}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}, nil)},
		System:    sys, Tools: []entity.ToolDef{tool}, Policy: PolicyOptions{Hosts: []string{"api.example.com"}}, Audit: rec,
	}, func(hosts []string, _ map[string]map[string]string, audit entity.AuditSink) entity.HTTPClient {
		return repository.NewHTTPClient(repository.HTTPClientOptions{Hosts: hosts, HTTP: &http.Client{Transport: tr}, Audit: audit})
	}, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if results["https://evil.example/x"] != "blocked host" || results["http://api.example.com/plain"] != "blocked host" || results["https://api.example.com/ok"] != "ok" {
		t.Fatal(results)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	eqStrs(t, tr.hosts, []string{"api.example.com"})
	n := 0
	for _, k := range rec.kinds() {
		if k == "egress_block" {
			n++
		}
	}
	if n != 2 {
		t.Fatal(rec.kinds())
	}
}

// quickLLM:稍等一下就回一句文字;ctx 結束就收。
type quickLLM struct{ name string }

func (c *quickLLM) Name() string            { return c.name }
func (c *quickLLM) Model() string           { return c.name }
func (c *quickLLM) Privacy() entity.Privacy { return entity.Local }
func (c *quickLLM) ContextWindow() int      { return 1000 }
func (c *quickLLM) MaxTokens() int          { return 4096 }
func (c *quickLLM) Stream(ctx context.Context, _ LLMRequest) iter.Seq[LLMEvent] {
	return func(yield func(LLMEvent) bool) {
		select {
		case <-time.After(200 * time.Microsecond):
		case <-ctx.Done():
			return
		}
		yield(LLMEvent{Type: LLMEventDone, Message: &entity.Message{
			Role: entity.RoleAssistant, Content: []entity.Part{textPart("回")}, Privacy: entity.Local, Ts: 1, Provider: c.name, StopReason: "stop",
		}})
	}
}

// Review Focus 3:輪中再 Prompt → 依呼叫順序排隊(FIFO),任何時刻只有一輪;併發呼叫其他方法 -race 乾淨。
func TestAgentConcurrentSendQueues(t *testing.T) {
	t.Run("排隊中的輪依呼叫順序執行", func(t *testing.T) {
		log := &glog{}
		g := gated("a", log)
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}})
		chs := []<-chan error{promptAsync(a, "0")}
		g.started(t, 1)
		for i := 1; i < 6; i++ {
			chs = append(chs, promptAsync(a, fmt.Sprint(i)))
			waitQueue(t, a, i+1)
		}
		for i := range chs {
			g.started(t, i+1)
			g.release(i)
			awaitOK(t, chs[i])
		}
		var want []string
		for i := range 6 {
			want = append(want, fmt.Sprintf("a:start:%d", i), fmt.Sprintf("a:end:%d", i))
		}
		eqStrs(t, log.get(), want)
	})

	t.Run("多個 goroutine 同時 Prompt、SetProvider、Abort、讀狀態", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{&quickLLM{"a"}, &quickLLM{"b"}}})
		r := recOf(a)
		var wg sync.WaitGroup
		var errs atomic.Int32
		for g := range 8 {
			wg.Go(func() {
				for i := range 5 {
					if a.Prompt(context.Background(), fmt.Sprintf("%d-%d", g, i)) != nil {
						errs.Add(1)
					}
				}
			})
		}
		stop := make(chan struct{})
		var side sync.WaitGroup
		side.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				a.SetProvider([]string{"a", "b"}[i%2])
				_ = a.Provider()
				_ = a.Messages()
				_ = a.Budget()
				_ = a.ActiveTools()
				if i%7 == 0 {
					a.Abort()
				}
				time.Sleep(50 * time.Microsecond)
			}
		})
		wg.Wait()
		close(stop)
		side.Wait()
		if errs.Load() != 0 {
			t.Fatal(errs.Load())
		}
		// 任何時刻只有一輪:turn_start、turn_end 嚴格交錯(事件在 turn 自己的 goroutine 同步送出)。
		// 不量 stream 的同時數:被中止的輪,它放棄的 stream goroutine 可能晚一點才結束。
		var seq []string
		for _, e := range r.evs() {
			if e.Type == "turn_start" || e.Type == "turn_end" {
				seq = append(seq, e.Type)
			}
		}
		if len(seq) != 80 {
			t.Fatal(len(seq))
		}
		for i, s := range seq {
			if want := []string{"turn_start", "turn_end"}[i%2]; s != want {
				t.Fatal(i, seq)
			}
		}
		// 每輪的使用者訊息都在紀錄裡,且只出現一次
		users := map[string]int{}
		for _, m := range a.Messages() {
			if m.Role == entity.RoleUser {
				users[m.Content[0].Text]++
			}
		}
		if len(users) != 40 {
			t.Fatal(len(users))
		}
		for k, n := range users {
			if n != 1 {
				t.Fatal(k, n)
			}
		}
	})
}

// Review Focus 3:輪中切換,這輪仍用舊的、Provider() 也回舊的;切換排在它之前已排隊的輪之後(佇列語意)。
func TestAgentSetProviderMidTurnQueued(t *testing.T) {
	log := &glog{}
	ga, gb := gated("a", log), gated("b", log)
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{ga, gb}})
	p1 := promptAsync(a, "一")
	ga.started(t, 1)
	p2 := promptAsync(a, "二") // 切換之前已排隊:仍用 a
	waitQueue(t, a, 2)
	if !a.SetProvider("b") {
		t.Fatal("SetProvider")
	}
	p3 := promptAsync(a, "三") // 切換之後才排隊:用 b
	waitQueue(t, a, 4)
	if p := a.Provider(); p.Name != "a" || p.Privacy != entity.Local {
		t.Fatal(p)
	}
	ga.release(0)
	awaitOK(t, p1)
	ga.started(t, 2)
	if a.Provider().Name != "a" {
		t.Fatal(a.Provider())
	}
	ga.release(1)
	awaitOK(t, p2)
	// 切換在 p2 返回之前就套用
	if a.Provider().Name != "b" {
		t.Fatal(a.Provider())
	}
	gb.started(t, 1)
	gb.release(0)
	awaitOK(t, p3)
	eqStrs(t, log.get(), []string{"a:start:一", "a:end:一", "a:start:二", "a:end:二", "b:start:三", "b:end:三"})
	var provs []string
	for _, m := range a.Messages() {
		if m.Role == entity.RoleAssistant {
			provs = append(provs, m.Provider)
		}
	}
	eqStrs(t, provs, []string{"a", "a", "b"})
}

// limits 不合法 → 拒絕建立。Go 的 int 擋掉 NaN、小數、Infinity、字串、null,
// 剩下負數與超過 2^53-1(Number.isSafeInteger 的上限)。
func TestAgentLimitsValidation(t *testing.T) {
	mk := func(l LimitsOptions) error {
		_, err := NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{agentTool(nil)}, Policy: PolicyOptions{Limits: l}}, newClient, newFS, newWrite, InProcessRunnerFactory)
		return err
	}
	for _, bad := range []int{-1, -1 << 40, 1 << 53} {
		fields := map[string]LimitsOptions{
			"perTurn": {PerTurn: ip(bad)}, "perSession": {PerSession: ip(bad)}, "turnTimeoutMs": {TurnTimeoutMs: ip(bad)},
			"maxOutputTokens": {MaxOutputTokens: ip(bad)}, "toolResultBytes": {ToolResultBytes: ip(bad)},
			"maxModelCallsPerTurn": {MaxModelCallsPerTurn: ip(bad)}, "perToolPerTurn.t": {PerTool: map[string]int{"t": bad}},
			"toolTimeoutMs": {ToolTimeoutMs: ip(bad)}, "hostCallsPerTool": {HostCallsPerTool: ip(bad)},
			"toolMemoryMB": {ToolMemoryMB: ip(bad)}, "toolProcesses": {ToolProcesses: ip(bad)},
		}
		for k, l := range fields {
			err := mk(l)
			if want := fmt.Sprintf("policy.limits.%s 必須是非負整數:%d", k, bad); err == nil || err.Error() != want {
				t.Fatalf("%s=%d:%v", k, bad, err)
			}
		}
	}
	if err := mk(LimitsOptions{PerTurn: ip(0), PerTool: map[string]int{"t": 3}}); err != nil {
		t.Fatal(err)
	}
	// 最大的合法值也能建,逾時不溢位(飽和)
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "好"}}, nil)}, Policy: PolicyOptions{Limits: LimitsOptions{TurnTimeoutMs: ip(1<<53 - 1)}}})
	r := recOf(a)
	_ = a.Prompt(context.Background(), "一")
	eqStrs(t, r.ends(), []string{"done"})
	if d := MsDuration(1<<53 - 1); d != math.MaxInt64 {
		t.Fatal(d)
	}
	if d := MsDuration(300_000); d != 5*time.Minute {
		t.Fatal(d)
	}
	// PerTurn 0 生效:不准呼叫工具
	a = mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}, nil)},
		Tools:     []entity.ToolDef{agentTool(nil)}, Policy: PolicyOptions{Limits: LimitsOptions{PerTurn: ip(0)}},
	})
	r = recOf(a)
	_ = a.Prompt(context.Background(), "一")
	eqStrs(t, r.ends(), []string{"cap"})
}

// 建立時的其他檢查(含 providers 名稱重複)。
func TestAgentRegistrationChecks(t *testing.T) {
	base := func() AgentOptions {
		return AgentOptions{Providers: []LLMProvider{stubOf("a", "", nil, nil)}, System: sys}
	}
	cases := map[string]struct {
		mod  func(*AgentOptions)
		want string
	}{
		"auditFailure 打錯字": {func(o *AgentOptions) { o.Policy.AuditFailure = "Halt" }, `policy.auditFailure 只能是 "halt" 或 "warn"(或不填):"Halt"`},
		"leakAllow 太短":     {func(o *AgentOptions) { o.LeakAllow = []string{"ok"} }, "leakAllow[0] 太短:正規化後只有 2 字,至少要 20 字(空字串或短句會讓外洩偵測失效)"},
		"leakAllow 空字串":    {func(o *AgentOptions) { o.LeakAllow = []string{""} }, "leakAllow[0] 太短:正規化後只有 0 字,至少要 20 字(空字串或短句會讓外洩偵測失效)"},
		"provider 名稱重複":    {func(o *AgentOptions) { o.Providers = append(o.Providers, stubOf("a", "", nil, nil)) }, "provider 名稱重複:a"},
		"provider 是 nil":   {func(o *AgentOptions) { o.Providers = append(o.Providers, nil) }, "providers[1] 是 nil"},
		"沒有 provider":      {func(o *AgentOptions) { o.Providers = nil }, "至少要有一個 provider"},
		"system 是 nil":     {func(o *AgentOptions) { o.System = nil }, "system 必填"},
		"effects 無法辨識": {func(o *AgentOptions) {
			o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = "" })}
		}, "工具 t 的 effects 無法辨識"},
		"schema 根層不是 object": {func(o *AgentOptions) {
			o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Parameters = entity.Schema{"additionalProperties": false} })}
		}, "工具 t 的 schema 根層必須是 type:object"},
		"工具名太長": {func(o *AgentOptions) {
			o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Name = strings.Repeat("a", 65) })}
		}, `工具名不合法:"` + strings.Repeat("a", 65) + `"`},
	}
	for name, c := range cases {
		o := base()
		c.mod(&o)
		if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || err.Error() != c.want {
			t.Errorf("%s:%v", name, err)
		}
	}
	for _, ok := range []string{"", "halt", "warn"} {
		o := base()
		o.Policy.AuditFailure = ok
		if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err != nil {
			t.Fatal(ok, err)
		}
	}
	// fs-read 可以註冊(不要求 ReadDirs);沒有沙箱的 runner 拒絕 fs、exec
	o := base()
	o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = entity.EffectsFSRead })}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err != nil {
		t.Fatal(err)
	}
	o.Consent, o.Audit = allowConsent, &turnRec{}
	for _, e := range []entity.Effects{entity.EffectsFS, entity.EffectsExec} {
		o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = e })}
		if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || err.Error() != "這個平台沒有沙箱，不支援 fs/exec 工具" {
			t.Fatal(e, err)
		}
	}
}

// carried note 4:還原的額度壞掉 = 用完,絕不從 0 開始。
func TestAgentRestoreBudget(t *testing.T) {
	run := func(restore *entity.BudgetState) (string, entity.BudgetState) {
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}, nil)},
			Tools:     []entity.ToolDef{agentTool(nil)}, Restore: restore,
		})
		r := recOf(a)
		_ = a.Prompt(context.Background(), "一")
		var blocked string
		for _, e := range r.evs() {
			if e.Type == "tool_blocked" {
				blocked = e.Reason
			}
		}
		return blocked, a.Budget()
	}
	var fromBadJSON entity.BudgetState
	_ = json.Unmarshal([]byte(`{"session":-1,"turn":{}}`), &fromBadJSON)
	var fromBrokenJSON entity.BudgetState
	_ = json.Unmarshal([]byte(`{"session":`), &fromBrokenJSON) // 語法錯:保持零值
	for name, st := range map[string]*entity.BudgetState{"零值": {}, "壞值": &fromBadJSON, "語法錯": &fromBrokenJSON} {
		blocked, b := run(st)
		if blocked != "本次對話工具呼叫已達上限(200 次),請重啟" || !b.Exhausted {
			t.Fatal(name, blocked, b)
		}
	}
	var good entity.BudgetState
	if err := json.Unmarshal([]byte(`{"session":7,"turn":{}}`), &good); err != nil {
		t.Fatal(err)
	}
	blocked, b := run(&good)
	if blocked != "" || b.Session != 8 || b.Exhausted {
		t.Fatal(blocked, b)
	}
	blocked, b = run(nil)
	if blocked != "" || b.Session != 1 {
		t.Fatal(blocked, b)
	}
}

// Messages 回深複本:改了不影響 agent。
func TestAgentMessagesIsCopy(t *testing.T) {
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{}}}, {Text: "完"}}, nil)}, Tools: []entity.ToolDef{agentTool(nil)}})
	_ = a.Prompt(context.Background(), "一")
	ms := a.Messages()
	ms[0].Content[0].Text = "改掉"
	ms[1].Content[0].Args["x"] = 1
	again := a.Messages()
	if again[0].Content[0].Text != "一" || len(again[1].Content[0].Args) != 0 {
		t.Fatal(again)
	}
}

// 裁決 G21:排隊中的 Prompt 在 ctx 取消或 Dispose 時離開佇列,不跑;listener 同步呼叫 Prompt 放得開。
func TestAgentQueuedPromptExits(t *testing.T) {
	t.Run("排隊中 ctx 取消 → 馬上回 ctx.Err()、不跑,後面排的切換照樣生效", func(t *testing.T) {
		ga, gb := gated("a", &glog{}), gated("b", &glog{})
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{ga, gb}})
		p1 := promptAsync(a, "一")
		ga.started(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		p2 := make(chan error, 1)
		go func() { p2 <- a.Prompt(ctx, "二") }()
		waitQueue(t, a, 2)
		a.SetProvider("b")
		waitQueue(t, a, 3)
		cancel()
		if err := await(t, p2); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		waitQueue(t, a, 2) // 執行中的輪 + 切換
		ga.release(0)
		awaitOK(t, p1)
		if a.Provider().Name != "b" {
			t.Fatal(a.Provider())
		}
		for _, m := range a.Messages() {
			if m.Role == entity.RoleUser && m.Content[0].Text == "二" {
				t.Fatal("被取消的排隊 Prompt 不該跑")
			}
		}
		eqStrs(t, roles(a.Messages()), []string{"user", "assistant"})
	})

	t.Run("Dispose 放掉排隊中的 Prompt", func(t *testing.T) {
		g := gated("a", &glog{})
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}})
		r := recOf(a)
		p1 := promptAsync(a, "一")
		g.started(t, 1)
		p2, p3 := promptAsync(a, "二"), promptAsync(a, "三")
		waitQueue(t, a, 3)
		a.Dispose()
		a.Dispose() // 可重複呼叫
		for _, ch := range []<-chan error{p2, p3} {
			if err := await(t, ch); err == nil || err.Error() != "agent 已停用" {
				t.Fatal(err)
			}
		}
		awaitOK(t, p1)
		waitQueue(t, a, 0)
		eqStrs(t, r.ends(), []string{"aborted"})
	})

	t.Run("listener 用 go a.Prompt 接著問", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "一好"}, {Text: "二好"}}, nil)}})
		var once sync.Once
		follow := make(chan error, 1)
		a.On(func(e Event) {
			if e.Type == "turn_end" {
				once.Do(func() { go func() { follow <- a.Prompt(context.Background(), "續") }() })
			}
		})
		if err := a.Prompt(context.Background(), "一"); err != nil {
			t.Fatal(err)
		}
		awaitOK(t, follow)
		ms := a.Messages()
		eqStrs(t, roles(ms), []string{"user", "assistant", "user", "assistant"})
		if ms[2].Content[0].Text != "續" {
			t.Fatal(ms[2])
		}
	})

	// 同步呼叫是誤用(godoc、README 寫明);這裡確認它不會永遠卡死:Dispose 或那個 Prompt 的 ctx 放得開。
	t.Run("listener 同步呼叫 Prompt → 另一個 goroutine Dispose 放得開", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "好"}}, nil)}})
		var once sync.Once
		nested := make(chan error, 1)
		a.On(func(e Event) {
			if e.Type == "turn_end" {
				once.Do(func() { nested <- a.Prompt(context.Background(), "巢狀") })
			}
		})
		p1 := promptAsync(a, "一")
		waitQueue(t, a, 2) // 巢狀的排在自己這輪後面
		a.Dispose()
		awaitOK(t, p1)
		if err := await(t, nested); err == nil || err.Error() != "agent 已停用" {
			t.Fatal(err)
		}
	})

	t.Run("listener 同步呼叫 Prompt → 它自己的 ctx 逾時放得開", func(t *testing.T) {
		a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "好"}}, nil)}})
		var once sync.Once
		nested := make(chan error, 1)
		a.On(func(e Event) {
			if e.Type == "turn_end" {
				once.Do(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
					defer cancel()
					nested <- a.Prompt(ctx, "巢狀")
				})
			}
		})
		awaitOK(t, promptAsync(a, "一"))
		if err := await(t, nested); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		awaitOK(t, promptAsync(a, "二")) // 之後照常可用
	})
}

// 註冊時深複製 ToolDef.Parameters 與 AuditArgs:之後改呼叫端的 map / 切片改不到驗證與稽核。
func TestAgentToolDefCopied(t *testing.T) {
	props := map[string]any{"q": map[string]any{"type": "string"}}
	auditArgs := []string{"q"}
	var execs atomic.Int32
	tool := agentTool(func(d *entity.ToolDef) {
		d.Parameters = entity.Schema{"type": "object", "additionalProperties": false, "properties": props}
		d.AuditArgs = auditArgs
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			execs.Add(1)
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	rec := &turnRec{}
	script := []stubp.Step{
		{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"q": "x", "extra": "y"}}},
		{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"q": "x"}}},
		{Text: "完"},
	}
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", script, nil)}, Tools: []entity.ToolDef{tool}, Audit: rec})
	props["extra"] = map[string]any{"type": "string"} // 註冊後放寬
	auditArgs[0] = "extra"
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 1 { // 帶 extra 的那次仍被 schema 擋
		t.Fatal(execs.Load())
	}
	ev := rec.audit("tool")
	if ev == nil || ev.Args["q"] != "x" || ev.Args["extra"] != nil {
		t.Fatal(ev)
	}
}

// 工廠是 nil 時回錯,不可退化成沒有白名單的 client。
func TestNewAgentNilClientFactory(t *testing.T) {
	_, err := NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}, nil, newFS, newWrite, InProcessRunnerFactory)
	if err == nil || err.Error() != "缺少 HTTP client 工廠" {
		t.Fatal(err)
	}
	_, err = NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}, newClient, nil, newWrite, InProcessRunnerFactory)
	if err == nil || err.Error() != "缺少檔案 reader 工廠" {
		t.Fatal(err)
	}
}

// fsDir:允許讀的資料夾,內含 a.log。路徑不解 symlink(macOS TempDir 在 /var)。
func fsDir(t *testing.T) (dir, file string) {
	t.Helper()
	dir = t.TempDir()
	file = filepath.Join(dir, "a.log")
	if err := os.WriteFile(file, []byte("log 內容"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

func TestAgentReadDirsValidation(t *testing.T) {
	dir, _ := fsDir(t)
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}
	for _, bad := range [][]string{{"rel"}, {dir + "/"}, {"/"}, {filepath.Join(dir, "nope")}, {filepath.Join(dir, "a.log")}} {
		o.Policy.ReadDirs = bad
		if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || !strings.HasPrefix(err.Error(), "policy.readDirs:") {
			t.Errorf("%v:%v", bad, err)
		}
	}
	o.Policy.ReadDirs = []string{dir}
	a, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	a.Dispose()
}

// 同一個 agent:fs-read 工具讀得到,其他工具拿到的 tc.FS 一律回錯(不是 nil);tc.HTTP 只有 network 工具會走到出口檢查。
func TestToolFSGatedByEffects(t *testing.T) {
	dir, file := fsDir(t)
	got := map[string]string{}
	var mu sync.Mutex
	mk := func(name string, e entity.Effects) entity.ToolDef {
		return agentTool(func(d *entity.ToolDef) {
			d.Name, d.Effects = name, e
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				s, err := tc.FS(ctx, file)
				// 工具自己塞假的 caller:稽核仍要記真正的工具與 agent
				forged := entity.WithCaller(ctx, "fake-agent", "fake-tool", 99)
				_, _ = tc.FS(forged, filepath.Join(dir, "..", "x"))
				_, _ = tc.HTTP(forged, "https://evil.example/x", entity.HTTPOptions{})
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					got[name] = "err:" + err.Error()
				} else {
					got[name] = s
				}
				return entity.ToolOutput{Content: "ok"}, nil
			}
		})
	}
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "reader"}}, {ToolCall: &stubp.Call{Name: "plain"}}, {ToolCall: &stubp.Call{Name: "net"}}, {Text: "完"}}
	rec := &turnRec{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", script, nil)},
		Tools:     []entity.ToolDef{mk("reader", entity.EffectsFSRead), mk("plain", entity.EffectsNone), mk("net", entity.EffectsNetwork)},
		Policy:    PolicyOptions{ReadDirs: []string{dir}},
		Audit:     rec,
	})
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if got["reader"] != "log 內容" || got["plain"] != "err:工具未宣告 EffectsFSRead" || got["net"] != got["plain"] {
		t.Fatal(got)
	}
	// fs_block 只有 reader 會寫(其他拿到 deniedFS);egress_block 只有 net 會寫(其他拿到 deniedHTTP)
	want := map[string]int{"fs_block/reader": 1, "egress_block/net": 1}
	gotN := map[string]int{}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, e := range rec.audits {
		if e.Kind == "fs_block" || e.Kind == "egress_block" {
			if e.Agent != "main" {
				t.Fatalf("Agent 應由框架填入:%+v", e)
			}
			gotN[e.Kind+"/"+e.Tool]++
		}
	}
	if !maps.Equal(gotN, want) {
		t.Fatal(gotN, rec.audits)
	}
}

type failAudit struct{}

func (failAudit) Write(entity.AuditEvent) bool { return false }

// AuditFailure 不填:fs-read 工具預設 halt,稽核寫不進去就不執行。
func TestFSReadAuditDefaultHalt(t *testing.T) {
	dir, _ := fsDir(t)
	var execs atomic.Int32
	tool := agentTool(func(d *entity.ToolDef) {
		d.Effects = entity.EffectsFSRead
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			execs.Add(1)
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", script, nil)}, Tools: []entity.ToolDef{tool},
		Policy: PolicyOptions{ReadDirs: []string{dir}}, Audit: failAudit{},
	})
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 0 {
		t.Fatal("稽核失敗時 fs-read 工具不應執行")
	}
}

// 工具留著 tc.FS,agent Dispose 之後才呼叫:回錯,不 panic。
func TestFSAfterDispose(t *testing.T) {
	dir, file := fsDir(t)
	var kept entity.FSReader
	tool := agentTool(func(d *entity.ToolDef) {
		d.Effects = entity.EffectsFSRead
		d.Execute = func(_ context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			kept = tc.FS
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", script, nil)}, Tools: []entity.ToolDef{tool},
		Policy: PolicyOptions{ReadDirs: []string{dir}},
	})
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if s, err := kept(context.Background(), file); err != nil || s != "log 內容" {
		t.Fatal(s, err)
	}
	a.Dispose()
	a.Dispose() // 重複 Dispose 不重複關
	if s, err := kept(context.Background(), file); err == nil || s != "" {
		t.Fatal(s, err)
	}
}

func allowConsent(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
	return entity.ConsentAnswer{OK: true, By: "u1"}, nil
}

// 需要同意(fs-write 工具或 Confirm 有設)而 Consent 是 nil:New 回錯。
func TestNewFSWriteNeedsConsent(t *testing.T) {
	base := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Audit: &turnRec{}}
	o := base
	o.Tools = []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = entity.EffectsFSWrite })}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil {
		t.Fatal("fs-write 工具沒有 Consent 應回錯")
	}
	o = base
	o.Tools = []entity.ToolDef{agentTool(nil)}
	o.Policy.Confirm = func(string, map[string]any) bool { return true }
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil {
		t.Fatal("Confirm 有設而沒有 Consent 應回錯")
	}
	o.Consent = allowConsent
	a, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	a.Dispose()
}

// 需要同意而 Audit 是 nil:New 回錯(NullAudit 永遠回成功,同意就沒有紀錄)。
func TestNewConsentNeedsAudit(t *testing.T) {
	o := AgentOptions{
		Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Consent: allowConsent,
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = entity.EffectsFSWrite })},
	}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil {
		t.Fatal("需要同意而 Audit 是 nil 應回錯")
	}
	o.Audit = &turnRec{}
	a, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	a.Dispose()
}

func TestNewConsentTimeoutLimit(t *testing.T) {
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}
	neg, zero := -1, 0
	o.Policy.Limits.ConsentTimeoutMs = &neg
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || !strings.Contains(err.Error(), "consentTimeoutMs") {
		t.Fatalf("負數應回錯,收到 %v", err)
	}
	o.Policy.Limits.ConsentTimeoutMs = &zero
	a, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	a.Dispose()
}

func TestNewBadWriteDirs(t *testing.T) {
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}
	o.Policy.WriteDirs = []string{"rel"}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || !strings.HasPrefix(err.Error(), "policy.writeDirs:") {
		t.Fatalf("相對路徑應回 policy.writeDirs 錯誤,收到 %v", err)
	}
	o.Policy.WriteDirs = nil
	if _, err := NewAgent(o, newClient, newFS, nil, InProcessRunnerFactory); err == nil {
		t.Fatal("newWrite 是 nil 應回錯")
	}
}

// newRunner 是 nil → 回錯,不悄悄退回某個預設跑法。
func TestNewAgentNeedsRunner(t *testing.T) {
	_, err := NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys}, newClient, newFS, newWrite, nil)
	if err == nil || err.Error() != "缺少工具 runner 工廠" {
		t.Fatal(err)
	}
}

// NoSandboxRunnerFactory 寫恰好一筆 sandbox_unavailable;InProcessRunnerFactory 不寫。exec 非空兩者都回錯。
func TestNoSandboxRunnerFactoryAudits(t *testing.T) {
	rec := &turnRec{}
	r, err := NoSandboxRunnerFactory(nil, rec)
	if err != nil || r == nil || r.Sandboxed() || len(rec.audits) != 1 || !reflect.DeepEqual(rec.audits[0], entity.AuditEvent{Kind: "sandbox_unavailable"}) {
		t.Fatal(err, rec.audits)
	}
	rec = &turnRec{}
	if r, err := InProcessRunnerFactory(nil, rec); err != nil || r == nil || len(rec.audits) != 0 {
		t.Fatal(err, rec.audits)
	}
	for _, f := range []func([]string, entity.AuditSink) (ToolRunner, error){InProcessRunnerFactory, NoSandboxRunnerFactory} {
		if _, err := f([]string{"/bin/sh"}, &turnRec{}); err == nil || err.Error() != "policy.exec: 這個平台沒有沙箱" {
			t.Fatal(err)
		}
	}
	// 稽核 panic 不影響結果
	if _, err := NoSandboxRunnerFactory(nil, panicAudit{}); err != nil {
		t.Fatal(err)
	}
	// 經 NewAgent:有工具才建 runner、才寫
	for _, tools := range [][]entity.ToolDef{nil, {agentTool(nil)}} {
		rec := &turnRec{}
		if _, err := NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: tools, Audit: rec}, newClient, newFS, newWrite, NoSandboxRunnerFactory); err != nil {
			t.Fatal(err)
		}
		if n := len(rec.audits); n != len(tools) {
			t.Fatalf("工具 %d 個,稽核 %v", len(tools), rec.audits)
		}
	}
}

type panicAudit struct{}

func (panicAudit) Write(entity.AuditEvent) bool { panic("disk") }

// PolicyOptions.Exec 經 newRunner 的 exec 參數交給 runner,是複本;runner 回錯 NewAgent 照樣回錯。Tools 為空時不建 runner。
func TestPolicyExecCopied(t *testing.T) {
	exec := []string{"/bin/sh"}
	var got []string
	var gotAudit entity.AuditSink
	f := func(e []string, a entity.AuditSink) (ToolRunner, error) {
		got, gotAudit = e, a
		return InProcessRunner(), nil
	}
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{agentTool(nil)}, Policy: PolicyOptions{Exec: exec}}
	if _, err := NewAgent(o, newClient, newFS, newWrite, f); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, exec) || gotAudit == nil {
		t.Fatal(got, gotAudit)
	}
	got[0] = "/改"
	if exec[0] != "/bin/sh" {
		t.Fatal("exec 要是複本")
	}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || err.Error() != "policy.exec: 這個平台沒有沙箱" {
		t.Fatal(err)
	}
	o.Tools = nil
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err != nil {
		t.Fatal(err)
	}
}

// 工廠建的 runner 真的被這輪的工具呼叫用到(AgentOptions → TurnDeps → ToolExecDeps)。
type countRunner struct{ n atomic.Int32 }

func (c *countRunner) Run(ctx context.Context, r ToolRun) RunResult {
	c.n.Add(1)
	return InProcessRunner().Run(ctx, r)
}
func (*countRunner) Sandboxed() bool { return false }

func TestAgentUsesRunnerFactory(t *testing.T) {
	cr := &countRunner{}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}, nil)},
		System:    sys, Tools: []entity.ToolDef{agentTool(nil)},
	}, newClient, newFS, newWrite, func([]string, entity.AuditSink) (ToolRunner, error) { return cr, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if cr.n.Load() != 1 {
		t.Fatal(cr.n.Load())
	}
}

// 有工具時工廠回 (nil, nil) → NewAgent 回錯,不悄悄退回同一個 process 跑。沒有工具時不建 runner,不受影響。
func TestNewAgentNilRunner(t *testing.T) {
	f := func([]string, entity.AuditSink) (ToolRunner, error) { return nil, nil }
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{agentTool(nil)}}
	if _, err := NewAgent(o, newClient, newFS, newWrite, f); err == nil || err.Error() != "工具 runner 工廠沒有回傳 runner" {
		t.Fatal(err)
	}
	o.Tools = nil
	if _, err := NewAgent(o, newClient, newFS, newWrite, f); err != nil {
		t.Fatal(err)
	}
}

// sandboxedRunner 回報 Sandboxed() 為 true(假裝在沙箱裡),實際照同一個 process 跑並計次。
type sandboxedRunner struct{ countRunner }

func (*sandboxedRunner) Sandboxed() bool { return true }

func (s *sandboxedRunner) factory([]string, entity.AuditSink) (ToolRunner, error) { return s, nil }

func fsExecTools() []entity.ToolDef {
	return []entity.ToolDef{
		agentTool(func(d *entity.ToolDef) { d.Name, d.Effects = "fs_t", entity.EffectsFS }),
		agentTool(func(d *entity.ToolDef) { d.Name, d.Effects = "exec_t", entity.EffectsExec }),
	}
}

// 沒有沙箱(InProcessRunnerFactory,Sandboxed false)時 fs/exec 被拒;consent、audit 必填的錯誤先於平台拒絕。
func TestFSExecRejectedWithoutSandbox(t *testing.T) {
	for _, tool := range fsExecTools() {
		o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{tool}}
		for _, c := range []struct {
			mod  func(*AgentOptions)
			want string
		}{
			{func(*AgentOptions) {}, "有 fs-write、fs、exec 工具或 policy.confirm 時,consent 必填"},
			{func(o *AgentOptions) { o.Consent = allowConsent }, "有 fs-write、fs、exec 工具或 policy.confirm 時,audit 必填(同意要留紀錄)"},
			{func(o *AgentOptions) { o.Audit = &turnRec{} }, "這個平台沒有沙箱，不支援 fs/exec 工具"},
		} {
			c.mod(&o)
			if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || err.Error() != c.want {
				t.Fatalf("%s:got %v, want %q", tool.Name, err, c.want)
			}
		}
		// 沙箱 runner 可以
		r := &sandboxedRunner{}
		a, err := NewAgent(o, newClient, newFS, newWrite, r.factory)
		if err != nil {
			t.Fatal(tool.Name, err)
		}
		a.Dispose()
	}
	// fs-write 的訊息也改了(同一條規則)
	o := AgentOptions{
		Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys,
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) { d.Effects = entity.EffectsFSWrite })},
	}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil || err.Error() != "有 fs-write、fs、exec 工具或 policy.confirm 時,consent 必填" {
		t.Fatal(err)
	}
}

// fs/exec 工具每次呼叫都問;拒絕時 runner 不會被呼叫。
func TestFSExecConsentEveryCall(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	answers := []bool{true, false, true, false}
	consent := func(_ context.Context, req entity.ConsentRequest) (entity.ConsentAnswer, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req.Tool+"/"+string(req.Effects))
		return entity.ConsentAnswer{OK: answers[len(asked)-1], By: "u1"}, nil
	}
	call := func(n string) stubp.Step { return stubp.Step{ToolCall: &stubp.Call{Name: n}} }
	r, rec := &sandboxedRunner{}, &turnRec{}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{call("fs_t"), call("fs_t"), call("exec_t"), call("exec_t"), {Text: "完"}}, nil)},
		System:    sys, Tools: fsExecTools(), Consent: consent, Audit: rec,
	}, newClient, newFS, newWrite, r.factory)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	eqStrs(t, asked, []string{"fs_t/fs", "fs_t/fs", "exec_t/exec", "exec_t/exec"})
	if n := r.n.Load(); n != 2 {
		t.Fatalf("runner 被呼叫 %d 次,應是 2(拒絕的不跑)", n)
	}
	eqStrs(t, rec.kinds(), []string{"consent_granted", "tool", "consent_denied", "consent_granted", "tool", "consent_denied"})
}

// fs 工具 tc.FS、tc.Write 都能用;exec 工具兩個都回錯。
func TestFSToolGetsReadAndWrite(t *testing.T) {
	rd, wd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(rd, "in.txt"), []byte("讀到了"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{} // 工具名 → {讀的結果或錯誤, 寫的錯誤}
	var mu sync.Mutex
	tools := fsExecTools()
	for i := range tools {
		n := tools[i].Name
		tools[i].Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			read, err := tc.FS(ctx, filepath.Join(rd, "in.txt"))
			if err != nil {
				read = "錯:" + err.Error()
			}
			werr := tc.Write(ctx, filepath.Join(wd, n+".txt"), "寫入")
			mu.Lock()
			got[n] = [2]string{read, errText(werr)}
			mu.Unlock()
			return entity.ToolOutput{Content: "ok"}, nil
		}
	}
	r := &sandboxedRunner{}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "fs_t"}}, {ToolCall: &stubp.Call{Name: "exec_t"}}, {Text: "完"}}, nil)},
		System:    sys, Tools: tools, Consent: allowConsent, Audit: &turnRec{},
		Policy: PolicyOptions{ReadDirs: []string{rd}, WriteDirs: []string{wd}},
	}, newClient, newFS, newWrite, r.factory)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if g := got["fs_t"]; g != [2]string{"讀到了", ""} {
		t.Fatalf("fs 工具:%q", g)
	}
	if b, err := os.ReadFile(filepath.Join(wd, "fs_t.txt")); err != nil || string(b) != "寫入" {
		t.Fatal(string(b), err)
	}
	if g := got["exec_t"]; !strings.HasPrefix(g[0], "錯:") || g[1] == "" {
		t.Fatalf("exec 工具應兩個都回錯:%q", g)
	}
	if _, err := os.Stat(filepath.Join(wd, "exec_t.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("exec 工具不該寫得進去", err)
	}
}

// Tools 為空 → 不呼叫 newRunner;有工具才呼叫,恰好一次。
func TestNoToolsSkipsRunner(t *testing.T) {
	for _, tools := range [][]entity.ToolDef{nil, {}, {agentTool(nil)}} {
		calls := 0
		f := func([]string, entity.AuditSink) (ToolRunner, error) {
			calls++
			return InProcessRunner(), nil
		}
		a, err := NewAgent(AgentOptions{Providers: []LLMProvider{stubOf("", "", []stubp.Step{{Text: "完"}}, nil)}, System: sys, Tools: tools, Policy: PolicyOptions{Exec: []string{"rel"}}}, newClient, newFS, newWrite, f)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Prompt(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		a.Dispose()
		if want := min(len(tools), 1); calls != want {
			t.Fatalf("工具 %d 個,newRunner 呼叫 %d 次", len(tools), calls)
		}
	}
}

// newRunner 在資料夾都開好之後才呼叫;newRunner 失敗、回 nil、平台拒絕時,已開的資料夾都關掉。
// newWrite 失敗時 newRunner 不會被呼叫(沒有沙箱的平台會寫 sandbox_unavailable,不該替建不起來的 agent 寫)。
func TestNewAgentClosesDirsOnRunnerFailure(t *testing.T) {
	var opened, closed int
	countFS := func(dirs []string, audit entity.AuditSink) (entity.FSReader, func() error, error) {
		r, c, err := newFS(dirs, audit)
		if err != nil {
			return nil, nil, err
		}
		opened++
		return r, func() error { closed++; return c() }, nil
	}
	countWrite := func(dirs []string, audit entity.AuditSink) (entity.FSWriter, func() error, error) {
		w, c, err := newWrite(dirs, audit)
		if err != nil {
			return nil, nil, err
		}
		opened++
		return w, func() error { closed++; return c() }, nil
	}
	rd, wd := t.TempDir(), t.TempDir()
	base := func() AgentOptions {
		return AgentOptions{
			Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Consent: allowConsent, Audit: &turnRec{},
			Tools: []entity.ToolDef{agentTool(nil)}, Policy: PolicyOptions{ReadDirs: []string{rd}, WriteDirs: []string{wd}},
		}
	}
	for name, c := range map[string]struct {
		tools  []entity.ToolDef
		runner func([]string, entity.AuditSink) (ToolRunner, error)
		want   string
	}{
		"newRunner 回錯":    {nil, func([]string, entity.AuditSink) (ToolRunner, error) { return nil, errors.New("壞了") }, "壞了"},
		"newRunner 回 nil": {nil, func([]string, entity.AuditSink) (ToolRunner, error) { return nil, nil }, "工具 runner 工廠沒有回傳 runner"},
		"平台拒絕":            {fsExecTools()[:1], InProcessRunnerFactory, "這個平台沒有沙箱，不支援 fs/exec 工具"},
	} {
		opened, closed = 0, 0
		o := base()
		if c.tools != nil {
			o.Tools = c.tools
		}
		if _, err := NewAgent(o, newClient, countFS, countWrite, c.runner); err == nil || err.Error() != c.want {
			t.Fatalf("%s:%v", name, err)
		}
		if opened != 2 || closed != 2 {
			t.Fatalf("%s:開了 %d 個、關了 %d 個", name, opened, closed)
		}
	}
	opened, closed = 0, 0
	o := base()
	o.Policy.WriteDirs = []string{"rel"}
	called := false
	if _, err := NewAgent(o, newClient, countFS, countWrite, func([]string, entity.AuditSink) (ToolRunner, error) {
		called = true
		return InProcessRunner(), nil
	}); err == nil || !strings.HasPrefix(err.Error(), "policy.writeDirs:") {
		t.Fatal(err)
	}
	if called || opened != 1 || closed != 1 {
		t.Fatalf("newWrite 失敗:newRunner 呼叫 %v,開 %d 關 %d", called, opened, closed)
	}
}

// 工具宣告的 HostCalls、HTTPAuth 在 NewAgent 深複製:之後改呼叫端的切片,影響不到每次呼叫的主機呼叫檢查與金鑰注入。
func TestToolDeclsCopied(t *testing.T) {
	var gotAuth []string
	var hostErr error
	client := func([]string, map[string]map[string]string, entity.AuditSink) entity.HTTPClient {
		return func(ctx context.Context, _ string, _ entity.HTTPOptions) (entity.HTTPResponse, error) {
			gotAuth = entity.HTTPAuthFrom(ctx)
			return entity.HTTPResponse{Status: 200}, nil
		}
	}
	tool := hostTool([]string{"a"}, func(ctx context.Context, tc entity.ToolCtx) {
		_, hostErr = tc.Host(ctx, "a", map[string]any{"order": "A1"})
		_, _ = tc.HTTP(ctx, "https://api.test/", entity.HTTPOptions{})
	})
	tool.Effects, tool.HTTPAuth = entity.EffectsNetwork, []string{"api.test"}
	o := AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"order": "A1"}}}, {Text: "完"}}, nil)},
		System:    sys, Tools: []entity.ToolDef{tool},
		HostCalls: map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			return "ok", nil
		}}},
		HTTPHeaders: map[string]map[string]string{"api.test": {"X-Key": "k"}},
		Policy:      PolicyOptions{Hosts: []string{"api.test"}},
	}
	a, err := NewAgent(o, client, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	tool.HostCalls[0], tool.HTTPAuth[0] = "x", "other.test"
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if hostErr != nil || !reflect.DeepEqual(gotAuth, []string{"api.test"}) {
		t.Fatal(hostErr, gotAuth)
	}
}
