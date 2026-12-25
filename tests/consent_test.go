//go:build test

package cuirass_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// confirmRun 跑了就回 "confirm_ran";測試從工具結果看它有沒有被執行。
var confirmRun = cuirass.ToolDef{
	Name: "confirm_run", Description: "d", Parameters: cuirass.Schema{"type": "object", "additionalProperties": false}, Effects: cuirass.EffectsNone,
	Execute: func(context.Context, map[string]any, cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		return cuirass.ToolOutput{Content: "confirm_ran", Details: "confirm_ran"}, nil
	},
}

// Policy.Confirm 標記的工具要問 Consent:問一次;拒絕就不執行、發 tool_blocked。
func TestConfirmViaNew(t *testing.T) {
	for _, allow := range []bool{true, false} {
		script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "confirm_run"}}, {Text: "完"}}
		var asked, ran, blocked atomic.Int32
		a, err := cuirass.New(cuirass.AgentOptions{
			Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
			System:    func() string { return "s" },
			Tools:     []cuirass.ToolDef{confirmRun},
			Policy:    cuirass.PolicyOptions{Confirm: func(string, map[string]any) bool { return true }},
			Audit:     cuirass.NullAudit(),
			Consent: func(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
				asked.Add(1)
				return cuirass.ConsentAnswer{OK: allow, By: "u1"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.On(func(e cuirass.Event) {
			if e.Type == cuirass.EventToolBlocked {
				blocked.Add(1)
			}
			if e.Type == cuirass.EventToolEnd && e.Details == "confirm_ran" {
				ran.Add(1)
			}
		})
		if err := a.Prompt(context.Background(), "一"); err != nil {
			t.Fatal(err)
		}
		a.Dispose()
		wantRan, wantBlocked := int32(1), int32(0)
		if !allow {
			wantRan, wantBlocked = 0, 1
		}
		if asked.Load() != 1 || ran.Load() != wantRan || blocked.Load() != wantBlocked {
			t.Fatalf("allow=%v asked=%d ran=%d blocked=%d", allow, asked.Load(), ran.Load(), blocked.Load())
		}
	}
}
