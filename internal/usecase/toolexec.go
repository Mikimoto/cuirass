package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 工具執行管線:schema → gate → 同意 → 稽核 → 執行 → 機密遮蔽 → 截斷 → 不可信包裝 → 遮蔽集合。
// 任何防護步驟回 error 或 panic 都當成擋(spec §7.1);hook 與 listener 的 panic 都接住,不 crash。

const (
	truncated   = "\n…(已截斷)"
	auditFailed = "稽核寫入失敗"
	badSchema   = "參數不符 schema"
	ruleFailed  = "規則檢查失敗"
	// publicReason panic 時給模型的固定原因(不給真原因:可能帶出不該給模型看的細節)。
	genericBlocked = "工具呼叫被擋下"
	// 最外層保險:管線本身出乎意料地 panic 時的固定錯誤,不帶任何未處理的文字。
	execFailed = "工具執行失敗"
)

// deniedFS 是沒宣告 EffectsFSRead 的工具拿到的 ToolCtx.FS:一律回錯。
func deniedFS(context.Context, string) (string, error) {
	return "", errors.New("工具未宣告 EffectsFSRead")
}

// deniedWrite 是沒宣告 EffectsFSWrite 的工具拿到的 ToolCtx.Write:一律回錯。
func deniedWrite(context.Context, string, string) error {
	return errors.New("工具未宣告 EffectsFSWrite")
}

type ToolExecResult struct {
	Message entity.Message
	Cap     bool
	Details any // 成功時是 redact 過、JSON 正規化的 details;isError 時 nil
}

// ToolExecDeps 是 ExecuteToolCall 的相依;取消由 ctx 帶。
type ToolExecDeps struct {
	AgentID string
	Tools   map[string]entity.ToolDef
	Policy  entity.Policy
	Budget  *entity.Budget
	Privacy entity.Privacy // 這次呼叫當下的 provider 隱私
	Audit   entity.AuditSink
	Emit    *Emitter
	HTTP    entity.HTTPClient
	FS      entity.FSReader // 只發給宣告 EffectsFSRead、EffectsFSWrite 的工具
	Write   entity.FSWriter // 只發給宣告 EffectsFSWrite 的工具,呼叫結束即撤銷
	Consent entity.ConsentFunc
	MaskSet *entity.MaskSet
	Masking Masking
}

// errContent 是錯誤結果的內容;用 struct 保持 { ok: false, error } 的鍵順序(map 會排序)。
type errContent struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// truncateBytes 依 UTF-8 位元組截斷;切到半個字元時丟掉殘字。結尾的 U+FFFD(含原本就有的)一併去掉。
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimRight(strings.ToValidUTF8(s[:max(0, n)], "\uFFFD"), "\uFFFD") + truncated
}

// redactDetails:JSON 來回並 redact;無法序列化(含 panic)或 redact 後解析失敗 → nil。
func redactDetails(details any) (out any) {
	if try(func() error {
		j, err := entity.Stringify(details)
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(entity.Redact(string(j))), &out)
	}) != nil {
		return nil
	}
	return out
}

