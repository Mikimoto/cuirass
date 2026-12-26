package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// ToolRun 是交給 ToolRunner 的一次工具呼叫。
type ToolRun struct {
	Agent string
	Turn  int // 發出這次呼叫的輪次;runner 寫稽核時填
	Def   entity.ToolDef
	Args  map[string]any // 深複本
	Ctx   entity.ToolCtx // 已套好閘門
	// 資源上限,同 entity.Limits 的 ToolMemoryMB、ToolProcesses。只有沙箱 runner 量。
	MemoryMB, Processes int
	// Done 撤銷這次呼叫的 tc 代辦;runner 至少呼叫一次;可以重複呼叫,只有第一次有效。
	// 同一個 process 的 runner 在 Execute 返回或 panic 時、讀 error／panic 值之前呼叫;
	// 沙箱 runner 在收到結果、子 process 結束或被殺時呼叫(先到者)。
	Done func()
}

// RunResult 是一次工具呼叫的結果。
type RunResult struct {
	Content []byte // Content 的 JSON;序列化失敗時是 errContent{"工具結果無法序列化"} 的 JSON 且 IsError
	Details any    // JSON 正規化後的值;IsError 或 Failed 時 nil
	IsError bool
	Failed  bool // error、panic、子 process 失敗;Msg 是原因
	Msg     string
	// NotRun:沒有開始執行。只有 runTool 會設;runner 回的一律當成執行過。
	NotRun bool
	// Limit:超過資源上限被停掉的原因(Limit*);空字串 = 沒有。Msg 與稽核由 usecase 決定,runner 只回原因。
	Limit string
}

// RunResult.Limit 的值,也是 tool_limit 稽核的 Reason。
const (
	LimitMemory       = "memory"
	LimitProcesses    = "processes"
	LimitUnmeasurable = "unmeasurable"
)

// limited 是超過資源上限的結果。
func limited(reason string) RunResult {
	msg := execFailed
	switch reason {
	case LimitMemory:
		msg = "工具用的記憶體超過上限"
	case LimitProcesses:
		msg = "工具開的 process 超過上限"
	}
	return RunResult{Failed: true, Msg: msg, Limit: reason}
}

// ToolRunner 執行工具。Run 在 ctx 結束時必須馬上返回(可以不等工具),並能併發呼叫。
type ToolRunner interface {
	Run(ctx context.Context, r ToolRun) RunResult
	// Sandboxed 回報工具是否在作業系統沙箱裡跑。
	Sandboxed() bool
}

type inProcess struct{}

// InProcessRunner 在同一個 process 的另一個 goroutine 跑工具。
func InProcessRunner() ToolRunner { return inProcess{} }

// InProcessRunnerFactory 給沒有沙箱的平台用:Policy.Exec 非空就回錯。
func InProcessRunnerFactory(exec []string, _ entity.AuditSink) (ToolRunner, error) {
	if len(exec) > 0 {
		return nil, errors.New("policy.exec: 這個平台沒有沙箱")
	}
	return InProcessRunner(), nil
}

// NoSandboxRunnerFactory 寫一筆 sandbox_unavailable 後同 InProcessRunnerFactory。稽核寫不進去(含 panic)不影響結果。
func NoSandboxRunnerFactory(exec []string, audit entity.AuditSink) (ToolRunner, error) {
	_ = try(func() error { audit.Write(entity.AuditEvent{Kind: "sandbox_unavailable"}); return nil })
	return InProcessRunnerFactory(exec, audit)
}

func (inProcess) Sandboxed() bool { return false }

// Run:Execute 在另一個 goroutine 跑,與 ctx 賽跑;ctx 先結束就回 abortedText,不等 Execute。
// 那個 goroutine 等 Execute 自己回來才結束,結果直接丟掉。
// 序列化也在 Done 之後:MarshalJSON 偷用 tc.Write 一樣寫不進去。
func (inProcess) Run(ctx context.Context, r ToolRun) RunResult {
	ch := make(chan RunResult, 1) // 有緩衝:沒人收,goroutine 照樣送得出去、結束
	go func() {
		var res RunResult
		defer func() {
			p := recover()
			r.Done() // 先撤銷再讀 panic 值:它的 String() 也可能偷用 tc.Write
			if p != nil {
				res = RunResult{Failed: true, Msg: fmt.Sprint(p)}
			}
			ch <- res
		}()
		o, err := r.Def.Execute(ctx, r.Args, r.Ctx)
		r.Done() // 先撤銷再讀 err.Error():工具回的 error 也可能偷用 tc.Write
		if err != nil {
			res = RunResult{Failed: true, Msg: err.Error()}
			return
		}
		res = ResultOf(o)
	}()
	select {
	case res := <-ch:
		return res
	case <-ctx.Done():
		return RunResult{Failed: true, Msg: abortedText}
	}
}

// ResultOf 把工具輸出轉成 RunResult:Content 序列化(失敗含 panic → 固定錯誤),Details JSON 正規化。
// 沙箱的子 process 也用它,兩種跑法的結果才一致。
func ResultOf(o entity.ToolOutput) RunResult {
	var j []byte
	if try(func() (err error) { j, err = entity.Stringify(o.Content); return err }) != nil {
		j, _ = entity.Stringify(errContent{Error: "工具結果無法序列化"})
		return RunResult{Content: j, IsError: true}
	}
	if o.IsError {
		return RunResult{Content: j, IsError: true}
	}
	return RunResult{Content: j, Details: normalizeJSON(o.Details)}
}

// normalizeJSON:JSON 來回,轉成 map[string]any、[]any、float64 等;無法序列化(含 panic)→ nil。
func normalizeJSON(v any) (out any) {
	if try(func() error {
		j, err := entity.Stringify(v)
		if err != nil {
			return err
		}
		return json.Unmarshal(j, &out)
	}) != nil {
		return nil
	}
	return out
}
