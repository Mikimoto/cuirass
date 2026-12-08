//go:build test

package usecase_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

var sessKey = bytes.Repeat([]byte{9}, 32)

// sessAudit 記下完整事件(含 Reason);可併發寫。
type sessAudit struct {
	mu    sync.Mutex
	ev    []entity.AuditEvent
	panic bool
}

func (s *sessAudit) Write(e entity.AuditEvent) bool {
	if s.panic {
		panic("disk")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ev = append(s.ev, e)
	return true
}

func (s *sessAudit) of(kind string) []entity.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []entity.AuditEvent
	for _, e := range s.ev {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// seal 照契約的格式自己簽(不用 entity 的不匯出函式),造得出簽章正確但版本或內容壞的存檔。
func seal(key []byte, version byte, payload []byte) []byte {
	h := hmac.New(sha512.New, key)
	h.Write([]byte("cuirass-session\x00"))
	h.Write([]byte{version})
	h.Write(payload)
	return append(append([]byte{version}, payload...), h.Sum(nil)...)
}

func toolCall() stubp.Step {
	return stubp.Step{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{}}}
}

func priceTool() entity.ToolDef {
	return agentTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: map[string]any{"price": 600000}, Details: map[string]any{"price": 600000}}, nil
		}
	})
}

func collect600k() *Masking {
	return &Masking{Collect: func(string, any) ([]float64, error) { return []float64{600000}, nil }}
}

// savedAgent:local stub 呼叫一次回 600000 的工具,Collect 收進遮蔽集合,回存檔與 agent。
func savedAgent(t *testing.T) ([]byte, *Agent) {
	t.Helper()
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("loc", entity.Local, []stubp.Step{toolCall(), {Text: "done"}}, nil)},
		Tools:     []entity.ToolDef{priceTool()}, Masking: collect600k(), Audit: &sessAudit{}, SessionKey: sessKey,
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	blob, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	return blob, a
}

func decode(t *testing.T, blob []byte) entity.SessionState {
	t.Helper()
	st, why := entity.DecodeSession(sessKey, blob)
	if why != "" {
		t.Fatal(why)
	}
	return st
}

func stringify(t *testing.T, v any) string {
	t.Helper()
	b, err := entity.Stringify(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewSessionConfig(t *testing.T) {
	base := func() AgentOptions {
		return AgentOptions{System: sys, Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)}}
	}
	bad := map[string]func(*AgentOptions){
		"金鑰 31 bytes":   func(o *AgentOptions) { o.SessionKey, o.Audit = sessKey[:31], &sessAudit{} },
		"有 Session 沒金鑰": func(o *AgentOptions) { o.Session, o.Audit = []byte{1}, &sessAudit{} },
		"Session 與 Restore": func(o *AgentOptions) {
			o.Session, o.SessionKey, o.Audit, o.Restore = []byte{1}, sessKey, &sessAudit{}, &entity.BudgetState{}
		},
		"有金鑰沒 Audit": func(o *AgentOptions) { o.SessionKey = sessKey },
		// []byte(os.Getenv("KEY")) 沒設時是空 slice:要在 New 就擋,不能等到 Save
		"金鑰是空的 slice": func(o *AgentOptions) { o.SessionKey, o.Audit = []byte{}, &sessAudit{} },
		"空金鑰沒 Audit":  func(o *AgentOptions) { o.SessionKey = []byte{} },
	}
	for name, f := range bad {
		t.Run(name, func(t *testing.T) {
			o := base()
			f(&o)
			if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err == nil {
				t.Fatal("要回錯")
			}
		})
	}
	o := base()
	o.SessionKey, o.Audit = sessKey, &sessAudit{}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRestoreFailClosed(t *testing.T) {
	blob, _ := savedAgent(t)
	payload := blob[1 : len(blob)-64]
	tampered := bytes.Clone(blob)
	tampered[len(tampered)/2] ^= 1
	other := bytes.Repeat([]byte{3}, 32)
	cases := []struct {
		name, want string
		blob       []byte
	}{
		{"empty", "format", []byte{}},
		{"garbage", "signature", bytes.Repeat([]byte{0x5a}, 100)},
		{"wrongKey", "signature", seal(other, 1, payload)},
		{"tamper", "signature", tampered},
		{"version", "version", seal(sessKey, 2, payload)},
		{"content", "content", seal(sessKey, 1, []byte(`{"messages":[],"budget":{"session":0,"turn":{}},"mask":null,"numbers":[],"data":[]}`))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			audit := &sessAudit{}
			a := mustAgent(t, AgentOptions{
				Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)}, Audit: audit, SessionKey: sessKey, Session: c.blob,
			})
			if n := len(a.Messages()); n != 0 {
				t.Fatalf("紀錄要清空,有 %d 則", n)
			}
			if !a.Budget().Exhausted {
				t.Fatal("額度要用完")
			}
			ev := audit.of("session_restore_failed")
			if len(ev) != 1 || ev[0].Reason != c.want {
				t.Fatalf("稽核:%+v", ev)
			}
			out, err := a.Save()
			if err != nil {
				t.Fatal(err)
			}
			st := decode(t, out)
			if len(st.Mask.Values()) != 0 || len(st.Book.Values()) != 0 || st.Book.Context(nil) != "" {
				t.Fatal("MaskSet、NumberBook 要是空的")
			}
		})
	}
}