// runTool 用 args 的深複本執行工具;回 error 或 panic → failed,msg 是錯誤訊息。
// Execute 在另一個 goroutine 跑,與 ctx 賽跑:ctx 先結束就回 abortedText,不等 Execute。
// 那個 goroutine 等 Execute 自己回來才結束,結果直接丟掉:後面的遮蔽、Collect 都不會為它跑,寫不進共用狀態。
// fs 只給宣告 EffectsFSRead、EffectsFSWrite 的工具;其他工具拿 deniedFS(不是 nil:nil 會 panic)。
// write 只給 EffectsFSWrite 的工具,而且 Execute 一返回(含 panic)、或 runTool 因 ctx 結束先放棄 Execute,就撤銷:
// 同意只涵蓋這一次呼叫,工具把 tc.Write 留到之後再用也寫不進去。
func runTool(ctx context.Context, agent string, def entity.ToolDef, args map[string]any, http entity.HTTPClient, fs entity.FSReader, write entity.FSWriter) (out entity.ToolOutput, msg string, failed bool) {
	// abortedAtEnd:撤銷當下 turn 已中止。撤銷前先記下,之後的寫入才分得出「中止」與「事後偷用」。
	// 撤銷只做一次:Execute 一返回(含 panic)就撤銷,runTool 先因中止返回時也撤銷,先到的決定原因
	var revoked, abortedAtEnd atomic.Bool
	revoke := sync.OnceFunc(func() {
		abortedAtEnd.Store(ctx.Err() != nil)
		revoked.Store(true)
	})
	defer revoke()
	defer func() {
		if r := recover(); r != nil {
			out, msg, failed = entity.ToolOutput{}, fmt.Sprint(r), true
		}
	}()
	execArgs, err := entity.CloneJSON(args)
	if err != nil {
		return entity.ToolOutput{}, err.Error(), true
	}
	type res struct {
		out    entity.ToolOutput
		msg    string
		failed bool
	}
	// 規則、稽核寫入這些同步步驟期間可能已中止:這時不開始執行,有副作用的工具才不會在中止後動手
	if ctx.Err() != nil {
		return entity.ToolOutput{}, abortedText, true
	}
	if def.Effects != entity.EffectsFSRead && def.Effects != entity.EffectsFSWrite {
		fs = deniedFS
	}
	if def.Effects != entity.EffectsFSWrite {
		write = deniedWrite
	}
	// 擋下時的稽核要記是哪個 agent 的哪個工具:名稱由這裡綁進 ctx,工具傳進來的 ctx 帶什麼都會被蓋掉
	toolHTTP, toolFS, toolWrite := http, fs, write
	http = func(c context.Context, url string, o entity.HTTPOptions) (entity.HTTPResponse, error) {
		return toolHTTP(entity.WithCaller(c, agent, def.Name), url, o)
	}
	fs = func(c context.Context, path string) (string, error) {
		return toolFS(entity.WithCaller(c, agent, def.Name), path)
	}
	// 有效期看撤銷旗標與這次呼叫的 turn ctx,不只看工具傳進來的 ctx(工具可以傳 context.Background())。
	// 正常返回後才撤銷 → ErrRevoked(turn 結束後 ctx 也會被取消,不能讓取消錯誤蓋掉這個可疑訊號);
	// 因中止而撤銷 → 回取消錯誤,一般的中止不記成 revoked
	valid := func() error {
		if revoked.Load() && !abortedAtEnd.Load() {
			return entity.ErrRevoked
		}
		return ctx.Err()
	}
	write = func(c context.Context, path, content string) error {
		return toolWrite(entity.WithValidity(entity.WithCaller(c, agent, def.Name), valid), path, content)
	}
	ch := make(chan res, 1) // 有緩衝:turn 不收了,goroutine 照樣送得出去、結束
	go func() {
		var r res
		defer func() {
			p := recover()
			revoke() // 先撤銷再讀 panic 值:它的 String() 也可能偷用 tc.Write
			if p != nil {
				r = res{msg: fmt.Sprint(p), failed: true}
			}
			ch <- r
		}()
		o, err := def.Execute(ctx, execArgs, entity.ToolCtx{HTTP: http, FS: fs, Write: write})
		revoke() // 先撤銷再讀 err.Error():工具回的 error 也可能偷用 tc.Write
		if err != nil {
			r = res{msg: err.Error(), failed: true}
			return
		}
		r = res{out: o}
	}()
	select {
	case r := <-ch:
		return r.out, r.msg, r.failed
	case <-ctx.Done():
		return entity.ToolOutput{}, abortedText, true
	}
}

