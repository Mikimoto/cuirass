package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 主機呼叫(契約 host-call):工具經 tc.Host 請父 process 代辦。准不准只看註冊時的宣告。

// hostResultMax 是主機呼叫結果轉成 JSON 後的上限(1 MiB)。
const hostResultMax = 1 << 20

const (
	hostFailed   = "主機呼叫失敗"
	hostBadArgs  = "主機呼叫參數不符 schema"
	hostTooMany  = "主機呼叫次數超過上限"
	hostTooLarge = "主機呼叫結果超過 1048576 bytes"
)

// checkHostCalls 檢查並深複製 AgentOptions.HostCalls,再確認每個工具宣告的主機呼叫都有登記。
// 依名稱排序檢查,錯誤訊息才固定。
func checkHostCalls(hcs map[string]entity.HostCall, defs []entity.ToolDef) (map[string]entity.HostCall, error) {
	out := make(map[string]entity.HostCall, len(hcs))
	for _, n := range slices.Sorted(maps.Keys(hcs)) {
		hc := hcs[n]
		if !toolName.MatchString(n) {
			return nil, fmt.Errorf("主機呼叫名不合法:%s", n)
		}
		if hc.Run == nil {
			return nil, fmt.Errorf("主機呼叫 %s 缺少 Run", n)
		}
		if _, err := entity.CompileSchema(hc.Parameters); err != nil {
			return nil, fmt.Errorf("主機呼叫 %s 的 %w", n, err)
		}
		// 深複製:之後改呼叫端的 schema 改不到驗證(執行時每次照這份重新編譯)。
		// CompileSchema 過了就轉得成 JSON;萬一複製失敗,Parameters 是 nil,執行時 schema 檢查一律不過(fail closed)
		hc.Parameters, _ = entity.CloneJSON(hc.Parameters)
		out[n] = hc
	}
	for _, t := range defs {
		for _, hc := range t.HostCalls {
			if _, ok := out[hc]; !ok {
				return nil, fmt.Errorf("工具 %s 宣告了未登記的主機呼叫:%s", t.Name, hc)
			}
		}
	}
	return out, nil
}

// hostOutcome 是 Run 那個 goroutine 的結果:v 已經 JSON 來回;err 非 nil 表示失敗(訊息給工具,空字串也算失敗)。
type hostOutcome struct {
	v   any
	err error
}

// hostFunc 組這次工具呼叫的 tc.Host。ctx 在中止、工具逾時、runner 呼叫 Done(工具結束或超過資源上限)時取消,
// 工具傳進來的 ctx 不用:工具可以傳 context.Background()。toolArgs 是已過 schema 與規則的工具參數。
// 同一次工具呼叫內依序執行(mutex);ctx 結束時不等 Run,Run 之後回來的結果丟棄。
func hostFunc(ctx context.Context, deps ToolExecDeps, def entity.ToolDef, toolArgs map[string]any) entity.HostFunc {
	var mu sync.Mutex
	count := 0
	// 稽核 panic 不影響結果;args 是已經用 AuditArgs 過濾的主機呼叫參數
	audit := func(name string, args map[string]any, reason string) {
		_ = try(func() error {
			deps.Audit.Write(entity.AuditEvent{Kind: "host_call", Tool: def.Name, Agent: deps.AgentID, Name: name, Args: args, Reason: reason})
			return nil
		})
	}
	return func(_ context.Context, name string, args map[string]any) (any, error) {
		hc, ok := deps.HostCalls[name]
		if !ok || !slices.Contains(def.HostCalls, name) {
			return nil, fmt.Errorf("主機呼叫未宣告:%s", name)
		}
		// 先 JSON 來回再驗:Run 拿到的跟沙箱跑時一樣,工具之後改 args 也影響不到
		var callArgs map[string]any
		valid := false
		_ = try(func() error {
			c, err := entity.CloneJSON(args)
			if err != nil {
				return err
			}
			cs, _ := entity.CompileSchema(hc.Parameters) // New 已驗過;萬一失敗 cs 是 nil,Check 回 false
			callArgs, valid = c, cs.Check(c)
			return nil
		})
		if !valid {
			return nil, errors.New(hostBadArgs)
		}
		auditArgs := entity.FilterAuditArgs(callArgs, def.AuditArgs) // 先算:Run 改了 callArgs 也不影響稽核
		mu.Lock()
		defer mu.Unlock()
		if count++; count > deps.Policy.Limits.HostCallsPerTool {
			return nil, errors.New(hostTooMany)
		}
		if err := ctx.Err(); err != nil {
			audit(name, auditArgs, "aborted")
			return nil, err
		}
		// 複製不了就不執行(fail closed):Run 拿不到 ToolArgs 就無法比對規則放行的是哪一筆
		toolArgsCopy, err := entity.CloneJSON(toolArgs)
		if err != nil {
			audit(name, auditArgs, "error")
			return nil, errors.New(hostFailed)
		}
		info := entity.HostCallInfo{Agent: deps.AgentID, Tool: def.Name, ToolArgs: toolArgsCopy}
		ch := make(chan hostOutcome, 1) // 有緩衝:被放棄時 goroutine 照樣送得出去、結束
		go func() {
			res := hostOutcome{err: errors.New(hostFailed)} // panic(含 Error、MarshalJSON 裡的)→ 固定訊息
			defer func() { recover(); ch <- res }()
			v, err := hc.Run(ctx, info, callArgs)
			switch {
			case err != nil:
				res = hostOutcome{err: errors.New(err.Error())} // 只留原文:Error() 在這個 goroutine 裡讀,panic 也接得住
			default:
				j, err := entity.Stringify(v)
				switch {
				case err != nil:
					res = hostOutcome{err: errors.New(hostFailed)}
				case len(j) > hostResultMax:
					res = hostOutcome{err: errors.New(hostTooLarge)}
				default:
					var back any
					if json.Unmarshal(j, &back) != nil { // 例如 json.Number("1e400") 解成 float64 會溢位
						res = hostOutcome{err: errors.New(hostFailed)}
					} else {
						res = hostOutcome{v: back}
					}
				}
			}
		}()
		var out hostOutcome
		select {
		case out = <-ch:
		case <-ctx.Done():
		}
		// ctx 結束(含與 Run 同時返回):中止,結果丟棄
		if err := ctx.Err(); err != nil {
			audit(name, auditArgs, "aborted")
			return nil, err
		}
		if out.err != nil {
			audit(name, auditArgs, "error")
			return nil, out.err
		}
		audit(name, auditArgs, "")
		return out.v, nil
	}
}
