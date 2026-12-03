//go:build test

package usecase

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// consentSetup:fs-write 工具(要問)+ 記錄型 Consent。
func consentSetup(e entity.Effects, hook entity.ConsentFunc, policy func(*entity.Policy), audit *recAudit) (harness, *testTool) {
	tool := newTool(func(d *entity.ToolDef) { d.Effects = e })
	h := setup(tool, policy, audit)
	h.deps.Consent = hook
	return h, tool
}

func TestConsentGrantedRuns(t *testing.T) {
	var got entity.ConsentRequest
	h, tool := consentSetup(entity.EffectsFSWrite, func(_ context.Context, r entity.ConsentRequest) (bool, error) {
		got = r
		return true, nil
	}, nil, nil)
	ExecuteToolCall(context.Background(), call(map[string]any{"q": "x", "secret": "s"}), h.deps)
	if len(tool.calls) != 1 {
		t.Fatal("同意後工具應執行")
	}
	if !reflect.DeepEqual(h.audit.kinds(), []string{"consent_granted", "tool"}) {
		t.Fatalf("稽核順序 %v", h.audit.kinds())
	}
	if got.Tool != "t" || got.Agent != "main" || got.Effects != entity.EffectsFSWrite || got.Args["secret"] != "s" {
		t.Fatalf("req 要完整參數,收到 %+v", got)
	}
	if g := h.audit.find("consent_granted"); g.Args["secret"] != nil || g.Args["q"] != "x" {
		t.Fatalf("稽核 Args 要經 AuditArgs 過濾,收到 %v", g.Args)
	}
}

func TestConsentDeniedReasons(t *testing.T) {
	for _, c := range []struct {
		name string
		hook entity.ConsentFunc
		want string
	}{
		{"拒絕", func(context.Context, entity.ConsentRequest) (bool, error) { return false, nil }, "使用者拒絕"},
		{"回錯", func(context.Context, entity.ConsentRequest) (bool, error) { return true, errors.New("壞了") }, "同意流程失敗"},
		{"panic", func(context.Context, entity.ConsentRequest) (bool, error) { panic("炸") }, "同意流程失敗"},
	} {
		h, tool := consentSetup(entity.EffectsFSWrite, c.hook, nil, nil)
		r := ExecuteToolCall(context.Background(), call(map[string]any{"q": "x", "secret": "s"}), h.deps)
		if len(tool.calls) != 0 {
			t.Fatalf("%s:工具不應執行", c.name)
		}
		d := h.audit.find("consent_denied")
		if d == nil || d.Reason != c.want || d.Args["secret"] != nil {
			t.Fatalf("%s:稽核 %+v", c.name, d)
		}
		if h.audit.find("tool") != nil || h.event("tool_blocked") == nil || textOf(r) != c.want || !r.Message.IsError {
			t.Fatalf("%s:結果 %q、稽核 %v", c.name, textOf(r), h.audit.kinds())
		}
	}
}

func TestConsentTimeout(t *testing.T) {
	hc := make(chan context.Context, 1)
	h, tool := consentSetup(entity.EffectsFSWrite, func(ctx context.Context, _ entity.ConsentRequest) (bool, error) {
		hc <- ctx
		<-ctx.Done()
		return false, ctx.Err()
	}, func(p *entity.Policy) { p.Limits.ConsentTimeoutMs = 20 }, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 0 {
		t.Fatal("逾時不應執行")
	}
	if d := h.audit.find("consent_denied"); d == nil || d.Reason != "等候同意逾時" {
		t.Fatalf("稽核 %+v", d)
	}
	if hctx := <-hc; hctx.Err() == nil {
		t.Fatal("逾時後 hook 的 ctx 應已取消")
	}
}

func TestConsentZeroTimeoutSkipsHook(t *testing.T) {
	var called atomic.Bool
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (bool, error) {
		called.Store(true)
		return true, nil
	}, func(p *entity.Policy) { p.Limits.ConsentTimeoutMs = 0 }, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if called.Load() || len(tool.calls) != 0 {
		t.Fatal("ConsentTimeoutMs 為 0 時不呼叫 hook、不執行")
	}
	if d := h.audit.find("consent_denied"); d == nil || d.Reason != "等候同意逾時" {
		t.Fatalf("稽核 %+v", d)
	}
}

func TestConsentAbortWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (bool, error) {
		cancel()
		return true, nil
	}, nil, nil)
	r := ExecuteToolCall(ctx, call(nil), h.deps)
	if len(tool.calls) != 0 {
		t.Fatal("中止後不應執行")
	}
	if h.audit.find("consent_denied") != nil || h.audit.find("consent_granted") != nil || h.event("tool_blocked") != nil {
		t.Fatalf("中止不寫同意稽核、不發 tool_blocked:%v", h.audit.kinds())
	}
	if textOf(r) != abortedText {
		t.Fatalf("結果 %q", textOf(r))
	}
}

