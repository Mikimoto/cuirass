//go:build test

package usecase

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	h, tool := consentSetup(entity.EffectsFSWrite, func(_ context.Context, r entity.ConsentRequest) (entity.ConsentAnswer, error) {
		got = r
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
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
		{"拒絕", func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{}, nil
		}, "使用者拒絕"},
		{"回錯", func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{OK: true, By: "u1"}, errors.New("壞了")
		}, "同意流程失敗"},
		{"panic", func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) { panic("炸") }, "同意流程失敗"},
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
	h, tool := consentSetup(entity.EffectsFSWrite, func(ctx context.Context, _ entity.ConsentRequest) (entity.ConsentAnswer, error) {
		hc <- ctx
		<-ctx.Done()
		return entity.ConsentAnswer{}, ctx.Err()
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
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		called.Store(true)
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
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
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		cancel()
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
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
		h, tool := consentSetup(entity.EffectsNone, func(_ context.Context, r entity.ConsentRequest) (entity.ConsentAnswer, error) {
			asked, got = true, r.Args
			return entity.ConsentAnswer{OK: true, By: "u1"}, nil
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
	h, tool := consentSetup(entity.EffectsNone, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
	},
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
	h, _ := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		return entity.ConsentAnswer{}, nil
	}, nil, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if n := h.deps.Budget.TurnCount("main", "t"); n != 1 {
		t.Fatalf("拒絕不退還額度,計數 %d", n)
	}
}

// fs-write 工具的 auditFailure 預設是 halt:同意後 tool 稽核寫不進去就不執行。
func TestFSWriteAuditHaltsByDefault(t *testing.T) {
	audit := &recAudit{}
	audit.onWrite = func(e entity.AuditEvent) { audit.fail = e.Kind == "tool" }
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
	}, nil, audit)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(tool.calls) != 0 || h.audit.find("audit_halt") == nil {
		t.Fatalf("calls=%d 稽核 %v", len(tool.calls), h.audit.kinds())
	}
}

// ConsentTimeoutMs 很大時(例如 1e13,乘成奈秒會超過 int64)不能溢位成立刻逾時。
func TestConsentHugeTimeout(t *testing.T) {
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		return entity.ConsentAnswer{OK: true, By: "u1"}, nil
	},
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
		{"逾時 0", func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{OK: true, By: "u1"}, nil
		}, 0},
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

