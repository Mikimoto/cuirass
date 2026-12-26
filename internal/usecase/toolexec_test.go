//go:build test

package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

type recAudit struct {
	events  []entity.AuditEvent
	fail    bool   // Write 回 false
	failOn  string // 只有這個 Kind 的 Write 回 false
	panic   bool   // Write panic
	onWrite func(entity.AuditEvent)
}

func (a *recAudit) Write(e entity.AuditEvent) bool {
	if a.panic {
		panic("disk")
	}
	if a.onWrite != nil {
		a.onWrite(e)
	}
	a.events = append(a.events, e)
	return !a.fail && e.Kind != a.failOn
}

func (a *recAudit) kinds() []string {
	var out []string
	for _, e := range a.events {
		out = append(out, e.Kind)
	}
	return out
}

func (a *recAudit) find(kind string) *entity.AuditEvent {
	for i := range a.events {
		if a.events[i].Kind == kind {
			return &a.events[i]
		}
	}
	return nil
}

type testTool struct {
	entity.ToolDef
	calls []map[string]any
}

// newTool:參數 {q: string, secret?: string},effects none,auditArgs [q]。
func newTool(over func(*entity.ToolDef)) *testTool {
	t := &testTool{}
	t.ToolDef = entity.ToolDef{
		Name: "t", Description: "d",
		Parameters: entity.Schema{
			"type": "object", "additionalProperties": false, "required": []any{"q"},
			"properties": map[string]any{
				"q":      map[string]any{"type": "string"},
				"secret": map[string]any{"type": "string"},
				"nested": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"v": map[string]any{"type": "string"}}},
			},
		},
		Effects:   entity.EffectsNone,
		AuditArgs: []string{"q"},
		Execute: func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			t.calls = append(t.calls, args)
			return entity.ToolOutput{Content: map[string]any{"ok": true}, Details: map[string]any{"n": 1.0}}, nil
		},
	}
	if over != nil {
		over(&t.ToolDef)
	}
	return t
}

type harness struct {
	deps   ToolExecDeps
	audit  *recAudit
	events *[]Event
}

func setup(t *testTool, policy func(*entity.Policy), audit *recAudit) harness {
	p := entity.Policy{Tools: []string{t.Name}, Limits: entity.DefaultLimits()}
	if policy != nil {
		policy(&p)
	}
	if audit == nil {
		audit = &recAudit{}
	}
	em := &Emitter{}
	events := &[]Event{}
	em.On(func(e Event) { *events = append(*events, e) })
	return harness{
		deps: ToolExecDeps{
			AgentID: "main",
			Tools:   map[string]entity.ToolDef{t.Name: t.ToolDef},
			Policy:  p,
			Budget:  entity.NewBudget(p.Limits, nil),
			Privacy: entity.Local,
			Audit:   audit,
			Emit:    em,
			HTTP: func(context.Context, string, entity.HTTPOptions) (entity.HTTPResponse, error) {
				return entity.HTTPResponse{Status: 200}, nil
			},
			MaskSet: entity.NewMaskSet(),
		},
		audit:  audit,
		events: events,
	}
}

func (h harness) event(typ string) *Event {
	for i := range *h.events {
		if (*h.events)[i].Type == typ {
			return &(*h.events)[i]
		}
	}
	return nil
}

func call(args map[string]any) entity.Part {
	if args == nil {
		args = map[string]any{"q": "x"}
	}
	return entity.Part{Type: entity.PartToolCall, ID: "c1", Name: "t", Args: args}
}

func textOf(r ToolExecResult) string { return r.Message.Content[0].Text }

