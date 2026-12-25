package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// deniedHTTP 是沒宣告 EffectsNetwork 的工具拿到的 ToolCtx.HTTP:一律回錯。
func deniedHTTP(context.Context, string, entity.HTTPOptions) (entity.HTTPResponse, error) {
	return entity.HTTPResponse{}, errors.New("工具未宣告 EffectsNetwork")
}

type ToolExecResult struct {
	Message entity.Message
	Cap     bool
	Details any // 成功時是 redact 過、JSON 正規化的 details;isError 時 nil
}

// ToolExecDeps 是 ExecuteToolCall 的相依;取消由 ctx 帶。
type ToolExecDeps struct {
	AgentID string
	Turn    int // 輪次;給不經 Audit 包裝的寫入點(tc.HTTP、FS、Write 與 runner)
	Tools   map[string]entity.ToolDef
	Policy  entity.Policy
	Budget  *entity.Budget
	Privacy entity.Privacy // 這次呼叫當下的 provider 隱私
	Audit   entity.AuditSink
	Emit    *Emitter
	HTTP    entity.HTTPClient
	FS      entity.FSReader // 只發給宣告 EffectsFSRead、EffectsFSWrite、EffectsFS 的工具
	Write   entity.FSWriter // 只發給宣告 EffectsFSWrite、EffectsFS 的工具,呼叫結束即撤銷
	Consent entity.ConsentFunc
	MaskSet *entity.MaskSet
	Masking Masking
	Runner  ToolRunner // nil = InProcessRunner()
	// HostCalls 是登記的主機呼叫;nil = 沒有主機呼叫(tc.Host 一律回「主機呼叫未宣告」)。
	HostCalls map[string]entity.HostCall
	// Secrets 是 AgentOptions.HTTPHeaders 的值:工具結果與 details 裡出現的都換成 [REDACTED](與機密遮蔽一起依原文判斷)。nil = 沒有要遮的金鑰。
	Secrets []string
	// Past 回先前執行過的工具呼叫,給規則的 RuleCtx.Calls;nil 或回錯時,用到它的規則一律擋。
	Past func() ([]entity.PastCall, error)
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

// redactDetails:JSON 來回,金鑰與規則一起遮(entity.RedactWith)。文字上替換可能切壞 JSON
// (金鑰 1234 碰上 1234.5),解析失敗就改走 redactValue 逐值遮蔽;無法序列化(含 panic)或兩條路都失敗 → nil。
func redactDetails(details any, secrets entity.SecretRedactor) (out any) {
	if try(func() error {
		j, err := entity.Stringify(details)
		if err != nil {
			return err
		}
		if json.Unmarshal([]byte(textOnly(entity.RedactWith(string(j), secrets))), &out) == nil {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(j))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return err
		}
		// 逐值中和含金鑰的數字與 true/false/null(這些不在字串裡,換成文字會切壞 JSON);字串與鍵名留到整段遮蔽時
		// 跟規則一起處理,鍵名才不會先被金鑰切壞(金鑰 "pass" 碰上 "password")。金鑰含 JSON 結構字元(引號、逗號)
		// 時整段遮蔽仍可能把 JSON 弄壞 → 回 nil(fail closed)。
		j, err = entity.Stringify(redactValue(v, secrets))
		if err != nil {
			return err
		}
		out = nil
		return json.Unmarshal([]byte(textOnly(entity.RedactWith(string(j), secrets))), &out)
	}) != nil {
		return nil
	}
	return out
}

// redactValue 逐值處理解析後的 JSON:數字、true/false/null 的文字含金鑰值就整個換成 "[REDACTED]",其他數字轉回 float64
// (跟一般 Unmarshal 一致);字串與物件鍵原樣,由之後的 RedactWith 處理。
func redactValue(v any, secrets entity.SecretRedactor) any {
	switch x := v.(type) {
	case nil, bool:
		if lit, _ := json.Marshal(x); secrets.Replace(string(lit)) != string(lit) {
			return "[REDACTED]"
		}
		return x
	case json.Number:
		if secrets.Replace(x.String()) != x.String() {
			return "[REDACTED]"
		}
		f, _ := x.Float64() // 來自 Stringify,一定是有限數字
		return f
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = redactValue(e, secrets)
		}
		return m
	case []any:
		for i, e := range x {
			x[i] = redactValue(e, secrets)
		}
		return x
	}
	return v
}

// jsonEscaped 是金鑰 JSON 跳脫後的形式(去掉外層引號):工具結果與 details 是在 JSON 上遮,
// 值含 " \ 或控制字元時 JSON 裡是跳脫過的,只比對原文會漏。
func jsonEscaped(v string) string {
	j, _ := entity.Stringify(v) // 字串一定序列化得了
	return string(j[1 : len(j)-1])
}

// toolTimeout 是工具逾時(Limits.ToolTimeoutMs)時給模型的錯誤。
const toolTimeout = "工具執行逾時"