// 核准者:同意時必填、要能原樣留在稽核檔;不能用就不執行。拒絕時能用才記,不影響結果。
func TestConsentApprover(t *testing.T) {
	long := strings.Repeat("長", 200)
	for _, c := range []struct {
		name, by string
		ok       bool
		reason   string // "" = 執行
		want     string // 稽核的 By
	}{
		{"代號", "slack:U012AB3CD", true, "", "slack:U012AB3CD"},
		{"中文", "王小明", true, "", "王小明"},
		{"中間有空白", "Alice Chen", true, "", "Alice Chen"},
		{"網域帳號", `CORP\alice`, true, "", `CORP\alice`},
		{"200 字", long, true, "", long},
		{"空的", "", true, "沒有核准者", ""},
		{"只有空白", " ", true, "核准者名稱不能用", ""},
		{"前後空白", " alice", true, "核准者名稱不能用", ""},
		{"201 字", long + "長", true, "核准者名稱不能用", ""},
		{"換行", "alice\nbob", true, "核准者名稱不能用", ""},
		{"控制字元", "alice\x1b[2K", true, "核准者名稱不能用", ""},
		{"改變顯示順序", "alice\u202ebob", true, "核准者名稱不能用", ""},
		{"行分隔", "alice\u2028bob", true, "核准者名稱不能用", ""},
		{"只有看不見的組合字元", "\u034f", true, "核准者名稱不能用", ""},
		{"變體選擇符", "alice\ufe0f", true, "核准者名稱不能用", ""},
		{"補充變體選擇符", "葛\U000e0100城", true, "核准者名稱不能用", ""},
		{"韓文填充字元", "\u3164", true, "核准者名稱不能用", ""},
		{"空白點字", "\u2800", true, "核准者名稱不能用", ""},
		{"字母後面的空白點字", "alice\u2800", true, "核准者名稱不能用", ""},
		{"空白聖書體", "\U00013441", true, "核准者名稱不能用", ""},
		{"空白音符", "alice\U0001d159", true, "核准者名稱不能用", ""},
		{"很長", strings.Repeat("a", 1<<20), true, "核准者名稱不能用", ""},
		{"只有標點", "--", true, "核准者名稱不能用", ""},
		{"組合字母", "Jose\u0301", true, "", "Jose\u0301"},
		{"印地文", "राम", true, "", "राम"},
		{"壞掉的 UTF-8", "alice\xff", true, "核准者名稱不能用", ""},
		{"email", "alice@example.com", true, "核准者名稱不能用", ""},
		{"整行遮,像名稱", "authorization-check", true, "核准者名稱不能用", ""},
		{"整行遮", "auto:authorization-check", true, "核准者名稱不能用", ""},
		{"金鑰", "ghp_" + strings.Repeat("a1B2", 9), true, "核准者名稱不能用", ""},
		{"拒絕,有名字", "u1", false, "使用者拒絕", "u1"},
		{"拒絕,沒名字", "", false, "使用者拒絕", ""},
		{"拒絕,名字不能用", "alice@example.com", false, "使用者拒絕", ""},
	} {
		h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{OK: c.ok, By: c.by}, nil
		}, nil, nil)
		ExecuteToolCall(context.Background(), call(nil), h.deps)
		kind, calls := "consent_granted", 1
		if c.reason != "" {
			kind, calls = "consent_denied", 0
		}
		if e := h.audit.find(kind); len(tool.calls) != calls || e == nil || e.Reason != c.reason || e.By != c.want {
			t.Errorf("%s:calls=%d 稽核 %+v", c.name, len(tool.calls), e)
		}
	}
	// 回錯時不看 OK,也不記名字
	h, tool := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
		return entity.ConsentAnswer{OK: true, By: "u1"}, errors.New("壞了")
	}, nil, nil)
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if d := h.audit.find("consent_denied"); len(tool.calls) != 0 || d == nil || d.By != "" {
		t.Errorf("回錯:%+v", d)
	}
}

// 核准者只進同意的稽核:其他稽核、事件、給模型的訊息都沒有。
func TestConsentApproverStaysInAudit(t *testing.T) {
	for _, ok := range []bool{true, false} {
		h, _ := consentSetup(entity.EffectsFSWrite, func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
			return entity.ConsentAnswer{OK: ok, By: "approver-zq7"}, nil
		}, nil, nil)
		r := ExecuteToolCall(context.Background(), call(nil), h.deps)
		if s := fmt.Sprintf("%+v %+v", r, *h.events); strings.Contains(s, "approver-zq7") {
			t.Errorf("ok=%v:%s", ok, s)
		}
		n := 0
		for _, e := range h.audit.events {
			if e.By != "" {
				n++
			}
			e.By = ""
			if strings.Contains(fmt.Sprintf("%+v", e), "approver-zq7") {
				t.Errorf("ok=%v:%+v", ok, e)
			}
		}
		if n != 1 {
			t.Errorf("ok=%v:%d 筆有核准者", ok, n)
		}
	}
}

// 到了期限才同意就是逾時:不執行,核准者丟掉。忙等的那些在計時器響之前就回答,只看 ctx 會誤放行。
func TestConsentLateApproverDropped(t *testing.T) {
	for i := range 400 {
		h, tool := consentSetup(entity.EffectsFSWrite, func(ctx context.Context, _ entity.ConsentRequest) (entity.ConsentAnswer, error) {
			d, ok := ctx.Deadline()
			if i%4 == 0 || !ok {
				<-ctx.Done()
			}
			for time.Now().Before(d) { // 忙等:睡眠的誤差比要碰的時間窗大
			}
			return entity.ConsentAnswer{OK: true, By: "u1"}, nil
		}, func(p *entity.Policy) { p.Limits.ConsentTimeoutMs = 1 }, nil)
		ExecuteToolCall(context.Background(), call(nil), h.deps)
		d := h.audit.find("consent_denied")
		if len(tool.calls) != 0 || d == nil || d.Reason != "等候同意逾時" || d.By != "" || h.audit.find("consent_granted") != nil {
			t.Fatalf("第 %d 次:calls=%d 稽核 %v %+v", i, len(tool.calls), h.audit.kinds(), d)
		}
	}
}