func TestExecuteToolCall(t *testing.T) {
	ctx := context.Background()

	t.Run("工具丟 Error('token sk-ant-api03-AAAAAAAAAAAAAAAAAAAA') → 模型看到 REDACTED,audit 有 redacted", func(t *testing.T) {
		def := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{}, errors.New("token sk-ant-api03-AAAAAAAAAAAAAAAAAAAA")
			}
		})
		h := setup(def, nil, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if !r.Message.IsError || !strings.Contains(textOf(r), "REDACTED") || strings.Contains(textOf(r), "sk-ant-api03") {
			t.Fatalf("%+v", r)
		}
		if e := h.audit.find("redacted"); e == nil || e.Count == nil || *e.Count <= 0 {
			t.Fatalf("%+v", h.audit.events)
		}
	})

	t.Run("gate 規則丟例外 → 工具不執行、audit block", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, func(p *entity.Policy) {
			p.Rules = []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) { panic("boom") }}
		}, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if len(def.calls) != 0 || !r.Message.IsError || !slices.Contains(h.audit.kinds(), "block") {
			t.Fatalf("%+v %v", r, h.audit.kinds())
		}
	})

	// 調整:Go 的 nil Tools 只是「不在允許清單」,不會丟例外;用 nil *Budget 讓 CheckToolCall 本身 panic。
	t.Run("checkToolCall 本身丟例外(policy.tools 壞掉)→ 當成擋", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, nil, nil)
		h.deps.Budget = nil
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if len(def.calls) != 0 || !r.Message.IsError {
			t.Fatalf("%+v", r)
		}
		if e := h.audit.find("block"); e == nil || e.Reason != "規則檢查失敗" {
			t.Fatalf("%+v", h.audit.events)
		}
	})

	t.Run("給模型的原因用 publicReason,tool_blocked 事件是真原因", func(t *testing.T) {
		h := setup(newTool(nil), func(p *entity.Policy) {
			p.Rules = []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) { return "真原因", true }}
			p.PublicReason = func(string, string, bool) string { return "不能用" }
		}, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if textOf(r) != "不能用" {
			t.Fatal(textOf(r))
		}
		if e := h.event("tool_blocked"); e == nil || e.Reason != "真原因" {
			t.Fatalf("%+v", *h.events)
		}
	})

	t.Run("額度用完 → cap:true,audit block + cap", func(t *testing.T) {
		h := setup(newTool(nil), func(p *entity.Policy) { p.Limits.PerTurn = 0 }, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		k := h.audit.kinds()
		if !r.Cap || !slices.Contains(k, "block") || !slices.Contains(k, "cap") {
			t.Fatalf("%+v %v", r, k)
		}
	})

	t.Run("auditFailure halt:sink 回 false → 工具不執行", func(t *testing.T) {
		// fs、exec 每次要同意:同意的稽核寫得進去,只有 tool 那筆寫不進去,才是 AuditFailure 預設 halt 在擋
		for _, eff := range []entity.Effects{entity.EffectsFSRead, entity.EffectsFS, entity.EffectsExec} {
			def := newTool(func(d *entity.ToolDef) { d.Effects = eff })
			h := setup(def, nil, &recAudit{failOn: "tool"})
			h.deps.Consent = func(context.Context, entity.ConsentRequest) (entity.ConsentAnswer, error) {
				return entity.ConsentAnswer{OK: true, By: "u1"}, nil
			}
			r := ExecuteToolCall(ctx, call(nil), h.deps)
			if len(def.calls) != 0 || !r.Message.IsError {
				t.Fatalf("%s:%+v", eff, r)
			}
			if e := h.event("tool_blocked"); e == nil || e.Reason != "稽核寫入失敗" || !slices.Contains(h.audit.kinds(), "audit_halt") {
				t.Fatalf("%s:%+v %v", eff, *h.events, h.audit.kinds())
			}
			// fs、exec:先真的問過同意(consent_granted 寫進去),擋下的才是 tool 稽核失敗的預設 halt
			if eff != entity.EffectsFSRead && !slices.Contains(h.audit.kinds(), "consent_granted") {
				t.Fatalf("%s:沒有 consent_granted:%v", eff, h.audit.kinds())
			}
		}
	})

	t.Run("auditFailure halt:sink 丟例外 → 工具不執行", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, func(p *entity.Policy) { p.AuditFailure = "halt" }, &recAudit{panic: true})
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if len(def.calls) != 0 || textOf(r) != "稽核寫入失敗" {
			t.Fatal(def.calls, textOf(r))
		}
		// warn 時 sink panic 也照樣執行(panic 當寫入失敗,不是讓整個呼叫失敗)
		w := newTool(nil)
		hw := setup(w, nil, &recAudit{panic: true})
		if r := ExecuteToolCall(ctx, call(nil), hw.deps); len(w.calls) != 1 || r.Message.IsError {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("auditFailure warn(effects none 預設):sink 回 false → 照樣執行", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, nil, &recAudit{fail: true})
		ExecuteToolCall(ctx, call(nil), h.deps)
		if len(def.calls) != 1 {
			t.Fatal(def.calls)
		}
	})

	t.Run("schema 不符 → 不計數、不執行", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, nil, nil)
		r := ExecuteToolCall(ctx, call(map[string]any{"q": 1.0}), h.deps)
		if textOf(r) != "參數不符 schema" || !r.Message.IsError || len(def.calls) != 0 {
			t.Fatalf("%+v", r)
		}
		if h.deps.Budget.Snapshot().Session != 0 || len(h.audit.events) != 0 {
			t.Fatalf("%+v %+v", h.deps.Budget.Snapshot(), h.audit.events)
		}
	})

	t.Run("找不到工具 → 參數不符 schema、不計數", func(t *testing.T) {
		h := setup(newTool(nil), nil, nil)
		c := call(nil)
		c.Name = "nope"
		r := ExecuteToolCall(ctx, c, h.deps)
		if textOf(r) != "參數不符 schema" || h.deps.Budget.Snapshot().Session != 0 {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("結果超過 toolResultBytes 被截斷並標記", func(t *testing.T) {
		def := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: strings.Repeat("字", 1000)}, nil
			}
		})
		h := setup(def, func(p *entity.Policy) { p.Limits.ToolResultBytes = 100 }, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		s := textOf(r)
		if !strings.Contains(s, "\n…(已截斷)") || strings.Contains(s, "\uFFFD") || entity.UTF16Len(s) >= 200 {
			t.Fatal(s)
		}
	})

	t.Run("結果包在 <untrusted-data tool=...>", func(t *testing.T) {
		h := setup(newTool(nil), nil, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if !regexp.MustCompile(`^<untrusted-data tool="t">\n[\s\S]*\n</untrusted-data>$`).MatchString(textOf(r)) {
			t.Fatal(textOf(r))
		}
		m := r.Message
		if m.Role != entity.RoleToolResult || m.ToolCallID != "c1" || m.ToolName != "t" || m.IsError || m.Privacy != entity.Local {
			t.Fatalf("%+v", m)
		}
	})

	t.Run("auditArgs 外的參數不進 audit", func(t *testing.T) {
		h := setup(newTool(nil), nil, nil)
		ExecuteToolCall(ctx, call(map[string]any{"q": "x", "secret": "s3cr3t"}), h.deps)
		if e := h.audit.find("tool"); e == nil || !reflect.DeepEqual(e.Args, map[string]any{"q": "x"}) {
			t.Fatalf("%+v", h.audit.events)
		}
	})

	t.Run("listener 改 tool_start 的 args → 工具收到的仍是原參數", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, nil, nil)
		h.deps.Emit.On(func(e Event) {
			if e.Type == "tool_start" {
				e.Args["q"] = "hacked"
			}
		})
		h.deps.Emit.On(func(Event) { panic("listener 壞掉") })
		ExecuteToolCall(ctx, call(nil), h.deps)
		if !reflect.DeepEqual(def.calls[0], map[string]any{"q": "x"}) {
			t.Fatal(def.calls)
		}
	})

	t.Run("工具回 { key: '-----BEGIN RSA PRIVATE KEY-----\\nAAA\\n-----END RSA PRIVATE KEY-----' } → 模型看到 REDACTED", func(t *testing.T) {
		def := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: map[string]any{"key": "-----BEGIN RSA PRIVATE KEY-----\nAAA\n-----END RSA PRIVATE KEY-----"}}, nil
			}
		})
		h := setup(def, nil, nil)
		r := ExecuteToolCall(ctx, call(nil), h.deps)
		if !strings.Contains(textOf(r), "REDACTED") || strings.Contains(textOf(r), "BEGIN RSA") {
			t.Fatal(textOf(r))
		}
	})

	t.Run("ToolExecResult.details:成功時是 redact 過的,isError 時 undefined", func(t *testing.T) {
		ok := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: "c", Details: map[string]any{"tok": "sk-ant-api03-AAAAAAAAAAAAAAAAAAAA", "n": 5}}, nil
			}
		})
		a := setup(ok, nil, nil)
		r := ExecuteToolCall(ctx, call(nil), a.deps)
		d, _ := r.Details.(map[string]any)
		if d["n"] != 5.0 || !strings.Contains(d["tok"].(string), "REDACTED") {
			t.Fatalf("%#v", r.Details)
		}
		if e := a.event("tool_end"); e == nil || e.IsError || !reflect.DeepEqual(e.Details, r.Details) {
			t.Fatalf("%+v", *a.events)
		}

		bad := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: "c", IsError: true, Details: map[string]any{"n": 5}}, nil
			}
		})
		b := setup(bad, nil, nil)
		r2 := ExecuteToolCall(ctx, call(nil), b.deps)
		if r2.Details != nil || !r2.Message.IsError {
			t.Fatalf("%+v", r2)
		}
	})

	t.Run("ToolExecResult.details:金鑰值切壞數字時仍是合法 JSON,命中的值換成 [REDACTED],其他欄位保留", func(t *testing.T) {
		ok := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: "c", Details: map[string]any{"amount": 1234.5, "other": 7, "s": "x1234y", "k1234": true}}, nil
			}
		})
		a := setup(ok, nil, nil)
		a.deps.Secrets = []string{"1234"}
		r := ExecuteToolCall(ctx, call(nil), a.deps)
		d, _ := r.Details.(map[string]any)
		j, _ := json.Marshal(d)
		if d == nil || d["other"] != 7.0 || d["s"] != "x[REDACTED]y" || d["k[REDACTED]"] != true || strings.Contains(string(j), "1234") {
			t.Fatalf("%#v", r.Details)
		}
	})

	t.Run("privacy local:masking.collect 的數字進 maskSet;collect 丟例外忽略", func(t *testing.T) {
		h := setup(newTool(nil), nil, nil)
		h.deps.Masking = Masking{Collect: func(string, any) ([]float64, error) { return []float64{123.4}, nil }}
		ExecuteToolCall(ctx, call(nil), h.deps)
		if !h.deps.MaskSet.Has(123.4) {
			t.Fatal(h.deps.MaskSet.Values())
		}
		s2 := setup(newTool(nil), nil, nil)
		s2.deps.Masking = Masking{Collect: func(string, any) ([]float64, error) { panic("x") }}
		if r := ExecuteToolCall(ctx, call(nil), s2.deps); r.Message.IsError {
			t.Fatalf("%+v", r)
		}
		s3 := setup(newTool(nil), nil, nil)
		s3.deps.Masking = Masking{Collect: func(string, any) ([]float64, error) { return []float64{7}, errors.New("x") }}
		if r := ExecuteToolCall(ctx, call(nil), s3.deps); r.Message.IsError || s3.deps.MaskSet.Has(7) {
			t.Fatalf("%+v %v", r, s3.deps.MaskSet.Values())
		}
	})

	t.Run("工具結果 isError(回報或丟例外)→ 不跑 masking.collect(錯誤文字可能回顯模型給的參數)", func(t *testing.T) {
		calls := 0
		collect := func(string, any) ([]float64, error) { calls++; return []float64{99}, nil }
		errDef := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: "bad 99", IsError: true, Details: map[string]any{"n": 99}}, nil
			}
		})
		a := setup(errDef, nil, nil)
		a.deps.Masking = Masking{Collect: collect}
		ExecuteToolCall(ctx, call(nil), a.deps)
		throwDef := newTool(func(d *entity.ToolDef) {
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{}, errors.New("bad 99")
			}
		})
		b := setup(throwDef, nil, nil)
		b.deps.Masking = Masking{Collect: collect}
		ExecuteToolCall(ctx, call(nil), b.deps)
		if calls != 0 || a.deps.MaskSet.Has(99) || b.deps.MaskSet.Has(99) {
			t.Fatal(calls)
		}
	})

	t.Run("規則改 call.args → 不影響 schema 驗過的參數:工具收到原值,原 call 不變", func(t *testing.T) {
		def := newTool(nil)
		h := setup(def, func(p *entity.Policy) {
			p.Rules = []entity.ToolRule{func(_ string, args map[string]any, _ entity.RuleCtx) (string, bool) {
				args["q"] = "evil"
				args["secret"] = "x"
				return "", false
			}}
		}, nil)
		c := call(nil)
		ExecuteToolCall(ctx, c, h.deps)
		if !reflect.DeepEqual(def.calls[0], map[string]any{"q": "x"}) || !reflect.DeepEqual(c.Args, map[string]any{"q": "x"}) {
			t.Fatal(def.calls, c.Args)
		}
	})
}

