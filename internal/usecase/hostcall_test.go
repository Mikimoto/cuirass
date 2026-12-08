//go:build test

package usecase

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 工具參數無法深複製(正常路徑到不了:runTool 先複製過一次)→ fail closed:不執行 Run,回「主機呼叫失敗」,稽核記 error。
func TestHostCallToolArgsCloneFails(t *testing.T) {
	runs := 0
	audit := &recAudit{}
	deps := ToolExecDeps{
		AgentID: "main", Audit: audit,
		Policy: entity.Policy{Limits: entity.Limits{HostCallsPerTool: 1}},
		HostCalls: map[string]entity.HostCall{"a": {Parameters: entity.Schema{"type": "object", "additionalProperties": false}, Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			runs++
			return nil, nil
		}}},
	}
	def := entity.ToolDef{Name: "t", HostCalls: []string{"a"}}
	host := hostFunc(context.Background(), deps, def, map[string]any{"bad": func() {}})
	_, err := host(context.Background(), "a", map[string]any{})
	if err == nil || err.Error() != hostFailed || runs != 0 {
		t.Fatal(err, runs)
	}
	if e := audit.find("host_call"); e == nil || e.Reason != "error" {
		t.Fatal(audit.events)
	}
}

// 結果序列化得出來卻解不回(json.Number("1e400") 解成 float64 會溢位)→ 回「主機呼叫失敗」,稽核記 error。
func TestHostCallResultUndecodable(t *testing.T) {
	audit := &recAudit{}
	deps := ToolExecDeps{
		AgentID: "main", Audit: audit,
		Policy: entity.Policy{Limits: entity.Limits{HostCallsPerTool: 1}},
		HostCalls: map[string]entity.HostCall{"a": {Parameters: entity.Schema{"type": "object", "additionalProperties": false}, Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			return map[string]any{"amount": json.Number("1e400"), "ok": true}, nil
		}}},
	}
	def := entity.ToolDef{Name: "t", HostCalls: []string{"a"}}
	host := hostFunc(context.Background(), deps, def, map[string]any{})
	v, err := host(context.Background(), "a", map[string]any{})
	if err == nil || err.Error() != hostFailed || v != nil {
		t.Fatal(v, err)
	}
	if e := audit.find("host_call"); e == nil || e.Reason != "error" {
		t.Fatal(audit.events)
	}
}
