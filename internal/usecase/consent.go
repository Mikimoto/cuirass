package usecase

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Mikimoto/cuirass/internal/entity"
)

const (
	consentDenied  = "使用者拒絕"
	consentFailed  = "同意流程失敗"
	consentTimeout = "等候同意逾時"
	consentMissing = "未設定同意流程"
	consentNoBy    = "沒有核准者"
	consentBadBy   = "核准者名稱不能用"
)

const maxApprover = 200 // UTF-16 code unit,跟稽核參數的截斷長度一樣

// blankGraphic 是 Unicode 當成看得見、字型卻畫成空白的字元:空白點字、空白聖書體、空白音符。
const blankGraphic = "\u2800\U00013441\U00013442\U0001d159"

// usableApprover:核准者要能原樣留在稽核檔,否則事後查不到是誰(契約 tool-consent)。先用位元組數擋掉過長的(一個 code unit 最多 3 bytes),
// 後面的檢查才不會拖住這一輪。
// 要有字母或數字,而且不含看不見的字元(IsGraphic 收得進變體選擇符、韓文填充字元等),否則紀錄裡看起來是空的。
func usableApprover(by string) bool {
	return by != "" && len(by) <= 3*maxApprover && utf8.ValidString(by) && entity.OneLine(by, maxApprover) == by &&
		!strings.ContainsFunc(by, func(r rune) bool {
			return !unicode.IsGraphic(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) ||
				strings.ContainsRune(blankGraphic, r)
		}) &&
		strings.ContainsFunc(by, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) &&
		entity.Redact(by) == by
}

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

// askConsent 問 Consent hook。by 是核准者,只在能用時回,呼叫端只寫進稽核。reason 空字串表示 turn 已中止(呼叫端不寫同意稽核、不發 tool_blocked)。
// 一開始先看 turn ctx:已中止就直接回中止,不看設定、不叫 hook。
// hook 在另一個 goroutine 跑、panic 接住;等它、逾時、turn 中止三者賽跑,最後再看一次 turn ctx,中止優先。
func askConsent(ctx context.Context, deps ToolExecDeps, def entity.ToolDef, args map[string]any) (ok bool, by, reason string) {
	if ctx.Err() != nil {
		return false, "", ""
	}
	if deps.Consent == nil {
		return false, "", consentMissing
	}
	ms := deps.Policy.Limits.ConsentTimeoutMs
	if ms <= 0 {
		return false, "", consentTimeout
	}
	reqArgs, err := entity.CloneJSON(args)
	if err != nil {
		return false, "", consentFailed
	}
	deadline := time.Now().Add(msDuration(ms))
	hctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	type answer struct {
		ans entity.ConsentAnswer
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
		a.ans, a.err = deps.Consent(hctx, entity.ConsentRequest{Agent: deps.AgentID, Tool: def.Name, Effects: def.Effects, Args: reqArgs})
	}()
	var a answer
	select {
	case a = <-ch:
	case <-hctx.Done():
		a.err = hctx.Err()
	}
	by = a.ans.By
	usable := usableApprover(by)
	switch {
	case ctx.Err() != nil:
		return false, "", ""
	case hctx.Err() != nil || !time.Now().Before(deadline): // 同意與逾時同時發生也不放行;計時器可能晚響,所以也看時鐘
		return false, "", consentTimeout
	case a.err != nil:
		return false, "", consentFailed
	case !a.ans.OK && usable:
		return false, by, consentDenied
	case !a.ans.OK:
		return false, "", consentDenied
	case by == "":
		return false, "", consentNoBy
	case !usable:
		return false, "", consentBadBy
	}
	return true, by, ""
}