func TestConfirmMarksCall(t *testing.T) {
	for _, c := range []struct {
		name    string
		confirm func(string, map[string]any) bool
		ask     bool
	}{
		{"nil", nil, false},
		{"true", func(string, map[string]any) bool { return true }, true},
		{"false", func(string, map[string]any) bool { return false }, false},
		{"panic", func(string, map[string]any) bool { panic("炸") }, true},
		{"改參數", func(_ string, a map[string]any) bool { a["q"] = "改"; return true }, true},
	} {
		var asked bool
		var got map[string]any
		h, tool := consentSetup(entity.EffectsNone, func(_ context.Context, r entity.ConsentRequest) (bool, error) {
			asked, got = true, r.Args
			return true, nil
		}, func(p *entity.Policy) { p.Confirm = c.confirm }, nil)
		ExecuteToolCall(context.Background(), call(nil), h.deps)
		if asked != c.ask || len(tool.calls) != 1 {
			t.Fatalf("%s:asked=%v calls=%d", c.name, asked, len(tool.calls))
		}
		if tool.calls[0]["q"] != "x" || (asked && got["q"] != "x") {
			t.Fatalf("%s:Confirm 改參數影響到工具或 hook", c.name)
		}
	}
}

func TestConsentGrantedAuditFailHalts(t *testing.T) {
	audit := &recAudit{}
	audit.onWrite = func(e entity.AuditEvent) { audit.fail = e.Kind == "consent_granted" }
	h, tool := consentSetup(entity.EffectsNone, func(context.Context, entity.ConsentRequest) (bool, error) { return true, nil },
		func(p *entity.Policy) {
			p.AuditFailure = "warn"
			p.Confirm = func(string, map[string]any) bool { return true }
		}, audit)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 0 || h.audit.find("audit_halt") == nil || textOf(r) != auditFailed {
		t.Fatalf("consent_granted 寫不進去應 halt(warn 也一樣):calls=%d 稽核 %v 結果 %q", len(tool.calls), h.audit.kinds(), textOf(r))
	}
}

func TestConsentNilDefensive(t *testing.T) {
	h, tool := consentSetup(entity.EffectsFSWrite, nil, nil, nil)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 0 || textOf(r) != "未設定同意流程" {
		t.Fatalf("calls=%d 結果 %q", len(tool.calls), textOf(r))
	}
}

func TestConsentBudgetNotRefunded(t *testing.T) {
	h, _ := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (bool, error) { return false, nil }, nil, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if n := h.deps.Budget.TurnCount("main", "t"); n != 1 {
		t.Fatalf("拒絕不退還額度,計數 %d", n)
	}
}

// fs-write 工具的 auditFailure 預設是 halt:同意後 tool 稽核寫不進去就不執行。
func TestFSWriteAuditHaltsByDefault(t *testing.T) {
	audit := &recAudit{}
	audit.onWrite = func(e entity.AuditEvent) { audit.fail = e.Kind == "tool" }
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (bool, error) { return true, nil }, nil, audit)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 0 || h.audit.find("audit_halt") == nil {
		t.Fatalf("calls=%d 稽核 %v", len(tool.calls), h.audit.kinds())
	}
}

// ConsentTimeoutMs 很大時(例如 1e13,乘成奈秒會超過 int64)不能溢位成立刻逾時。
func TestConsentHugeTimeout(t *testing.T) {
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (bool, error) { return true, nil },
		func(p *entity.Policy) { p.Limits.ConsentTimeoutMs = 1e13 }, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 1 {
		t.Fatalf("同意後應執行,稽核 %v", h.audit.kinds())
	}
}

// turn 在問同意前已中止(例如規則或 Confirm 取消了這輪):不管設定怎樣都回中止,不寫同意稽核、不發 tool_blocked。
func TestConsentAbortBeforeAsk(t *testing.T) {
	for _, c := range []struct {
		name string
		hook entity.ConsentFunc
		ms   int
	}{
		{"逾時 0", func(context.Context, entity.ConsentRequest) (bool, error) { return true, nil }, 0},
		{"沒有 hook", nil, 1000},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		h, tool := consentSetup(entity.EffectsFSWrite, c.hook, func(p *entity.Policy) { p.Limits.ConsentTimeoutMs = c.ms }, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if len(tool.calls) != 0 || textOf(r) != abortedText || h.audit.find("consent_denied") != nil || h.event("tool_blocked") != nil {
			t.Fatalf("%s:結果 %q 稽核 %v", c.name, textOf(r), h.audit.kinds())
		}
	}
}