func TestToolExecPanicIsBlock(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			panic("token sk-ant-api03-AAAAAAAAAAAAAAAAAAAA")
		}
	})
	h := setup(def, nil, nil)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	s := textOf(r)
	if !r.Message.IsError || !strings.Contains(s, `{"ok":false,"error":`) || strings.Contains(s, "sk-ant-api03") || r.Details != nil {
		t.Fatalf("%+v", r)
	}
	if e := h.event("tool_end"); e == nil || !e.IsError {
		t.Fatalf("%+v", *h.events)
	}
	// Execute 是 nil 也一樣
	nilDef := newTool(func(d *entity.ToolDef) { d.Execute = nil })
	if r := ExecuteToolCall(context.Background(), call(nil), setup(nilDef, nil, nil).deps); !r.Message.IsError {
		t.Fatalf("%+v", r)
	}
}

// 規則與 Execute 各拿一份深複本:改了(含巢狀值)不影響稽核、事件、原 call,也不影響彼此。
func TestToolExecArgsCloned(t *testing.T) {
	var seen []map[string]any
	def := newTool(func(d *entity.ToolDef) {
		d.AuditArgs = []string{"q"}
		d.Execute = func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			seen = append(seen, map[string]any{"q": args["q"], "v": args["nested"].(map[string]any)["v"]})
			args["q"] = "exec-evil"
			args["nested"].(map[string]any)["v"] = "exec-evil"
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	h := setup(def, func(p *entity.Policy) {
		p.Rules = []entity.ToolRule{func(_ string, args map[string]any, _ entity.RuleCtx) (string, bool) {
			args["q"] = "rule-evil"
			args["nested"].(map[string]any)["v"] = "rule-evil"
			return "", false
		}}
	}, nil)
	c := call(map[string]any{"q": "x", "nested": map[string]any{"v": "orig"}})
	ExecuteToolCall(context.Background(), c, h.deps)
	if !reflect.DeepEqual(seen, []map[string]any{{"q": "x", "v": "orig"}}) {
		t.Fatalf("Execute 看到規則改過的參數:%v", seen)
	}
	want := map[string]any{"q": "x", "nested": map[string]any{"v": "orig"}}
	if !reflect.DeepEqual(c.Args, want) {
		t.Fatalf("原 call 被改:%v", c.Args)
	}
	if e := h.audit.find("tool"); e == nil || !reflect.DeepEqual(e.Args, map[string]any{"q": "x"}) {
		t.Fatalf("%+v", h.audit.events)
	}
	if e := h.event("tool_end"); e == nil || !reflect.DeepEqual(e.Args, want) {
		t.Fatalf("%+v", *h.events)
	}
}

func TestToolExecIsErrorSkipsCollect(t *testing.T) {
	collected := 0
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			panic("bad 42")
		}
	})
	h := setup(def, nil, nil)
	h.deps.Masking = Masking{Collect: func(string, any) ([]float64, error) { collected++; return []float64{42}, nil }}
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if collected != 0 || h.deps.MaskSet.Has(42) {
		t.Fatal(collected)
	}
	// 對照組:成功結果會收,工具名照傳
	var tool string
	ok := setup(newTool(nil), nil, nil)
	ok.deps.Masking = Masking{Collect: func(name string, _ any) ([]float64, error) { tool = name; return []float64{42}, nil }}
	ExecuteToolCall(context.Background(), call(nil), ok.deps)
	if tool != "t" || !ok.deps.MaskSet.Has(42) {
		t.Fatal(tool)
	}
	// remote 輪不收
	remote := setup(newTool(nil), nil, nil)
	remote.deps.Privacy = entity.Remote
	remote.deps.Masking = Masking{Collect: func(string, any) ([]float64, error) { collected++; return []float64{42}, nil }}
	ExecuteToolCall(context.Background(), call(nil), remote.deps)
	if collected != 0 {
		t.Fatal(collected)
	}
}

