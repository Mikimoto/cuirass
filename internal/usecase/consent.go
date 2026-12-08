package usecase

import (
	"context"
	"errors"

	"github.com/Mikimoto/cuirass/internal/entity"
)

const (
	consentDenied  = "使用者拒絕"
	consentFailed  = "同意流程失敗"
	consentTimeout = "等候同意逾時"
	consentMissing = "未設定同意流程"
)

// needsConsent:fs-write、fs、exec 工具每次都要問;其他工具看 Policy.Confirm(拿深複本,panic 或複製失敗當成要問)。
func needsConsent(deps ToolExecDeps, def entity.ToolDef, args map[string]any) bool {
	if def.Effects == entity.EffectsFSWrite || def.Effects == entity.EffectsFS || def.Effects == entity.EffectsExec {
		return true
	}
	confirm := deps.Policy.Confirm
	if confirm == nil {
		return false
	}
	need := true
	_ = try(func() error {
		c, err := entity.CloneJSON(args)
		if err != nil {
			return err
		}
		need = confirm(def.Name, c)
		return nil
	})
	return need
}

// askConsent 問 Consent hook。reason 空字串表示 turn 已中止(呼叫端不寫同意稽核、不發 tool_blocked)。
// 一開始先看 turn ctx:已中止就直接回中止,不看設定、不叫 hook。
// hook 在另一個 goroutine 跑、panic 接住;等它、逾時、turn 中止三者賽跑,最後再看一次 turn ctx,中止優先。
func askConsent(ctx context.Context, deps ToolExecDeps, def entity.ToolDef, args map[string]any) (ok bool, reason string) {
	if ctx.Err() != nil {
		return false, ""
	}
	if deps.Consent == nil {
		return false, consentMissing
	}
	ms := deps.Policy.Limits.ConsentTimeoutMs
	if ms <= 0 {
		return false, consentTimeout
	}
	reqArgs, err := entity.CloneJSON(args)
	if err != nil {
		return false, consentFailed
	}
	hctx, cancel := context.WithTimeout(ctx, msDuration(ms))
	defer cancel()
	type answer struct {
		ok  bool
		err error
	}
	ch := make(chan answer, 1) // 有緩衝:不等了 hook 照樣送得出去、結束
	go func() {
		var a answer
		defer func() {
			if recover() != nil {
				a = answer{err: errors.New("panic")}
			}
			ch <- a
		}()
		a.ok, a.err = deps.Consent(hctx, entity.ConsentRequest{Agent: deps.AgentID, Tool: def.Name, Effects: def.Effects, Args: reqArgs})
	}()
	var a answer
	select {
	case a = <-ch:
	case <-hctx.Done():
		a.err = hctx.Err()
	}
	switch {
	case ctx.Err() != nil:
		return false, ""
	case hctx.Err() != nil: // 同意與逾時同時發生也不放行
		return false, consentTimeout
	case a.err != nil:
		return false, consentFailed
	case !a.ok:
		return false, consentDenied
	}
	return true, ""
}