func TestSessionAgentRoundTrip(t *testing.T) {
	blob, a := savedAgent(t)
	if a.Budget().Session < 1 {
		t.Fatal("要有工具呼叫")
	}
	b := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("loc", entity.Local, nil, nil)}, Audit: &sessAudit{}, SessionKey: sessKey, Session: blob,
	})
	if !reflect.DeepEqual(a.Budget(), b.Budget()) {
		t.Fatalf("額度:%+v vs %+v", a.Budget(), b.Budget())
	}
	if stringify(t, a.Messages()) != stringify(t, b.Messages()) {
		t.Fatal("紀錄不同")
	}
	blob2, err := b.Save()
	if err != nil {
		t.Fatal(err)
	}
	s1, s2 := decode(t, blob), decode(t, blob2)
	if len(s1.Mask.Values()) == 0 || len(s1.Book.Values()) == 0 {
		t.Fatal("MaskSet、NumberBook 要非空")
	}
	if !slices.Equal(s1.Mask.Values(), s2.Mask.Values()) || !slices.Equal(s1.Book.Values(), s2.Book.Values()) ||
		s1.Book.Context(nil) != s2.Book.Context(nil) {
		t.Fatal("還原後 MaskSet 或 NumberBook 不同")
	}

	t.Run("overLimit", func(t *testing.T) {
		one := 1
		lim := PolicyOptions{Limits: LimitsOptions{PerSession: &one}}
		a := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("loc", entity.Local, []stubp.Step{toolCall(), toolCall(), {Text: "done"}}, nil)},
			Tools:     []entity.ToolDef{priceTool()}, Policy: lim, Audit: &sessAudit{}, SessionKey: sessKey,
		})
		if err := a.Prompt(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		if a.Budget().Session <= 1 {
			t.Fatalf("Session=%d,要超過上限", a.Budget().Session)
		}
		blob, err := a.Save()
		if err != nil {
			t.Fatal(err)
		}
		audit := &sessAudit{}
		b := mustAgent(t, AgentOptions{
			Providers: []LLMProvider{stubOf("loc", entity.Local, []stubp.Step{toolCall(), {Text: "done"}}, nil)},
			Tools:     []entity.ToolDef{priceTool()}, Policy: lim, Audit: audit, SessionKey: sessKey, Session: blob,
		})
		if b.Budget().Exhausted || b.Budget().Session != a.Budget().Session {
			t.Fatalf("%+v", b.Budget())
		}
		if err := b.Prompt(context.Background(), "again"); err != nil {
			t.Fatal(err)
		}
		if len(audit.of("cap")) == 0 {
			t.Fatal("還原後工具呼叫要被擋")
		}
	})
}

func TestSessionLockedRestoreNoAudit(t *testing.T) {
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("s", entity.Local, []stubp.Step{{Text: "ok"}}, nil)},
		Audit:     &sessAudit{}, SessionKey: sessKey, Session: []byte("garbage"),
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	blob, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	audit := &sessAudit{}
	b := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)}, Audit: audit, SessionKey: sessKey, Session: blob,
	})
	if len(b.Messages()) == 0 || !b.Budget().Exhausted || len(audit.of("session_restore_failed")) != 0 {
		t.Fatalf("msgs=%d budget=%+v audit=%+v", len(b.Messages()), b.Budget(), audit.ev)
	}
}