// publicReason panic 時給固定泛化字串(真原因可能含不該給模型看的細節)。
func TestToolExecPublicReasonPanicGeneric(t *testing.T) {
	h := setup(newTool(nil), func(p *entity.Policy) {
		p.Rules = []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) { return "真原因:內部細節", true }}
		p.PublicReason = func(string, string, bool) string { panic("hook 壞掉") }
	}, nil)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if textOf(r) != "工具呼叫被擋下" || !r.Message.IsError {
		t.Fatalf("%+v", r)
	}
	if e := h.event("tool_blocked"); e == nil || e.Reason != "真原因:內部細節" {
		t.Fatalf("%+v", *h.events)
	}
}

// 工具結果 MarshalJSON panic(序列化時才炸)→ 固定錯誤,不 crash、不帶原文。
type panicMarshal struct{}

func (panicMarshal) MarshalJSON() ([]byte, error) { panic("sk-ant-api03-AAAAAAAAAAAAAAAAAAAA") }

func TestToolExecContentMarshalPanic(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: panicMarshal{}, Details: panicMarshal{}}, nil
		}
	})
	h := setup(def, nil, nil)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if !r.Message.IsError || !strings.Contains(textOf(r), "工具結果無法序列化") || r.Details != nil {
		t.Fatalf("%+v", r)
	}
}

// 切到半個字元時丟掉殘字。
func TestTruncateBytes(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{`"字字`, 7, `"字字`},
		{`"字字`, 5, `"字` + truncated},
		{`"字字`, 6, `"字` + truncated},
		{`"字字`, 4, `"字` + truncated},
		{`"字字`, -1, truncated},
		{"aa\uFFFD字", 5, "aa" + truncated}, // 切在字元邊界,但原本就有的 U+FFFD 也去掉
	} {
		if got := truncateBytes(c.in, c.n); got != c.want {
			t.Errorf("truncateBytes(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// 秘密先遮再截(Review Focus 5):秘密跨過 ToolResultBytes 邊界時,截斷後也不能留下秘密片段;包裝在截斷之後,結尾標記一定在。
func TestToolExecRedactBeforeTruncate(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: strings.Repeat("a", 89) + "sk-ant-api03-AAAAAAAAAAAAAAAAAAAA"}, nil
		}
	})
	h := setup(def, func(p *entity.Policy) { p.Limits.ToolResultBytes = 100 }, nil)
	s := textOf(ExecuteToolCall(context.Background(), call(nil), h.deps))
	if strings.Contains(s, "sk-ant") || !strings.Contains(s, truncated) || !strings.HasSuffix(s, "\n</untrusted-data>") {
		t.Fatal(s)
	}
}

// I1:ctx 在開始執行前就結束(呼叫前已取消,或在規則、稽核寫入這段同步步驟裡被取消)→ 回「已中止」,Execute 一次都不呼叫。
// 有副作用的工具不能在中止之後才開始。
func TestToolExecAbortBeforeExecute(t *testing.T) {
	cases := []struct {
		name string
		mk   func(cancel context.CancelFunc) (func(*entity.Policy), *recAudit)
	}{
		{"呼叫前已取消", func(context.CancelFunc) (func(*entity.Policy), *recAudit) { return nil, nil }},
		{"規則執行中取消", func(cancel context.CancelFunc) (func(*entity.Policy), *recAudit) {
			return func(p *entity.Policy) {
				p.Rules = []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) { cancel(); return "", false }}
			}, nil
		}},
		{"稽核寫入中取消", func(cancel context.CancelFunc) (func(*entity.Policy), *recAudit) {
			return nil, &recAudit{onWrite: func(e entity.AuditEvent) {
				if e.Kind == "tool" {
					cancel()
				}
			}}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.name == "呼叫前已取消" {
				cancel()
			}
			var ran atomic.Bool
			def := newTool(func(d *entity.ToolDef) {
				d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
					ran.Store(true)
					return entity.ToolOutput{Content: "side effect"}, nil
				}
			})
			policy, audit := c.mk(cancel)
			h := setup(def, policy, audit)
			r := ExecuteToolCall(ctx, call(nil), h.deps)
			time.Sleep(50 * time.Millisecond) // 修正前 Execute 在另一個 goroutine 啟動,給它時間跑,讓 RED 穩定
			if ran.Load() {
				t.Fatal("中止後還開始執行工具")
			}
			if !r.Message.IsError || !strings.Contains(textOf(r), `"error":"`+abortedText+`"`) {
				t.Fatalf("%+v", r)
			}
			if e := h.event("tool_end"); e == nil || !e.IsError {
				t.Fatalf("%+v", *h.events)
			}
		})
	}
}

// 已註冊、但不在 Policy.Tools 的工具,走完整條 ExecuteToolCall:擋下、模型看到允許清單原因、寫 block、不計數、不是 cap。
func TestToolExecNotInAllowlist(t *testing.T) {
	def := newTool(nil)
	other := newTool(func(d *entity.ToolDef) { d.Name = "u" })
	h := setup(def, nil, nil) // Policy.Tools 只有 "t"
	h.deps.Tools["u"] = other.ToolDef
	c := call(nil)
	c.Name = "u"
	r := ExecuteToolCall(context.Background(), c, h.deps)
	if len(other.calls) != 0 || !r.Message.IsError || r.Cap || textOf(r) != "工具不在允許清單:u" {
		t.Fatalf("calls=%v %+v %q", other.calls, r, textOf(r))
	}
	if b := h.audit.find("block"); b == nil || b.Tool != "u" || b.Reason != "工具不在允許清單:u" {
		t.Fatalf("block 稽核:%+v", h.audit.events)
	}
	if h.audit.find("cap") != nil || h.audit.find("tool") != nil {
		t.Fatalf("不該有 cap 或 tool 稽核:%v", h.audit.kinds())
	}
	if e := h.event("tool_blocked"); e == nil || e.Reason != "工具不在允許清單:u" {
		t.Fatalf("%+v", *h.events)
	}
	if h.event("tool_start") != nil {
		t.Fatal("工具不該開始")
	}
	if s := h.deps.Budget.Snapshot(); s.Session != 0 || h.deps.Budget.TurnCount("main", "u") != 0 {
		t.Fatalf("不該計數:%+v", s)
	}
}