// ExecuteToolCall 執行一個工具呼叫,永遠回一則 toolResult(不 panic)。
func ExecuteToolCall(ctx context.Context, call entity.Part, deps ToolExecDeps) (res ToolExecResult) {
	name, id, args, agent := call.Name, call.ID, call.Args, deps.AgentID
	result := func(text string, isError bool) entity.Message {
		return entity.Message{
			Role: entity.RoleToolResult, ToolCallID: id, ToolName: name,
			Content: []entity.Part{{Type: entity.PartText, Text: text}},
			IsError: isError, Privacy: deps.Privacy, Ts: time.Now().UnixMilli(),
		}
	}
	defer func() {
		if recover() != nil {
			res = ToolExecResult{Message: result(execFailed, true)}
		}
	}()
	// 稽核 panic 當成寫入失敗
	write := func(e entity.AuditEvent) (ok bool) {
		_ = try(func() error { ok = deps.Audit.Write(e); return nil })
		return ok
	}
	blocked := func(reason string, cap bool) ToolExecResult {
		deps.Emit.Emit(Event{Type: "tool_blocked", Agent: agent, ID: id, Name: name, Args: args, Reason: reason})
		pub := reason
		if p := deps.Policy.PublicReason; p != nil {
			if try(func() error { pub = p(name, reason, cap); return nil }) != nil {
				pub = genericBlocked
			}
		}
		return ToolExecResult{Message: result(pub, true), Cap: cap}
	}

	// ① 找不到工具或 schema 不符:不計數、不寫稽核
	def, found := deps.Tools[name]
	valid := false
	if found {
		_ = try(func() error {
			cs, err := entity.CompileSchema(def.Parameters)
			if err != nil {
				return err
			}
			valid = cs.Check(args)
			return nil
		})
	}
	if !valid {
		return ToolExecResult{Message: result(badSchema, true)}
	}

	auditArgs := entity.FilterAuditArgs(args, def.AuditArgs)

	// ② gate;任何錯誤或 panic 都當成擋。規則拿深複本,改了也影響不到驗過 schema 的參數
	var gate entity.GateResult
	if try(func() error {
		ruleArgs, err := entity.CloneJSON(args)
		if err != nil {
			return err
		}
		gate = entity.CheckToolCall(agent, name, ruleArgs, deps.Policy, deps.Budget, deps.Privacy)
		return nil
	}) != nil {
		gate = entity.GateResult{Reason: ruleFailed}
	}
	if !gate.OK {
		write(entity.AuditEvent{Kind: "block", Tool: name, Args: auditArgs, Reason: gate.Reason, Agent: agent})
		if gate.Cap {
			write(entity.AuditEvent{Kind: "cap", Tool: name, Reason: gate.Reason, Agent: agent})
		}
		return blocked(gate.Reason, gate.Cap)
	}

	// ②' 使用者同意(只有要問的呼叫);拒絕不退還額度。同意寫不進稽核一律 halt:沒有紀錄的同意等於沒問
	if needsConsent(deps, def, args) {
		ok, reason := askConsent(ctx, deps, def, args)
		if reason == "" && !ok {
			return ToolExecResult{Message: result(abortedText, true)}
		}
		if !ok {
			write(entity.AuditEvent{Kind: "consent_denied", Tool: name, Args: auditArgs, Reason: reason, Agent: agent})
			return blocked(reason, false)
		}
		if !write(entity.AuditEvent{Kind: "consent_granted", Tool: name, Args: auditArgs, Agent: agent}) {
			write(entity.AuditEvent{Kind: "audit_halt", Tool: name, Reason: auditFailed, Agent: agent})
			return blocked(auditFailed, false)
		}
	}

	// ③ 稽核;halt 時寫不進去就不執行。只有 "halt" 才 halt,空字串依 effects 決定
	mode := deps.Policy.AuditFailure
	if mode == "" {
		mode = "warn"
		// 讀檔正是資料外流的管道、寫檔會改動使用者的檔案,跟 fs/exec 一樣 halt
		if def.Effects == entity.EffectsFSRead || def.Effects == entity.EffectsFSWrite || def.Effects == entity.EffectsFS || def.Effects == entity.EffectsExec {
			mode = "halt"
		}
	}
	if !write(entity.AuditEvent{Kind: "tool", Tool: name, Args: auditArgs, Agent: agent}) && mode == "halt" {
		write(entity.AuditEvent{Kind: "audit_halt", Tool: name, Reason: auditFailed, Agent: agent})
		return blocked(auditFailed, false)
	}

	// ④ 執行;工具拿另一份深複本,改了也不影響歷史訊息、稽核與事件
	deps.Emit.Emit(Event{Type: "tool_start", Agent: agent, ID: id, Name: name, Args: args})
	out, msg, failed := runTool(ctx, agent, def, args, deps.HTTP, deps.FS, deps.Write)
	content, isError, rawDetails := out.Content, out.IsError, out.Details
	if failed {
		content, isError, rawDetails = errContent{Error: msg}, true, nil
	}

	// ⑤ 序列化 → 機密遮蔽 → 截斷 → 不可信包裝
	var j []byte
	if try(func() (err error) { j, err = entity.Stringify(content); return err }) != nil {
		j, _ = entity.Stringify(errContent{Error: "工具結果無法序列化"})
		isError = true
	}
	red, n := entity.RedactCount(string(j), nil)
	if n > 0 {
		write(entity.AuditEvent{Kind: "redacted", Tool: name, Count: &n, Agent: agent})
	}
	text := entity.WrapUntrusted(name, truncateBytes(red, deps.Policy.Limits.ToolResultBytes))
	var details any
	if !isError {
		details = redactDetails(rawDetails)
	}

	// ⑥ local 輪:收集要遮的數字;失敗忽略(送出時 Snapshot 再補)。
	// 錯誤結果不收:錯誤文字可能回顯模型給的參數,收了等於讓模型決定遮哪些數字
	if deps.Privacy == entity.Local && !isError && deps.Masking.Collect != nil {
		_ = try(func() error {
			nums, err := deps.Masking.Collect(name, rawDetails)
			if err != nil {
				return err
			}
			deps.MaskSet.Add(nums)
			return nil
		})
	}

	// ⑦
	deps.Emit.Emit(Event{Type: "tool_end", Agent: agent, ID: id, Name: name, Args: args, IsError: isError, Details: details})
	return ToolExecResult{Message: result(text, isError), Details: details}
}