func TestSessionAuditPanic(t *testing.T) {
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)},
		Audit:     &sessAudit{panic: true}, SessionKey: sessKey, Session: []byte("garbage"),
	})
	if !a.Budget().Exhausted || len(a.Messages()) != 0 {
		t.Fatal("稽核 panic 也要鎖死")
	}
}

// restoreRemote 用存檔建只有 remote stub 的 agent,回最後一個請求與送出前的紀錄則數。
// 送出前先確認真的還原了 local 紀錄(否則遮蔽相關的斷言在還原失敗時也會成立)。
func restoreRemote(t *testing.T, blob []byte, masking *Masking, audit *sessAudit) (LLMRequest, int) {
	t.Helper()
	var mu sync.Mutex
	var last LLMRequest
	b := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("rem", entity.Remote, []stubp.Step{{Text: "ok"}}, func(r LLMRequest) {
			mu.Lock()
			last = r
			mu.Unlock()
		})},
		Masking: masking, Audit: audit, SessionKey: sessKey, Session: blob,
	})
	before := b.Messages()
	if len(audit.of("session_restore_failed")) != 0 || !slices.ContainsFunc(before, func(m entity.Message) bool {
		return entity.PrivacyOf(m) == entity.Local
	}) {
		t.Fatal("前提:要真的還原出 local 紀錄")
	}
	if err := b.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return last, len(before)
}

func TestSessionRestoreMasksRemote(t *testing.T) {
	blob, _ := savedAgent(t)
	if !strings.Contains(stringify(t, decode(t, blob).Messages), "600000") {
		t.Fatal("前提:存檔的紀錄要有 600000")
	}
	req, _ := restoreRemote(t, blob, &Masking{}, &sessAudit{})
	got := stringify(t, req.Messages)
	if strings.Contains(got, "600000") || !strings.Contains(got, entity.MASK) {
		t.Fatalf("還原的遮蔽集合沒接上送出管線:%s", got)
	}
}

func TestSessionRestoreMaskFallback(t *testing.T) {
	blob, _ := savedAgent(t)
	audit := &sessAudit{}
	req, before := restoreRemote(t, blob, &Masking{Snapshot: func() ([]float64, error) { return nil, errors.New("x") }}, audit)
	if len(req.Messages) >= before+1 {
		t.Fatalf("還原的 local 紀錄要被丟掉:送出 %d 則,紀錄 %d 則 + 新訊息", len(req.Messages), before)
	}
	for _, m := range req.Messages {
		if entity.PrivacyOf(m) == entity.Local {
			t.Fatalf("遮蔽失敗要丟掉 local 訊息:%s", stringify(t, m))
		}
	}
	if len(audit.of("mask_fallback")) == 0 {
		t.Fatal("要寫 mask_fallback")
	}
}

func TestSaveErrors(t *testing.T) {
	noKey := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)}})
	if _, err := noKey.Save(); err == nil {
		t.Fatal("沒金鑰要回錯")
	}
	g := gated("g", &glog{})
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{g}, Audit: &sessAudit{}, SessionKey: sessKey})
	ch1 := promptAsync(a, "1")
	g.started(t, 1)
	if _, err := a.Save(); err == nil {
		t.Fatal("一輪進行中要回錯")
	}
	ch2 := promptAsync(a, "2")
	waitQueue(t, a, 2)
	if _, err := a.Save(); err == nil {
		t.Fatal("排隊中要回錯")
	}
	g.release(0)
	awaitOK(t, ch1)
	g.started(t, 2)
	g.release(1)
	awaitOK(t, ch2)
	if _, err := a.Save(); err != nil {
		t.Fatal(err)
	}
	a.Dispose()
	if _, err := a.Save(); err == nil {
		t.Fatal("Dispose 後要回錯")
	}
}

func TestSessionKeyCopied(t *testing.T) {
	k := bytes.Clone(sessKey)
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("s", entity.Local, nil, nil)}, Audit: &sessAudit{}, SessionKey: k})
	k[0] ^= 1
	out, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	decode(t, out)
}

// 使用者文字裡溢位成 +Inf 的數字(301 位數字接「億」)進了 NumberBook 也不能讓 Save 失敗
func TestSessionSaveAfterOverflowPrompt(t *testing.T) {
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("s", entity.Local, []stubp.Step{{Text: "ok"}}, nil)}, Audit: &sessAudit{}, SessionKey: sessKey,
	})
	if err := a.Prompt(context.Background(), strings.Repeat("9", 301)+"億"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Save(); err != nil {
		t.Fatal(err)
	}
}