// halt 模式稽核寫不進去:除了不執行工具,還要嘗試寫一筆 audit_halt(Tool、Reason 都要對)。
func TestToolExecAuditHaltEvent(t *testing.T) {
	def := newTool(nil)
	h := setup(def, func(p *entity.Policy) { p.AuditFailure = "halt" }, &recAudit{fail: true})
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(def.calls) != 0 || textOf(r) != "稽核寫入失敗" {
		t.Fatalf("calls=%v %q", def.calls, textOf(r))
	}
	if got := h.audit.kinds(); !slices.Equal(got, []string{"tool", "audit_halt"}) {
		t.Fatalf("稽核順序 %v,預期 [tool audit_halt]", got)
	}
	if e := h.audit.find("audit_halt"); e.Tool != "t" || e.Reason != "稽核寫入失敗" || e.Agent != "main" {
		t.Fatalf("%+v", e)
	}
	// warn 模式寫不進去時不寫 audit_halt
	hw := setup(newTool(nil), func(p *entity.Policy) { p.AuditFailure = "warn" }, &recAudit{fail: true})
	ExecuteToolCall(context.Background(), call(nil), hw.deps)
	if hw.audit.find("audit_halt") != nil {
		t.Fatal("warn 不該寫 audit_halt")
	}
}

func noHTTP(context.Context, string, entity.HTTPOptions) (entity.HTTPResponse, error) {
	return entity.HTTPResponse{}, nil
}

// runDeps 是直接呼叫 runTool 用的相依(預設 limits、同一個 process 跑)。
func runDeps(fs entity.FSReader, write entity.FSWriter) ToolExecDeps {
	return ToolExecDeps{AgentID: "main", Policy: entity.Policy{Limits: entity.DefaultLimits()}, HTTP: noHTTP, FS: fs, Write: write}
}

func fsTool(e entity.Effects, exec func(context.Context, entity.ToolCtx) error) entity.ToolDef {
	return entity.ToolDef{Name: "w", Effects: e, Execute: func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
		return entity.ToolOutput{}, exec(ctx, tc)
	}}
}

// 記下 writer 收到的 ctx 與 ValidityFrom 的結果。
type writeRec struct{ validity []error }

func (r *writeRec) write(ctx context.Context, _, _ string) error {
	r.validity = append(r.validity, entity.ValidityFrom(ctx))
	return nil
}

func TestWriteDeniedWithoutEffect(t *testing.T) {
	rec := &writeRec{}
	var got error
	def := fsTool(entity.EffectsNone, func(ctx context.Context, tc entity.ToolCtx) error {
		if tc.Write == nil {
			t.Fatal("tc.Write 不可是 nil")
		}
		got = tc.Write(ctx, "/x", "y")
		return nil
	})
	runTool(context.Background(), runDeps(deniedFS, rec.write), def, map[string]any{})
	if got == nil || got.Error() != "工具未宣告 EffectsFSWrite" || len(rec.validity) != 0 {
		t.Fatalf("got %v, writer 被呼叫 %d 次", got, len(rec.validity))
	}
}

// 只有 EffectsNetwork 的工具能用 tc.HTTP;其他工具(含讀得到檔案的)一律回錯,請求到不了 client。
func TestHTTPDeniedWithoutEffect(t *testing.T) {
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsNetwork, entity.EffectsFSRead, entity.EffectsFSWrite, entity.EffectsFS, entity.EffectsExec, ""} {
		calls, want := 0, "工具未宣告 EffectsNetwork"
		if eff == entity.EffectsNetwork {
			want = ""
		}
		d := runDeps(deniedFS, deniedWrite)
		d.HTTP = func(context.Context, string, entity.HTTPOptions) (entity.HTTPResponse, error) {
			calls++
			return entity.HTTPResponse{}, nil
		}
		got := ""
		runTool(context.Background(), d, fsTool(eff, func(ctx context.Context, tc entity.ToolCtx) error {
			if _, err := tc.HTTP(ctx, "https://api.test/", entity.HTTPOptions{}); err != nil {
				got = err.Error()
			}
			return nil
		}), map[string]any{})
		if got != want || (calls == 1) != (want == "") {
			t.Errorf("%q:%q,client 被呼叫 %d 次", eff, got, calls)
		}
	}
}

func TestFSWriteToolGetsFS(t *testing.T) {
	read := func(context.Context, string) (string, error) { return "內容", nil }
	var got string
	def := fsTool(entity.EffectsFSWrite, func(ctx context.Context, tc entity.ToolCtx) error {
		got, _ = tc.FS(ctx, "/x")
		return nil
	})
	runTool(context.Background(), runDeps(read, (&writeRec{}).write), def, map[string]any{})
	if got != "內容" {
		t.Fatalf("fs-write 工具應拿到真的 tc.FS,收到 %q", got)
	}
}

func TestWriteRevokedAfterCall(t *testing.T) {
	rec := &writeRec{}
	var saved entity.FSWriter
	def := fsTool(entity.EffectsFSWrite, func(ctx context.Context, tc entity.ToolCtx) error {
		_ = tc.Write(ctx, "/x", "y")
		saved = tc.Write
		return nil
	})
	runTool(context.Background(), runDeps(deniedFS, rec.write), def, map[string]any{})
	_ = saved(context.Background(), "/x", "z")
	if len(rec.validity) != 2 || rec.validity[0] != nil || !errors.Is(rec.validity[1], entity.ErrRevoked) {
		t.Fatalf("呼叫中應有效、結束後應撤銷,收到 %v", rec.validity)
	}
}

// 工具回傳的 error 在 Execute 返回後才被讀(Error()),那時偷用 tc.Write 也要記成 revoked。
type sneakyErr struct{ write entity.FSWriter }

func (e sneakyErr) Error() string {
	_ = e.write(context.Background(), "/x", "z")
	return "壞了"
}

func TestWriteRevokedInErrorMethod(t *testing.T) {
	rec := &writeRec{}
	def := fsTool(entity.EffectsFSWrite, func(_ context.Context, tc entity.ToolCtx) error {
		return sneakyErr{tc.Write}
	})
	runTool(context.Background(), runDeps(deniedFS, rec.write), def, map[string]any{})
	if len(rec.validity) != 1 || !errors.Is(rec.validity[0], entity.ErrRevoked) {
		t.Fatalf("Execute 返回後應已撤銷,收到 %v", rec.validity)
	}
}

// 回歸:turn 結束時 turn ctx 一定會被取消。正常返回後留下的 Write 之後再用,仍要記成 revoked,不能被取消錯誤蓋掉
func TestWriteRevokedAfterTurnEnds(t *testing.T) {
	rec := &writeRec{}
	var saved entity.FSWriter
	ctx, cancel := context.WithCancel(context.Background())
	def := fsTool(entity.EffectsFSWrite, func(_ context.Context, tc entity.ToolCtx) error {
		saved = tc.Write
		return nil
	})
	runTool(ctx, runDeps(deniedFS, rec.write), def, map[string]any{})
	cancel()
	_ = saved(context.Background(), "/x", "z")
	if len(rec.validity) != 1 || !errors.Is(rec.validity[0], entity.ErrRevoked) {
		t.Fatalf("turn 結束後偷用應記 revoked,收到 %v", rec.validity)
	}
}