// runTool 用 args 的深複本,交給 deps.Runner(nil = InProcessRunner)執行工具。
// 交給 runner 的 ctx 包一層 Limits.ToolTimeoutMs 的逾時(0 = 不准執行)。runner 返回後只看 ctx 判斷:
// 外層 ctx(這輪)已結束 → abortedText;只有逾時那層到期 → toolTimeout,timedOut 為 true。
// 工具剛好在到期時成功返回也一樣當逾時,判斷才不會看誰先到。
// http 只給宣告 EffectsNetwork 的工具,其他工具拿 deniedHTTP:讀寫檔案的工具不能自己把內容送出去。
// fs 只給宣告 EffectsFSRead、EffectsFSWrite、EffectsFS 的工具;其他工具(含 EffectsExec)拿 deniedFS(不是 nil:nil 會 panic)。
// write 只給 EffectsFSWrite、EffectsFS 的工具,而且 Execute 一返回(含 panic)、或 runTool 因中止、逾時先放棄 runner,就撤銷:
// 同意只涵蓋這一次呼叫,工具把 tc.Write 留到之後再用也寫不進去。撤銷就是 ToolRun.Done。
func runTool(ctx context.Context, deps ToolExecDeps, def entity.ToolDef, args map[string]any) (res RunResult, timedOut bool) {
	agent, http, fs, write := deps.AgentID, deps.HTTP, deps.FS, deps.Write
	// abortedAtEnd:撤銷當下 turn 已中止。撤銷前先記下,之後的寫入才分得出「中止」與「事後偷用」。
	// 撤銷只做一次:Execute 一返回(含 panic)就撤銷,runTool 先因中止、逾時返回時也撤銷,先到的決定原因
	var revoked, abortedAtEnd atomic.Bool
	revoke := sync.OnceFunc(func() {
		abortedAtEnd.Store(ctx.Err() != nil)
		revoked.Store(true)
	})
	defer revoke()
	defer func() {
		if r := recover(); r != nil {
			res, timedOut = RunResult{Failed: true, Msg: fmt.Sprint(r)}, false
		}
	}()
	execArgs, err := entity.CloneJSON(args)
	if err != nil {
		return RunResult{Failed: true, Msg: err.Error(), NotRun: true}, false
	}
	// 規則、稽核寫入這些同步步驟期間可能已中止:這時不開始執行,有副作用的工具才不會在中止後動手
	if ctx.Err() != nil {
		return RunResult{Failed: true, Msg: abortedText, NotRun: true}, false
	}
	tctx, cancel := context.WithTimeout(ctx, msDuration(deps.Policy.Limits.ToolTimeoutMs))
	defer cancel()
	// ToolTimeoutMs 是 0:不准執行。不能只看 tctx:外層 deadline 已過但計時器還沒觸發時,WithTimeout 回的是還活著的 ctx
	if deps.Policy.Limits.ToolTimeoutMs == 0 || tctx.Err() != nil {
		// 外層在上面的檢查之後、WithTimeout 前後剛好結束:tctx 也結束了,但這是中止,不是逾時
		if ctx.Err() != nil {
			return RunResult{Failed: true, Msg: abortedText, NotRun: true}, false
		}
		return RunResult{Failed: true, Msg: toolTimeout, NotRun: true}, true
	}
	// 資源上限是 0 也是不准執行,沒有沙箱時一樣
	zero := ""
	switch 0 {
	case deps.Policy.Limits.ToolMemoryMB:
		zero = LimitMemory
	case deps.Policy.Limits.ToolProcesses:
		zero = LimitProcesses
	}
	if zero != "" {
		res = limited(zero)
		res.NotRun = true
		return res, false
	}
	if def.Effects != entity.EffectsNetwork {
		http = deniedHTTP
	}
	if def.Effects != entity.EffectsFSRead && def.Effects != entity.EffectsFSWrite && def.Effects != entity.EffectsFS {
		fs = deniedFS
	}
	if def.Effects != entity.EffectsFSWrite && def.Effects != entity.EffectsFS {
		write = deniedWrite
	}
	// 擋下時的稽核要記是哪個 agent 的哪個工具:名稱由這裡綁進 ctx,工具傳進來的 ctx 帶什麼都會被蓋掉。
	// 要注入金鑰的主機也一樣,只看註冊時的 def.HTTPAuth(nil 也蓋掉工具自己塞的)
	toolHTTP, toolFS, toolWrite := http, fs, write
	http = func(c context.Context, url string, o entity.HTTPOptions) (entity.HTTPResponse, error) {
		return toolHTTP(entity.WithHTTPAuth(entity.WithCaller(c, agent, def.Name, deps.Turn), def.HTTPAuth), url, o)
	}
	fs = func(c context.Context, path string) (string, error) {
		return toolFS(entity.WithCaller(c, agent, def.Name, deps.Turn), path)
	}
	// 有效期看撤銷旗標、這次呼叫的 turn ctx 與工具逾時,不只看工具傳進來的 ctx(工具可以傳 context.Background())。
	// 正常返回後才撤銷 → ErrRevoked(turn 結束後 ctx 也會被取消,不能讓取消錯誤蓋掉這個可疑訊號);
	// 因中止而撤銷 → 回取消錯誤,一般的中止不記成 revoked。逾時後撤銷前的空檔也寫不進去
	valid := func() error {
		if revoked.Load() && !abortedAtEnd.Load() {
			return entity.ErrRevoked
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return tctx.Err()
	}
	write = func(c context.Context, path, content string) error {
		return toolWrite(entity.WithValidity(entity.WithCaller(c, agent, def.Name, deps.Turn), valid), path, content)
	}
	runner := deps.Runner
	if runner == nil {
		runner = InProcessRunner()
	}
	// 主機呼叫不用 runner 給的 ctx,所以撤銷時一起取消:runner 之後可能還要花一段時間清理
	hctx, stopHost := context.WithCancel(tctx)
	defer stopHost()
	res = runner.Run(tctx, ToolRun{Agent: agent, Turn: deps.Turn, Def: def, Args: execArgs, Ctx: entity.ToolCtx{
		HTTP: http, FS: fs, Write: write, Host: hostFunc(hctx, deps, def, args),
		ReadDirs: slices.Clone(deps.Policy.ReadDirs), WriteDirs: slices.Clone(deps.Policy.WriteDirs),
	}, Done: func() { revoke(); stopHost() }, MemoryMB: deps.Policy.Limits.ToolMemoryMB, Processes: deps.Policy.Limits.ToolProcesses})
	res.NotRun = false // 交給 runner 就算執行過,runner 自己說沒有也不算
	switch {
	case ctx.Err() != nil:
		return RunResult{Failed: true, Msg: abortedText}, false
	case tctx.Err() != nil:
		return RunResult{Failed: true, Msg: toolTimeout}, true
	case res.Limit != "":
		return limited(res.Limit), false
	}
	return res, false
}

// ExecuteToolCall 執行一個工具呼叫,永遠回一則 toolResult(不 panic)。
func ExecuteToolCall(ctx context.Context, call entity.Part, deps ToolExecDeps) (res ToolExecResult) {
	name, id, args, agent := call.Name, call.ID, call.Args, deps.AgentID
	notRun := true // 交給 runTool 之前都是沒執行
	result := func(text string, isError bool) entity.Message {
		return entity.Message{
			Role: entity.RoleToolResult, ToolCallID: id, ToolName: name,
			Content: []entity.Part{{Type: entity.PartText, Text: text}},
			IsError: isError, Privacy: deps.Privacy, Ts: time.Now().UnixMilli(), NotRun: notRun,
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
		gate = entity.CheckToolCall(agent, name, ruleArgs, deps.Policy, deps.Budget, deps.Privacy, deps.Past)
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
		ok, by, reason := askConsent(ctx, deps, def, args)
		if reason == "" && !ok {
			return ToolExecResult{Message: result(abortedText, true)}
		}
		if !ok {
			write(entity.AuditEvent{Kind: "consent_denied", Tool: name, Args: auditArgs, Reason: reason, Agent: agent, By: by})
			return blocked(reason, false)
		}
		if !write(entity.AuditEvent{Kind: "consent_granted", Tool: name, Args: auditArgs, Agent: agent, By: by}) {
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
	notRun = false // runTool 出乎意料地 panic 時當成執行過
	out, timedOut := runTool(ctx, deps, def, args)
	notRun = out.NotRun
	if timedOut {
		write(entity.AuditEvent{Kind: "tool_timeout", Tool: name, Agent: agent})
	}
	if out.Limit != "" {
		write(entity.AuditEvent{Kind: "tool_limit", Tool: name, Reason: out.Limit, Agent: agent})
	}
	j, isError, rawDetails := out.Content, out.IsError, out.Details // runner 已序列化 Content、JSON 正規化 Details
	if out.Failed {
		j, _ = entity.Stringify(errContent{Error: out.Msg})
		isError, rawDetails = true, nil
	}

	// ⑤ 金鑰值與機密遮蔽(都依原文判斷) → 截斷 → 不可信包裝。金鑰值不算進遮蔽計數
	secrets := entity.SecretReplacerWithForm(deps.Secrets, jsonEscaped)
	red, n := entity.RedactWith(string(j), secrets)
	if n > 0 {
		write(entity.AuditEvent{Kind: "redacted", Tool: name, Count: &n, Agent: agent})
	}
	text := entity.WrapUntrusted(name, truncateBytes(red, deps.Policy.Limits.ToolResultBytes))
	var details any
	if !isError {
		details = redactDetails(rawDetails, secrets)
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

// textOnly 丟掉遮蔽計數,只留字串。
func textOnly(s string, _ int) string { return s }
