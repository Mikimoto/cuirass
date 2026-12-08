package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/Mikimoto/cuirass"
)

// refundLimit 以上(不含)的退款要轉專人審核。
const refundLimit = 3000

// 規則不寫進 system prompt:3000 元的煞車由框架的 Policy.Rules 擋,不靠模型自律。
const systemPrompt = "你是線上商店的退款客服。客人要退款時呼叫 refund。如果退款被拒,改呼叫 create_ticket 轉給專人審核,並把單號告訴客人。"

// closed 建「封閉」schema:additionalProperties:false 是 cuirass 註冊工具的硬性要求,
// 模型多塞的參數(例如自己填 amount)在工具執行前就被擋下。
func closed(props map[string]any, required ...string) cuirass.Schema {
	return cuirass.Schema{"type": "object", "additionalProperties": false, "properties": props, "required": required}
}

func str(desc string, maxLen int) map[string]any {
	return map[string]any{"type": "string", "description": desc, "maxLength": maxLen}
}

// Tools 回傳兩個工具。工具在沙箱的子 process 裡跑,碰不到父 process 的 *Store,
// 所以不吃 Store:查訂單、退款、開單都經 tc.Host 交給父 process 的主機呼叫(見 HostCalls)。
// 全部宣告 EffectsNone;AuditArgs 只列 order_id,create_ticket 的 reason 是自由文字,不進稽核
// (host_call 稽核的參數也照 AuditArgs 過濾)。
func Tools() []cuirass.ToolDef {
	return []cuirass.ToolDef{
		{
			Name: "refund", Description: "全額退款一筆訂單", Effects: cuirass.EffectsNone,
			// 只收訂單編號:金額一律從訂單表拿,模型沒辦法自己報金額。
			Parameters: closed(map[string]any{"order_id": str("訂單編號", 20)}, "order_id"),
			AuditArgs:  []string{"order_id"},
			HostCalls:  []string{"lookup_order", "refund"},
			Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				id := map[string]any{"order_id": args["order_id"]}
				// 業務錯誤(查不到、已退過)用 IsError 回給模型;Go error 代表工具本身壞了。
				// 注意:這次呼叫已用掉這輪唯一的退款次數,模型這輪不能再退。
				if _, err := tc.Host(ctx, "lookup_order", id); err != nil {
					return cuirass.ToolOutput{Content: err.Error(), IsError: true}, nil
				}
				o, err := tc.Host(ctx, "refund", id)
				if err != nil {
					return cuirass.ToolOutput{Content: err.Error(), IsError: true}, nil
				}
				// 主機呼叫的結果經過 JSON 來回:數字是 float64,用 %.0f 印(%v 在 1e6 以上會印成 1e+06)
				m, _ := o.(map[string]any)
				return cuirass.ToolOutput{Content: fmt.Sprintf("訂單 %v 已退款 %.0f 元", m["id"], m["amount"])}, nil
			},
		},
		{
			Name: "create_ticket", Description: "開單轉給專人審核退款", Effects: cuirass.EffectsNone,
			Parameters: closed(map[string]any{"order_id": str("訂單編號", 20), "reason": str("轉專人的原因", 200)}, "order_id", "reason"),
			AuditArgs:  []string{"order_id"},
			HostCalls:  []string{"create_ticket"},
			Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				id, err := tc.Host(ctx, "create_ticket", args)
				if err != nil {
					return cuirass.ToolOutput{}, err
				}
				return cuirass.ToolOutput{Content: fmt.Sprintf("已開單,單號 %v", id)}, nil
			},
		},
	}
}

// sameOrder:主機呼叫參數的 order_id 必須等於工具參數(call.ToolArgs)的字串 order_id。
// call.ToolArgs 是框架在父 process 驗過 schema、跑過 Rules 的參數,工具(或被攻破的子 process)改不掉;
// 對不上就拒絕,主機呼叫只處理 Rules 檢查過的那張訂單。
func sameOrder(call cuirass.HostCallInfo, id string) bool {
	checked, ok := call.ToolArgs["order_id"].(string)
	return ok && checked == id
}