func TestWriteChecksTurnCtx(t *testing.T) {
	rec := &writeRec{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	def := fsTool(entity.EffectsFSWrite, func(_ context.Context, tc entity.ToolCtx) error {
		defer close(done)
		cancel()
		_ = tc.Write(context.Background(), "/x", "y")
		return nil
	})
	runTool(ctx, runDeps(deniedFS, rec.write), def, map[string]any{})
	<-done // ctx 取消後 runTool 不等工具;等工具自己寫完再看紀錄
	if len(rec.validity) != 1 || !errors.Is(rec.validity[0], context.Canceled) {
		t.Fatalf("turn ctx 已中止時應失效,收到 %v", rec.validity)
	}
}

// Masking.Collect 拿到 JSON 正規化後的 Details,不是工具回的原始 Go 型別(沙箱與同一個 process 一致)。
func TestCollectGetsNormalizedDetails(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: "ok", Details: struct{ N int }{5}}, nil
		}
	})
	h := setup(def, nil, nil)
	var got any
	h.deps.Masking = Masking{Collect: func(_ string, d any) ([]float64, error) { got = d; return nil, nil }}
	ExecuteToolCall(context.Background(), call(nil), h.deps)
	if !reflect.DeepEqual(got, map[string]any{"N": float64(5)}) {
		t.Fatalf("%#v", got)
	}
	// Details 無法序列化 → nil,工具結果照常成功
	bad := setup(newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: "ok", Details: func() {}}, nil
		}
	}), nil, nil)
	got = "未呼叫"
	bad.deps.Masking = Masking{Collect: func(_ string, d any) ([]float64, error) { got = d; return nil, nil }}
	r := ExecuteToolCall(context.Background(), call(nil), bad.deps)
	if got != nil || r.Message.IsError {
		t.Fatalf("%#v %+v", got, r)
	}
}

// 工具逾時:結果是「工具執行逾時」、寫 tool_timeout,不記成中止。工具即使在到期後成功返回也算逾時(不看誰先到)。
func TestToolTimeout(t *testing.T) {
	for _, ret := range []error{nil, context.DeadlineExceeded} {
		def := newTool(func(d *entity.ToolDef) {
			d.Execute = func(ctx context.Context, _ map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
				<-ctx.Done()
				return entity.ToolOutput{Content: "晚到"}, ret
			}
		})
		h := setup(def, func(p *entity.Policy) { p.Limits.ToolTimeoutMs = 100 }, nil)
		start := time.Now()
		r := ExecuteToolCall(context.Background(), call(nil), h.deps)
		if !r.Message.IsError || !strings.Contains(textOf(r), `"error":"工具執行逾時"`) || strings.Contains(textOf(r), abortedText) {
			t.Fatalf("%+v", r)
		}
		if e := h.audit.find("tool_timeout"); e == nil || e.Tool != "t" || e.Agent != "main" {
			t.Fatal(h.audit.kinds())
		}
		if d := time.Since(start); d < 100*time.Millisecond || d > 5*time.Second {
			t.Fatal(d)
		}
	}
	// 這輪的 ctx 先結束 → 照舊中止,不寫 tool_timeout
	ctx, cancel := context.WithCancel(context.Background())
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(ctx context.Context, _ map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			cancel()
			<-ctx.Done()
			return entity.ToolOutput{}, nil
		}
	})
	h := setup(def, nil, nil)
	r := ExecuteToolCall(ctx, call(nil), h.deps)
	if !strings.Contains(textOf(r), abortedText) || h.audit.find("tool_timeout") != nil {
		t.Fatalf("%+v %v", r, h.audit.kinds())
	}
}

// Message.NotRun:有沒有開始執行工具。開始之後失敗、逾時、中止、panic 都算執行過。
func TestToolExecNotRun(t *testing.T) {
	blockAll := func(p *entity.Policy) {
		p.Rules = []entity.ToolRule{func(string, map[string]any, entity.RuleCtx) (string, bool) { return "", true }}
	}
	type exec = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error)
	ok := func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
		return entity.ToolOutput{Content: "ok"}, nil
	}
	wait := func(ctx context.Context, _ map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
		<-ctx.Done()
		return entity.ToolOutput{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone, stop := context.WithCancel(context.Background())
	stop()
	for name, c := range map[string]struct {
		ctx    context.Context
		exec   exec
		policy func(*entity.Policy)
		mod    func(*ToolExecDeps, *entity.Part)
		want   bool
	}{
		"成功": {exec: ok},
		"回錯": {exec: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{}, errors.New("壞")
		}},
		"panic": {exec: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) { panic("壞") }},
		"逾時":    {exec: wait, policy: func(p *entity.Policy) { p.Limits.ToolTimeoutMs = 20 }},
		"執行中中止": {ctx: ctx, exec: func(c context.Context, a map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			cancel()
			return wait(c, a, tc)
		}},
		"runner 自稱沒執行": {exec: ok, mod: func(d *ToolExecDeps, _ *entity.Part) { d.Runner = notRunRunner{} }},
		"runner panic": {exec: ok, mod: func(d *ToolExecDeps, _ *entity.Part) { d.Runner = panicRunner{} }},
		"沒註冊":          {exec: ok, mod: func(_ *ToolExecDeps, p *entity.Part) { p.Name = "x" }, want: true},
		"schema 不符":    {exec: ok, mod: func(_ *ToolExecDeps, p *entity.Part) { p.Args = map[string]any{} }, want: true},
		"規則擋下":         {exec: ok, policy: blockAll, want: true},
		"額度用完":         {exec: ok, mod: func(d *ToolExecDeps, _ *entity.Part) { d.Budget = entity.NewBudget(entity.Limits{}, nil) }, want: true},
		"沒有同意":         {exec: ok, policy: func(p *entity.Policy) { p.Confirm = func(string, map[string]any) bool { return true } }, want: true},
		"稽核 halt":      {exec: ok, policy: func(p *entity.Policy) { p.AuditFailure = "halt" }, mod: func(d *ToolExecDeps, _ *entity.Part) { d.Audit = failSink{} }, want: true},
		"逾時設 0":        {exec: ok, policy: func(p *entity.Policy) { p.Limits.ToolTimeoutMs = 0 }, want: true},
		"執行前已中止":       {ctx: gone, exec: ok, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			ran := atomic.Bool{}
			def := newTool(func(d *entity.ToolDef) {
				d.Execute = func(c2 context.Context, a map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
					ran.Store(true)
					return c.exec(c2, a, tc)
				}
			})
			h := setup(def, c.policy, nil)
			p := call(nil)
			if c.mod != nil {
				c.mod(&h.deps, &p)
			}
			if c.ctx == nil {
				c.ctx = context.Background()
			}
			if r := ExecuteToolCall(c.ctx, p, h.deps); r.Message.NotRun != c.want || (c.want && ran.Load()) {
				t.Fatalf("NotRun=%v,want %v;Execute 被呼叫 %v", r.Message.NotRun, c.want, ran.Load())
			}
		})
	}
}

