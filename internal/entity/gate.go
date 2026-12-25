package entity

import (
	"slices"
	"sync/atomic"
)

// GateResult 是 { ok: true } 或 { ok: false; reason; cap? }。
type GateResult struct {
	OK     bool
	Reason string
	Cap    bool
}

// CheckToolCall 順序:允許清單 → 額度(先計數)→ 規則。任何 panic 都當成擋(spec §7.1)。
// privacy 是這次呼叫當下的 provider 隱私,給規則看。
func CheckToolCall(agentID, name string, args map[string]any, p Policy, b *Budget, privacy Privacy, past func() ([]PastCall, error)) (res GateResult) {
	defer func() {
		if recover() != nil {
			res = GateResult{Reason: "規則檢查失敗"}
		}
	}()
	if !slices.Contains(p.Tools, name) {
		return GateResult{Reason: "工具不在允許清單:" + name}
	}
	if r := b.Reserve(agentID, name); !r.OK {
		return r
	}
	// 整理失敗用旗標記下,不 panic:規則自己 recover 或回放行,這次呼叫照樣擋
	var pastFailed atomic.Bool
	calls := func() (out []PastCall) {
		defer func() {
			if recover() != nil {
				out = nil
				pastFailed.Store(true)
			}
		}()
		got, err := past()
		if err != nil {
			pastFailed.Store(true)
			return nil
		}
		return got
	}
	ctx := RuleCtx{Privacy: privacy, TurnCount: func(tool string) int { return b.TurnCount(agentID, tool) }, Calls: calls}
	for _, rule := range p.Rules {
		why, block := rule(name, args, ctx)
		if pastFailed.Load() {
			return GateResult{Reason: "規則檢查失敗"}
		}
		if block {
			if why == "" {
				why = "規則擋下"
			}
			return GateResult{Reason: why}
		}
	}
	return GateResult{OK: true}
}