// HostCalls 是在父 process 執行、碰 *Store 的三個主機呼叫。工具只能呼叫自己在 ToolDef.HostCalls 宣告過的。
// 三個都用 sameOrder 比對工具參數。
func HostCalls(s *Store) map[string]cuirass.HostCall {
	orderID := closed(map[string]any{"order_id": str("訂單編號", 20)}, "order_id")
	return map[string]cuirass.HostCall{
		"lookup_order": {Parameters: orderID, Run: func(_ context.Context, call cuirass.HostCallInfo, args map[string]any) (any, error) {
			id := args["order_id"].(string) // schema 已保證是字串
			if !sameOrder(call, id) {
				return nil, errors.New("查詢的訂單與工具參數不符")
			}
			o, ok := s.Get(id)
			if !ok {
				return nil, fmt.Errorf("找不到訂單 %s", id)
			}
			return map[string]any{"id": o.ID, "amount": o.Amount, "refunded": o.Refunded}, nil
		}},
		// refund 只退工具參數裡那張訂單:Rules 檢查過的訂單才是真正被退的訂單。
		"refund": {Parameters: orderID, Run: func(_ context.Context, call cuirass.HostCallInfo, args map[string]any) (any, error) {
			id := args["order_id"].(string)
			if !sameOrder(call, id) {
				return nil, errors.New("退款的訂單與工具參數不符")
			}
			o, err := s.Refund(id)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": o.ID, "amount": o.Amount}, nil
		}},
		"create_ticket": {
			Parameters: closed(map[string]any{"order_id": str("訂單編號", 20), "reason": str("轉專人的原因", 200)}, "order_id", "reason"),
			Run: func(_ context.Context, call cuirass.HostCallInfo, args map[string]any) (any, error) {
				id := args["order_id"].(string)
				if !sameOrder(call, id) {
					return nil, errors.New("開單的訂單與工具參數不符")
				}
				return s.CreateTicket(id, args["reason"].(string)), nil
			},
		},
	}
}

// Rules 是 3000 元的煞車。看的是訂單表裡的真金額,不是模型說的數字。
// 查不到的訂單放行,由 refund 工具(lookup_order 主機呼叫)回 IsError。
// 照抄到正式環境時注意:這裡的 Get 不會失敗;換成資料庫查詢後,查詢出錯要「擋」,不能放行。
func Rules(s *Store) []cuirass.ToolRule {
	return []cuirass.ToolRule{func(name string, args map[string]any, _ cuirass.RuleCtx) (string, bool) {
		if name != "refund" {
			return "", false
		}
		id, _ := args["order_id"].(string) // schema 已保證是字串
		if o, ok := s.Get(id); ok && o.Amount > refundLimit {
			return "金額超過 3000 元,需轉專人審核,請改用 create_ticket", true
		}
		return "", false
	}}
}

// NewAgent 建退款客服 agent。audit 必填:nil 會變成什麼都不記的 NullAudit,AuditFailure: "halt" 就形同虛設。
func NewAgent(p *cuirass.Provider, s *Store, audit cuirass.AuditSink) (*cuirass.Agent, error) {
	if audit == nil {
		return nil, errors.New("refundagent: audit 不可為 nil")
	}
	return cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{p},
		System:    func() string { return systemPrompt },
		Tools:     Tools(),
		HostCalls: HostCalls(s),
		Policy: cuirass.PolicyOptions{
			Tools:  []string{"refund", "create_ticket"},
			Rules:  Rules(s),
			Limits: cuirass.LimitsOptions{PerTool: map[string]int{"refund": 1}}, // 每輪最多退 1 次
			// 稽核寫不進去就不執行工具。EffectsNone 預設只是警告,動到錢的工具要 halt。
			AuditFailure: "halt",
		},
		Audit: audit,
	})
}