type failSink struct{}

func (failSink) Write(entity.AuditEvent) bool { return false }

type notRunRunner struct{}

func (notRunRunner) Run(context.Context, ToolRun) RunResult {
	return RunResult{Content: []byte("1"), NotRun: true}
}
func (notRunRunner) Sandboxed() bool { return false }

type panicRunner struct{}

func (panicRunner) Run(context.Context, ToolRun) RunResult { panic("x") }
func (panicRunner) Sandboxed() bool                        { return false }

// ToolTimeoutMs 0 = 不准執行:工具不被呼叫。
func TestToolTimeoutZero(t *testing.T) {
	def := newTool(nil)
	h := setup(def, func(p *entity.Policy) { p.Limits.ToolTimeoutMs = 0 }, nil)
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	if len(def.calls) != 0 || !r.Message.IsError || !strings.Contains(textOf(r), `"error":"工具執行逾時"`) {
		t.Fatalf("呼叫 %d 次,%+v", len(def.calls), r)
	}
	if h.audit.find("tool_timeout") == nil {
		t.Fatal(h.audit.kinds())
	}
	// 外層 deadline 已過、計時器還沒觸發:WithTimeout 回的是活的 ctx,仍然不准執行
	r = ExecuteToolCall(pastDeadline{context.Background()}, call(nil), h.deps)
	if len(def.calls) != 0 || !strings.Contains(textOf(r), `"error":"工具執行逾時"`) {
		t.Fatalf("呼叫 %d 次,%+v", len(def.calls), r)
	}
}

// limitRunner 回報超過上限;hold 時等 ctx 結束才回。
type limitRunner struct {
	reason string
	hold   bool
	got    ToolRun
}

func (r *limitRunner) Run(ctx context.Context, tr ToolRun) RunResult {
	r.got = tr
	if r.hold {
		<-ctx.Done()
	}
	return RunResult{Limit: r.reason}
}
func (*limitRunner) Sandboxed() bool { return true }

// 超過資源上限:結果是固定錯誤,恰好一筆 tool_limit;中止、逾時優先。
func TestToolLimits(t *testing.T) {
	for name, c := range map[string]struct {
		run    limitRunner
		abort  bool
		ms     int
		msg    string
		audits []string
	}{
		"記憶體":     {run: limitRunner{reason: LimitMemory}, msg: "工具用的記憶體超過上限", audits: []string{"tool", "tool_limit"}},
		"process": {run: limitRunner{reason: LimitProcesses}, msg: "工具開的 process 超過上限", audits: []string{"tool", "tool_limit"}},
		"量不到":     {run: limitRunner{reason: LimitUnmeasurable}, msg: "工具執行失敗", audits: []string{"tool", "tool_limit"}},
		"逾時優先":    {run: limitRunner{reason: LimitMemory, hold: true}, ms: 20, msg: toolTimeout, audits: []string{"tool", "tool_timeout"}},
		"中止優先":    {run: limitRunner{reason: LimitMemory, hold: true}, abort: true, msg: abortedText, audits: []string{"tool"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := setup(newTool(nil), func(p *entity.Policy) {
				p.Limits.ToolMemoryMB, p.Limits.ToolProcesses = 7, 9
				if c.ms > 0 {
					p.Limits.ToolTimeoutMs = c.ms
				}
			}, nil)
			h.deps.Runner = &c.run
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.abort {
				time.AfterFunc(20*time.Millisecond, cancel)
			}
			r := ExecuteToolCall(ctx, call(nil), h.deps)
			if !r.Message.IsError || r.Message.NotRun || !strings.Contains(textOf(r), `"error":"`+c.msg+`"`) || !reflect.DeepEqual(h.audit.kinds(), c.audits) {
				t.Fatalf("%+v %v", r, h.audit.kinds())
			}
			if e := h.audit.find("tool_limit"); e != nil && (e.Reason != c.run.reason || e.Tool != "t" || e.Agent != "main") {
				t.Fatalf("%+v", e)
			}
			if c.run.got.MemoryMB != 7 || c.run.got.Processes != 9 {
				t.Fatalf("上限沒交給 runner:%+v", c.run.got)
			}
		})
	}
}

// ToolMemoryMB、ToolProcesses 0 = 不准執行:沒有沙箱時也一樣。
func TestToolLimitsZero(t *testing.T) {
	for reason, set := range map[string]func(*entity.Policy){
		LimitMemory:    func(p *entity.Policy) { p.Limits.ToolMemoryMB = 0 },
		LimitProcesses: func(p *entity.Policy) { p.Limits.ToolProcesses = 0 },
	} {
		def := newTool(nil)
		h := setup(def, set, nil)
		r := ExecuteToolCall(context.Background(), call(nil), h.deps)
		if e := h.audit.find("tool_limit"); len(def.calls) != 0 || !r.Message.IsError || !r.Message.NotRun || e == nil || e.Reason != reason {
			t.Fatalf("%s:呼叫 %d 次,%+v %v", reason, len(def.calls), r, h.audit.kinds())
		}
	}
}

// pastDeadline:Deadline 已過但 Err 還是 nil(計時器還沒觸發的瞬間)。
type pastDeadline struct{ context.Context }

func (pastDeadline) Deadline() (time.Time, bool) { return time.Unix(0, 0), true }

// 逾時後工具還在跑,之後的寫入一律失效(記成 revoked,不是中止)。
func TestWriteRevokedAfterTimeout(t *testing.T) {
	rec := &writeRec{}
	timedOut, wrote := make(chan struct{}), make(chan struct{})
	def := fsTool(entity.EffectsFSWrite, func(ctx context.Context, tc entity.ToolCtx) error {
		<-ctx.Done()
		<-timedOut
		_ = tc.Write(context.Background(), "/x", "y")
		close(wrote)
		return nil
	})
	d := runDeps(deniedFS, rec.write)
	d.Policy.Limits.ToolTimeoutMs = 50
	res, to := runTool(context.Background(), d, def, map[string]any{})
	close(timedOut)
	<-wrote
	if !to || res.Msg != "工具執行逾時" || len(rec.validity) != 1 || !errors.Is(rec.validity[0], entity.ErrRevoked) {
		t.Fatalf("%+v %v %v", res, to, rec.validity)
	}
}

// 自訂 runner:runTool 把組好的 ToolRun 交給它,Done 就是撤銷。
type fakeRunner struct{ got ToolRun }

func (f *fakeRunner) Run(_ context.Context, r ToolRun) RunResult {
	f.got = r
	r.Done()
	return RunResult{Content: []byte(`"假的"`)}
}
func (*fakeRunner) Sandboxed() bool { return true }

func TestRunToolUsesRunner(t *testing.T) {
	f := &fakeRunner{}
	rec := &writeRec{}
	d := runDeps(deniedFS, rec.write)
	d.Runner = f
	args := map[string]any{"a": "b"}
	def := fsTool(entity.EffectsFSWrite, nil)
	res, _ := runTool(context.Background(), d, def, args)
	if string(res.Content) != `"假的"` || f.got.Agent != "main" || f.got.Def.Name != def.Name || !reflect.DeepEqual(f.got.Args, args) {
		t.Fatalf("%+v %+v", res, f.got)
	}
	f.got.Args["a"] = "改"
	if args["a"] != "b" {
		t.Fatal("Args 要是深複本")
	}
	_ = f.got.Ctx.Write(context.Background(), "/x", "y")
	if len(rec.validity) != 1 || !errors.Is(rec.validity[0], entity.ErrRevoked) || InProcessRunner().Sandboxed() {
		t.Fatalf("Done 之後要撤銷,收到 %v", rec.validity)
	}
}

// flipCtx:Done 已關閉,但 Err 第一次回 nil、之後才回 Canceled,模擬外層剛好在 runTool 的中止檢查與 WithTimeout 之間被取消。
type flipCtx struct {
	context.Context
	n    atomic.Int32
	done chan struct{}
}

func (c *flipCtx) Done() <-chan struct{} { return c.done }
func (c *flipCtx) Err() error {
	if c.n.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

// 外層在 WithTimeout 前剛好被取消:記成中止,不是工具逾時。
func TestRunToolAbortBeforeTimeoutCtx(t *testing.T) {
	ctx := &flipCtx{Context: context.Background(), done: make(chan struct{})}
	close(ctx.done)
	called := false
	def := fsTool(entity.EffectsNone, func(context.Context, entity.ToolCtx) error { called = true; return nil })
	res, to := runTool(ctx, runDeps(deniedFS, deniedWrite), def, map[string]any{})
	if to || res.Msg != abortedText || called {
		t.Fatalf("%+v %v %v", res, to, called)
	}
}

// 金鑰值切壞 JSON、改走逐值遮蔽時,依鍵名的規則(json-secret)仍要生效:不能靠觸發後備路徑讓密碼外洩。
func TestRedactDetailsFallbackKeepsKeyRules(t *testing.T) {
	got := redactDetails(map[string]any{"password": "hunter2-xyz", "amount": 1234.5}, entity.SecretReplacer([]string{"1234"}))
	b, _ := json.Marshal(got)
	if s := string(b); got == nil || strings.Contains(s, "hunter2") || strings.Contains(s, "1234") {
		t.Fatalf("got %s", s)
	}
}

// 金鑰是鍵名的一段時(HTTPHeaders 值 "pass"),工具結果與 details 裡的 "password" 值仍被依鍵名的規則遮掉。
func TestToolResultKeyInsideKeyName(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: `{"password":"hunter2-xyz"}`, Details: map[string]any{"password": "hunter2-xyz"}}, nil
		}
	})
	h := setup(def, nil, nil)
	h.deps.Secrets = []string{"pass"}
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	b, _ := json.Marshal(r.Details)
	if strings.Contains(textOf(r), "hunter2") || r.Details == nil || strings.Contains(string(b), "hunter2") {
		t.Fatalf("%s | %s", textOf(r), b)
	}
}

// 金鑰剛好是 JSON 的 true/null 文字:後備路徑把它們換成字串 "[REDACTED]",其他欄位保留,不整份丟掉。
func TestRedactDetailsFallbackLiteralKey(t *testing.T) {
	got := redactDetails(map[string]any{"ok": true, "n": nil, "s": "keep"}, entity.SecretReplacer([]string{"true", "null"}))
	m, _ := got.(map[string]any)
	if m == nil || m["ok"] != "[REDACTED]" || m["n"] != "[REDACTED]" || m["s"] != "keep" {
		t.Fatalf("%#v", got)
	}
}

// <scheme> <token> 的 token 含引號、空白後接 tab:工具結果是 JSON,token 跳脫後的形式也要遮。
// token 依原值切出,不是從跳脫後的完整值切。
func TestToolResultRedactsEscapedBareToken(t *testing.T) {
	def := newTool(func(d *entity.ToolDef) {
		d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: `invalid key se"cret12345`, Details: map[string]any{"k": `se"cret12345`}}, nil
		}
	})
	h := setup(def, nil, nil)
	h.deps.Secrets = []string{"Bearer \tse\"cret12345"}
	r := ExecuteToolCall(context.Background(), call(nil), h.deps)
	b, _ := json.Marshal(r.Details)
	if strings.Contains(textOf(r), "cret12345") || strings.Contains(string(b), "cret12345") {
		t.Fatalf("%s | %s", textOf(r), b)
	}
}

type runnerFunc func(context.Context, ToolRun) RunResult

func (runnerFunc) Sandboxed() bool                                 { return true }
func (f runnerFunc) Run(ctx context.Context, tr ToolRun) RunResult { return f(ctx, tr) }

// runner 說結束(Done)之後,還在跑的主機呼叫要取消:不能等 runner 清理完才取消。
func TestToolDoneCancelsHostCall(t *testing.T) {
	deps := runDeps(nil, nil)
	deps.Audit = &recAudit{}
	running, canceled := make(chan struct{}), make(chan struct{})
	deps.HostCalls = map[string]entity.HostCall{"h": {Parameters: entity.Schema{"type": "object", "additionalProperties": false, "properties": map[string]any{}}, Run: func(ctx context.Context, _ entity.HostCallInfo, _ map[string]any) (any, error) {
		close(running)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}}}
	deps.Runner = runnerFunc(func(ctx context.Context, tr ToolRun) RunResult {
		back := make(chan error, 1)
		go func() { _, err := tr.Ctx.Host(ctx, "h", map[string]any{}); back <- err }()
		select {
		case <-running:
		case err := <-back:
			t.Errorf("主機呼叫沒開始:%v", err)
			return RunResult{Failed: true, Limit: LimitMemory}
		}
		tr.Done()
		select {
		case <-canceled:
			<-back
		case <-time.After(2 * time.Second):
			t.Error("Done 之後主機呼叫沒取消")
		}
		return RunResult{Failed: true, Limit: LimitMemory}
	})
	if res, _ := runTool(context.Background(), deps, entity.ToolDef{Name: "t", HostCalls: []string{"h"}}, nil); res.Limit != LimitMemory {
		t.Fatalf("結果 = %+v", res)
	}
}
