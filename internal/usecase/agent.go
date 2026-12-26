package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 組裝一個 agent(spec §6.4)。一個 agent 一份遮蔽集合、數字帳本、額度、事件;同時只跑一輪。

// LimitsOptions 是 entity.Limits 的逐欄選填版:nil = 用 entity.DefaultLimits。
// 0 是有效值(例如 PerTurn 0 = 不准呼叫工具),所以用指標。PerTool 的值必須是非負整數。
type LimitsOptions struct {
	PerTurn              *int
	PerSession           *int
	TokensPerSession     *int // nil = 不限制(沒有預設值)
	PerTool              map[string]int
	TurnTimeoutMs        *int
	MaxOutputTokens      *int
	ToolResultBytes      *int
	MaxModelCallsPerTurn *int
	ConsentTimeoutMs     *int
	ToolTimeoutMs        *int
	HostCallsPerTool     *int
	ToolMemoryMB         *int
	ToolProcesses        *int
}

// PolicyOptions 是 entity.Policy 的全選填版。
// Tools 為 nil = 全部已註冊工具(依 AgentOptions.Tools 的順序);非 nil 只能是子集(空切片 = 不開任何工具)。
// AuditFailure 只收 ""、"halt"、"warn";打錯字不會悄悄降成 warn,建立時就回錯。
//
// ReadDirs 是 ToolCtx.FS 能讀的資料夾:絕對路徑、Clean 過、不是根目錄、存在的資料夾,否則建立時回錯。
// WriteDirs 是 ToolCtx.Write 能寫的資料夾,規則同 ReadDirs。
// Exec 是 EffectsExec 的工具能執行的檔案;只經 NewAgent 的 newRunner 參數交給 runner。
// Confirm 回 true 的呼叫要先經 AgentOptions.Consent 同意;EffectsFSWrite、EffectsFS、EffectsExec 的工具一律要問。
type PolicyOptions struct {
	Tools        []string
	Hosts        []string
	ReadDirs     []string
	WriteDirs    []string
	Exec         []string
	Confirm      func(name string, args map[string]any) bool
	Limits       LimitsOptions
	Rules        []entity.ToolRule
	AuditFailure string
	PublicReason func(tool, reason string, cap bool) string
}

// AgentOptions 是建立 agent 的選項。
//
// 併發:同一個 Agent 同時只跑一輪,但下面這些 hook 可能被不同 goroutine 同時呼叫,必須能併發使用:
// Audit(AuditSink.Write)、Masking.Snapshot、Rewrite(ContentRewrite)、各 provider 的 Stream、Consent。
// Consent 每次呼叫依序進行,但逾時或中止後被放棄的那次可能還在跑,下一次呼叫(甚至下一輪)又呼叫它;
// 它拿到的 ctx 在框架不再等時取消,應該看 ctx 盡快返回,否則 goroutine 會累積。
// Masking.HideResult 也會交給複核(Ask)的送出管線;目前複核請求不含工具結果,實際不會在那裡被呼叫,保守起見也當成可能併發。
// (repository.NewFileAudit 已上鎖。)
//
// 時序:中止(Abort、Prompt 的 ctx 取消、Dispose)或逾時後,Prompt 馬上返回,不等不理會 ctx 的工作。
// 這時還在跑的工具 Execute、驗證器(Verifiers)與它的 Ask 成了被放棄的 goroutine:它們自己回來之前仍會繼續跑,
// 所以在 Prompt 返回之後(甚至下一輪進行中)仍可能呼叫上面那些 hook。它們的結果一律丟掉,寫不進對話紀錄、
// 遮蔽集合、數字帳本與額度。工具與驗證器應該尊重 ctx 盡快返回。
//
// 其他 hook(System、LeakSources、Masking.Collect、Policy.Rules、Policy.Confirm、Policy.PublicReason、listener、TurnTimeout)
// 只在這輪自己的 goroutine 上同步呼叫;它們卡住,這輪就卡住。
// 這些 hook 不可以同步呼叫 Prompt:新的那輪排在自己這輪後面,兩邊互等。
// 要接著問就用 go a.Prompt(ctx, ...);萬一同步呼叫了,只有那個 Prompt 的 ctx 被取消或 Dispose 才放得開。
type AgentOptions struct {
	// Name 是 agent 名稱,寫進稽核、事件、ConsentRequest 與 HostCallInfo;"" = "main"。規則同工具名稱。
	Name            string
	Providers       []LLMProvider
	InitialProvider string // "" = Providers[0]
	System          func() string
	Tools           []entity.ToolDef
	Policy          PolicyOptions
	Audit           entity.AuditSink // nil = entity.NullAudit()
	Masking         *Masking
	Rewrite         ContentRewrite
	Verifiers       []Verifier
	// LeakSources 是外洩檢查的比對來源;nil = 系統提示詞。
	LeakSources func() []string
	// LeakAllow 每一句都要過 ValidateLeakAllow。
	LeakAllow []string
	// TurnTimeout 依 provider 決定這輪的逾時;nil 或回 ≤ 0 = Policy.Limits.TurnTimeoutMs。
	TurnTimeout func(ProviderInfo) time.Duration
	// Restore 還原額度;壞值(含零值 BudgetState)一律當成整個 session 用完(entity.NewBudget)。
	Restore *entity.BudgetState
	// NumberUnits 是自訂單位,遮蔽與 NumberVerifier 共用;不合法 NewAgent 回錯。
	NumberUnits []entity.NumberUnit
	// Consent 是使用者同意的 hook:EffectsFSWrite、EffectsFS、EffectsExec 的工具每次呼叫、Policy.Confirm 回 true 的呼叫都要它回 ConsentAnswer{OK: true, By: 核准者} 與 nil 才執行。
	// 需要同意時 Consent 與 Audit 都必填,否則 NewAgent 回錯。
	Consent entity.ConsentFunc
	// Session 是 Agent.Save 的存檔;nil = 不還原。非 nil 但壞掉(含長度 0)時不回錯:紀錄清空、額度用完、
	// 嘗試寫 session_restore_failed(寫入失敗不影響結果,契約 session-restore)。與 Restore 互斥。
	Session []byte
	// SessionKey 是存檔的 HMAC-SHA512 金鑰,至少 entity.SessionKeyMin bytes;會被複製。給了就要給 Audit。
	SessionKey []byte
	// HostCalls 登記在父 process 執行、讓工具經 tc.Host 呼叫的函式(契約 host-call)。
	// 名稱要符合工具名的規則;Parameters 規則同工具 schema;Run 必填,而且必須能併發。
	HostCalls map[string]entity.HostCall
	// HTTPHeaders 以主機為鍵,是宣告了 ToolDef.HTTPAuth 的工具經 tc.HTTP 連到該主機時由父 process 注入的 header(契約 tool-http-auth)。
	// 每個值都加進機密遮蔽:回應交給工具前、工具結果送進模型前都換成 [REDACTED]。
	HTTPHeaders map[string]map[string]string
}

// ProviderInfo 是目前 provider 的公開資訊;不交出 Stream。
type ProviderInfo struct {
	Name          string
	Model         string
	Privacy       entity.Privacy
	ContextWindow int
	MaxTokens     int
}

func infoOf(p LLMProvider) ProviderInfo {
	return ProviderInfo{Name: p.Name(), Model: p.Model(), Privacy: p.Privacy(), ContextWindow: p.ContextWindow(), MaxTokens: p.MaxTokens()}
}

// 名稱會插進 <untrusted-data tool="..."> 標記,只收安全字元
var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

var errDisposed = errors.New("agent 已停用")

func checkTools(defs []entity.ToolDef) (map[string]entity.ToolDef, error) {
	tools := map[string]entity.ToolDef{}
	for _, t := range defs {
		if !toolName.MatchString(t.Name) {
			j, _ := entity.Stringify(t.Name)
			return nil, fmt.Errorf("工具名不合法:%s", j)
		}
		if _, dup := tools[t.Name]; dup {
			return nil, fmt.Errorf("工具名重複:%s", t.Name)
		}
		switch t.Effects {
		case entity.EffectsNone, entity.EffectsNetwork, entity.EffectsFSRead, entity.EffectsFSWrite, entity.EffectsFS, entity.EffectsExec:
		default:
			return nil, fmt.Errorf("工具 %s 的 effects 無法辨識", t.Name)
		}
		if _, err := entity.CompileSchema(t.Parameters); err != nil {
			return nil, fmt.Errorf("工具 %s 的 %w", t.Name, err)
		}
		// 深複製:之後改呼叫端的 map / 切片,改不到驗證與稽核(執行時每次照這份重新編譯 schema)
		params, err := entity.CloneJSON(t.Parameters)
		if err != nil {
			return nil, fmt.Errorf("工具 %s 的 schema 無法複製:%w", t.Name, err)
		}
		t.Parameters, t.AuditArgs, t.HostCalls, t.HTTPAuth = params, slices.Clone(t.AuditArgs), slices.Clone(t.HostCalls), slices.Clone(t.HTTPAuth)
		tools[t.Name] = t
	}
	return tools, nil
}

// checkPlatform:fs、exec 工具只能在沙箱裡跑;runner 不是沙箱(沒有沙箱的平台)就拒絕。
func checkPlatform(defs []entity.ToolDef, sandboxed bool) error {
	for _, t := range defs {
		if !sandboxed && (t.Effects == entity.EffectsFS || t.Effects == entity.EffectsExec) {
			return errors.New("這個平台沒有沙箱，不支援 fs/exec 工具")
		}
	}
	return nil
}

// checkHTTPHeaders 檢查並深複製 AgentOptions.HTTPHeaders,主機鍵照 Policy.Hosts 的比對方式轉小寫;回複本與所有金鑰值。
// 依主機排序處理,錯誤訊息與正規化後撞鍵的結果才固定。
func checkHTTPHeaders(headers map[string]map[string]string, hosts []string, defs []entity.ToolDef) (map[string]map[string]string, []string, error) {
	allowed := map[string]bool{}
	for _, h := range hosts {
		allowed[strings.ToLower(h)] = true
	}
	out := map[string]map[string]string{}
	var secrets []string
	for _, h := range slices.Sorted(maps.Keys(headers)) {
		k := strings.ToLower(h)
		if !allowed[k] {
			return nil, nil, fmt.Errorf("httpHeaders 的主機不在 policy.hosts:%s", h)
		}
		// 正規化後撞名不默默合併:哪個值會送出不能看 map 順序
		if out[k] != nil {
			return nil, nil, fmt.Errorf("httpHeaders 的主機重複:%s", h)
		}
		out[k] = map[string]string{}
		names := map[string]bool{}
		for _, name := range slices.Sorted(maps.Keys(headers[h])) {
			v := headers[h][name]
			// 訊息不帶值:值是金鑰
			if !headerToken(name) {
				return nil, nil, fmt.Errorf("httpHeaders 的 header 名稱不合法:%s %q", h, name)
			}
			if names[strings.ToLower(name)] {
				return nil, nil, fmt.Errorf("httpHeaders 的 header 重複:%s %s", h, name)
			}
			if strings.ContainsAny(v, "\r\n\x00") {
				return nil, nil, fmt.Errorf("httpHeaders 的 header 值不合法:%s %s", h, name)
			}
			// net/http 送出前會修剪頭尾空白;存修剪後的值,對方回顯時才遮得到
			v = strings.Trim(v, " \t")
			names[strings.ToLower(name)] = true
			out[k][name] = v
			secrets = append(secrets, v)
		}
	}
	for _, t := range defs {
		if len(t.HTTPAuth) > 0 && t.Effects != entity.EffectsNetwork {
			return nil, nil, fmt.Errorf("工具 %s 有 httpAuth,effects 必須是 network", t.Name)
		}
		for _, h := range t.HTTPAuth {
			if _, ok := out[strings.ToLower(h)]; !ok {
				return nil, nil, fmt.Errorf("工具 %s 的 httpAuth 主機沒有設定 header:%s", t.Name, h)
			}
		}
	}
	return out, secrets, nil
}

// headerToken:header 名稱是 RFC 9110 的 token(非空,只含英數與 !#$%&'*+-.^_`|~)。
func headerToken(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

// maxLimit 是 2^53-1(Number.isSafeInteger 的上限)。
const maxLimit = 1<<53 - 1

// limit:nil 用預設;負數或超過 2^53-1 拒絕建立(比較才不會永遠是 false 而 fail open)。
func limit(name string, v *int, d int) (int, error) {
	if v == nil {
		return d, nil
	}
	if *v < 0 || *v > maxLimit {
		return 0, fmt.Errorf("policy.limits.%s 必須是非負整數:%d", name, *v)
	}
	return *v, nil
}

func checkLimits(l LimitsOptions) (entity.Limits, error) {
	d := entity.DefaultLimits()
	out := entity.Limits{PerTool: map[string]int{}}
	for _, k := range slices.Sorted(maps.Keys(l.PerTool)) {
		v := l.PerTool[k]
		n, err := limit("perToolPerTurn."+k, &v, 0)
		if err != nil {
			return out, err
		}
		out.PerTool[k] = n
	}
	if l.TokensPerSession != nil {
		n, err := limit("tokensPerSession", l.TokensPerSession, 0)
		if err != nil {
			return out, err
		}
		out.TokensPerSession = &n
	}
	var err error
	for _, f := range []struct {
		name string
		v    *int
		d    int
		dst  *int
	}{
		{"perTurn", l.PerTurn, d.PerTurn, &out.PerTurn},
		{"perSession", l.PerSession, d.PerSession, &out.PerSession},
		{"turnTimeoutMs", l.TurnTimeoutMs, d.TurnTimeoutMs, &out.TurnTimeoutMs},
		{"maxOutputTokens", l.MaxOutputTokens, d.MaxOutputTokens, &out.MaxOutputTokens},
		{"toolResultBytes", l.ToolResultBytes, d.ToolResultBytes, &out.ToolResultBytes},
		{"maxModelCallsPerTurn", l.MaxModelCallsPerTurn, d.MaxModelCallsPerTurn, &out.MaxModelCallsPerTurn},
		{"consentTimeoutMs", l.ConsentTimeoutMs, d.ConsentTimeoutMs, &out.ConsentTimeoutMs},
		{"toolTimeoutMs", l.ToolTimeoutMs, d.ToolTimeoutMs, &out.ToolTimeoutMs},
		{"hostCallsPerTool", l.HostCallsPerTool, d.HostCallsPerTool, &out.HostCallsPerTool},
		{"toolMemoryMB", l.ToolMemoryMB, d.ToolMemoryMB, &out.ToolMemoryMB},
		{"toolProcesses", l.ToolProcesses, d.ToolProcesses, &out.ToolProcesses},
	} {
		if *f.dst, err = limit(f.name, f.v, f.d); err != nil {
			return out, err
		}
	}
	return out, nil
}

// msDuration:毫秒轉 Duration,超過 int64 奈秒的上限就飽和(2^53-1 ms 會溢位)。
func msDuration(ms int) time.Duration {
	if int64(ms) > math.MaxInt64/int64(time.Millisecond) {
		return math.MaxInt64
	}
	return time.Duration(ms) * time.Millisecond
}

// qitem 是佇列的一格:wake 非 nil = 一輪(輪到時關閉);否則是切換 provider。
type qitem struct {
	wake chan struct{}
	to   LLMProvider
}

// Agent 是一個 agent。所有方法都可以併發呼叫。只能用 NewAgent(cuirass.New)建立:零值不能用(例如 On 會 panic)。
type Agent struct {
	providers   []LLMProvider
	deps        TurnDeps // 每輪複製一份,填上 Provider 與 TurnTimeout
	turnTimeout func(ProviderInfo) time.Duration
	runID       string

	mu       sync.Mutex
	current  LLMProvider
	history  []entity.Message
	queue    []*qitem // 排隊中 + 執行中;頭一格永遠是正在跑(或剛被叫醒)的輪,切換一到頭就套用
	cancel   context.CancelFunc
	closeFS  func() error // 關閉 ReadDirs、WriteDirs 釘住的資料夾;Dispose 時呼叫一次
	disposed bool
	turns    int           // 已開始的輪數
	done     chan struct{} // Dispose 時關閉:放掉排隊中的 Prompt

	sessionKey []byte // Save 用;nil = 不能存檔
}

// NewAgent 檢查設定並組裝 agent;錯誤訊息是固定字串。
//
// newClient 依白名單建工具用的 HTTP client(由根套件傳 repository.NewHTTPClient;usecase 不呼叫實作)。
// headers 是正規化(主機鍵小寫)後的 HTTPHeaders 複本:ctx 的 HTTPAuthFrom 含該主機才注入,回應裡的值交出前換成 [REDACTED]。
// 擋下的連線要寫進 audit(egress_block)。nil 回錯,絕不退化成沒有白名單。
//
// newFS 依 Policy.ReadDirs 建工具用的唯讀檔案 reader(由根套件傳 repository.NewFSReader),回 reader 與關閉函式;
// ReadDirs 不合法時回錯,NewAgent 照樣回錯。擋下的讀檔要寫進 audit(fs_block)。nil 回錯。
//
// newWrite 依 Policy.WriteDirs 建工具用的檔案 writer(由根套件傳 repository.NewFSWriter),規則同 newFS。nil 回錯。
//
// newRunner 依 Policy.Exec 建執行工具的 runner(根套件依編譯目標選),拿到的 exec 是複本。nil 回錯。
// 其他檢查都過、資料夾開好之後才呼叫;Tools 為空時不呼叫(不建 runner、不檢查 Policy.Exec)。
// runner 的 Sandboxed() 是 false 時,有 fs、exec 工具就回錯。
func NewAgent(
	o AgentOptions,
	newClient func(hosts []string, headers map[string]map[string]string, audit entity.AuditSink) entity.HTTPClient,
	newFS func(dirs []string, audit entity.AuditSink) (entity.FSReader, func() error, error),
	newWrite func(dirs []string, audit entity.AuditSink) (entity.FSWriter, func() error, error),
	newRunner func(exec []string, audit entity.AuditSink) (ToolRunner, error),
) (*Agent, error) {
	if newClient == nil {
		return nil, errors.New("缺少 HTTP client 工廠")
	}
	if newFS == nil {
		return nil, errors.New("缺少檔案 reader 工廠")
	}
	if newWrite == nil {
		return nil, errors.New("缺少檔案 writer 工廠")
	}
	if newRunner == nil {
		return nil, errors.New("缺少工具 runner 工廠")
	}
	name := o.Name
	if name == "" {
		name = "main"
	}
	if !toolName.MatchString(name) {
		return nil, fmt.Errorf("agent 名稱不合法:%q", name)
	}
	tools, err := checkTools(o.Tools)
	if err != nil {
		return nil, err
	}
	hostCalls, err := checkHostCalls(o.HostCalls, o.Tools)
	if err != nil {
		return nil, err
	}
	p := o.Policy
	limits, err := checkLimits(p.Limits)
	if err != nil {
		return nil, err
	}
	if err := entity.ValidateUnits(o.NumberUnits); err != nil {
		return nil, fmt.Errorf("number_units:%w", err)
	}
	active := slices.Clone(p.Tools)
	if p.Tools == nil {
		for _, t := range o.Tools {
			active = append(active, t.Name)
		}
	}
	for _, n := range active {
		if _, ok := tools[n]; !ok {
			return nil, fmt.Errorf("policy.tools 含未註冊的工具:%s", n)
		}
	}
	policy := entity.Policy{
		Tools: active, Hosts: slices.Clone(p.Hosts), ReadDirs: slices.Clone(p.ReadDirs), WriteDirs: slices.Clone(p.WriteDirs), Exec: slices.Clone(p.Exec),
		Rules: slices.Clone(p.Rules), Limits: limits, AuditFailure: p.AuditFailure, PublicReason: p.PublicReason, Confirm: p.Confirm,
	}
	httpHeaders, secrets, err := checkHTTPHeaders(o.HTTPHeaders, policy.Hosts, o.Tools)
	if err != nil {
		return nil, err
	}
	// 需要同意卻沒人能問、或同意了卻記不下來:建立時就失敗,不留到執行時才每次拒絕
	needConsent := p.Confirm != nil
	for _, t := range tools {
		needConsent = needConsent || t.Effects == entity.EffectsFSWrite || t.Effects == entity.EffectsFS || t.Effects == entity.EffectsExec
	}
	if needConsent && o.Consent == nil {
		return nil, errors.New("有 fs-write、fs、exec 工具或 policy.confirm 時,consent 必填")
	}
	if needConsent && o.Audit == nil {
		return nil, errors.New("有 fs-write、fs、exec 工具或 policy.confirm 時,audit 必填(同意要留紀錄)")
	}

	if len(o.Providers) == 0 {
		return nil, errors.New("至少要有一個 provider")
	}
	names := map[string]bool{}
	for i, pr := range o.Providers {
		if pr == nil {
			return nil, fmt.Errorf("providers[%d] 是 nil", i)
		}
		if names[pr.Name()] {
			return nil, fmt.Errorf("provider 名稱重複:%s", pr.Name())
		}
		names[pr.Name()] = true
	}
	a := &Agent{providers: slices.Clone(o.Providers), turnTimeout: o.TurnTimeout, done: make(chan struct{})}
	a.current = o.Providers[0]
	if o.InitialProvider != "" {
		if a.current = a.find(o.InitialProvider); a.current == nil {
			return nil, fmt.Errorf("找不到 provider:%s", o.InitialProvider)
		}
	}
	// 其他檢查
	if o.System == nil {
		return nil, errors.New("system 必填")
	}
	if err := ValidateLeakAllow(o.LeakAllow); err != nil {
		return nil, err
	}
	switch p.AuditFailure {
	case "", "halt", "warn":
	default:
		return nil, fmt.Errorf(`policy.auditFailure 只能是 "halt" 或 "warn"(或不填):%q`, p.AuditFailure)
	}

	// session 存檔的設定錯誤:回錯。存檔本身壞掉不回錯(下面 fail closed)
	switch {
	case o.SessionKey != nil && len(o.SessionKey) < entity.SessionKeyMin: // 空 slice 也擋([]byte(os.Getenv) 沒設)
		return nil, errors.New("sessionKey 至少 32 bytes")
	case o.Session != nil && len(o.SessionKey) == 0:
		return nil, errors.New("有 session 時 sessionKey 必填")
	case o.Session != nil && o.Restore != nil:
		return nil, errors.New("session 與 restore 不能同時給")
	case o.SessionKey != nil && o.Audit == nil:
		// 用金鑰判定:第一次啟動(還沒有存檔)就擋,不讓人到第二次啟動才想拿掉存檔
		return nil, errors.New("有 sessionKey 時 audit 必填(還原失敗要留紀錄)")
	}

	audit := o.Audit
	if audit == nil {
		audit = entity.NullAudit()
	}
	a.runID = newRunID()
	audit = &runAudit{next: audit, run: a.runID, agent: name}
	leakSources := o.LeakSources
	if leakSources == nil {
		system := o.System
		leakSources = func() []string { return []string{system()} }
	}
	var masking Masking
	if o.Masking != nil {
		masking = *o.Masking
	}
	// 檢查都過了才開:前面任何檢查失敗都不會留下開著的資料夾
	fsRead, closeFS, err := newFS(policy.ReadDirs, audit)
	if err != nil {
		return nil, err
	}
	fsWrite, closeWrite, err := newWrite(policy.WriteDirs, audit)
	if err != nil {
		_ = closeFS()
		return nil, err
	}
	a.closeFS = func() error { return errors.Join(closeFS(), closeWrite()) }
	// 其他檢查都過、資料夾也開好了才建 runner(沙箱 runner 會試跑 locker,沒有沙箱的平台會寫 sandbox_unavailable);
	// 之後失敗就關掉已開的資料夾。Tools 為空時不建 runner、不檢查 Policy.Exec
	runner := InProcessRunner()
	if len(tools) > 0 {
		r, err := newRunner(slices.Clone(policy.Exec), audit)
		// 工廠回 (nil, nil) 不能悄悄退回同一個 process 跑(ToolExecDeps.Runner nil 的意思):那等於繞過沙箱
		if err == nil && r == nil {
			err = errors.New("工具 runner 工廠沒有回傳 runner")
		}
		if err == nil {
			err = checkPlatform(o.Tools, r.Sandboxed())
		}
		if err != nil {
			_ = a.closeFS()
			return nil, err
		}
		runner = r
	}
	a.sessionKey = bytes.Clone(o.SessionKey)
	restore, maskSet, book := o.Restore, entity.NewMaskSet(), entity.NewNumberBook(entity.DefaultNumberBookMax)
	failReason := ""
	if o.Session != nil {
		st, why := entity.DecodeSession(a.sessionKey, o.Session)
		if why == "" {
			a.history, restore, maskSet, book = st.Messages, &st.Budget, st.Mask, st.Book
		} else {
			// 鎖死:不經公開的 Restore,直接給用完的狀態(NewBudget 遇到 Exhausted 就鎖)
			failReason, restore = why, &entity.BudgetState{Exhausted: true, Turn: map[string]entity.TurnState{}}
		}
	}
	a.deps = TurnDeps{
		AgentID: name, System: o.System, LeakSources: leakSources, LeakAllow: slices.Clone(o.LeakAllow),
		Tools: tools, Policy: policy, Budget: entity.NewBudget(limits, restore), Audit: audit, Emit: &Emitter{},
		HTTP: newClient(policy.Hosts, httpHeaders, audit), FS: fsRead, Write: fsWrite, Consent: o.Consent,
		MaskSet: maskSet, Masking: masking, Rewrite: o.Rewrite, Verifiers: slices.Clone(o.Verifiers),
		NumberBook: book, Units: slices.Clone(o.NumberUnits), Runner: runner,
		HostCalls: hostCalls, Secrets: secrets,
	}
	if failReason != "" {
		// 稽核寫不進去(含 panic)也不改變結果:已經鎖死了
		_ = try(func() error {
			audit.Write(entity.AuditEvent{Kind: "session_restore_failed", Reason: failReason})
			return nil
		})
	}
	return a, nil
}

func (a *Agent) find(name string) LLMProvider {
	for _, p := range a.providers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// Prompt 跑一輪;同時只跑一輪,其餘依呼叫順序排隊。阻塞到這輪結束。
// 排隊中(還沒輪到)ctx 被取消 → 不跑,回 ctx.Err();排隊中 Dispose → 回「agent 已停用」(裁決 G21,不會跑那一輪)。
// 已經輪到才取消,這輪照跑、以 aborted 結束。
// 只有設定或 hook 出錯(含 TurnTimeout panic)、排隊中被取消才回 error;這輪怎麼結束看 turn_end 事件。
//
// listener 等 hook 在這輪自己的 goroutine 上同步呼叫:在裡面同步呼叫 Prompt 會排在自己這輪後面而卡住
// (直到那個 Prompt 的 ctx 被取消或 Dispose)。要接著問就用 go a.Prompt(...)。
func (a *Agent) Prompt(ctx context.Context, text string) error {
	a.mu.Lock()
	if a.disposed {
		a.mu.Unlock()
		return errDisposed
	}
	it := &qitem{wake: make(chan struct{})}
	a.queue = append(a.queue, it)
	head := a.queue[0] == it
	a.mu.Unlock()
	if !head {
		var err error
		select {
		case <-it.wake:
			err = ctx.Err() // 輪到時已取消:同樣不跑
		case <-ctx.Done():
			err = ctx.Err()
		case <-a.done:
			err = errDisposed
		}
		if err != nil {
			a.leave(it)
			return err
		}
	}
	defer a.next()
	return a.runOne(ctx, text)
}

// leave:排隊中放棄。已經被叫醒(在頭一格)就照 next 出列並叫醒下一輪;否則從中間拿掉,前後的切換順序不變。
func (a *Agent) leave(it *qitem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.Index(a.queue, it)
	if i == 0 {
		a.nextLocked()
		return
	}
	a.queue = slices.Delete(a.queue, i, i+1)
}

// next:自己(頭一格)出列,套用緊接著的切換,叫醒下一輪。
func (a *Agent) next() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextLocked()
}

func (a *Agent) nextLocked() {
	a.queue[0] = nil
	a.queue = a.queue[1:]
	for len(a.queue) > 0 && a.queue[0].wake == nil {
		a.current = a.queue[0].to
		a.queue[0] = nil
		a.queue = a.queue[1:]
	}
	if len(a.queue) > 0 {
		close(a.queue[0].wake)
	}
}

func (a *Agent) runOne(ctx context.Context, text string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	a.mu.Lock()
	if a.disposed {
		a.mu.Unlock()
		return errDisposed
	}
	provider := a.current
	history := slices.Clip(a.history)
	tctx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.turns++
	turn := a.turns
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		a.cancel = nil
		a.mu.Unlock()
	}()

	deps := a.deps
	deps.Turn = turn
	deps.Provider = func() LLMProvider { return provider }
	deps.TurnTimeout = msDuration(deps.Policy.Limits.TurnTimeoutMs)
	if a.turnTimeout != nil {
		if d := a.turnTimeout(infoOf(provider)); d > 0 {
			deps.TurnTimeout = d
		}
	}
	user := entity.Message{
		Role: entity.RoleUser, Content: []entity.Part{{Type: entity.PartText, Text: text}},
		Privacy: provider.Privacy(), Ts: time.Now().UnixMilli(),
	}
	// RunTurn 沒有正常回來(hook 呼叫 runtime.Goexit,或漏接的 panic):執行過的工具呼叫沒進對話紀錄。
	// 規則會看不到它們,所以停用 agent,不能再問也不能存檔
	returned := false
	defer func() {
		if !returned {
			a.Dispose()
		}
	}()
	res, err := RunTurn(tctx, history, user, deps)
	returned = true
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.history = append(a.history, res.Messages...)
	a.mu.Unlock()
	return nil
}

// Abort 只中止目前這輪;排隊中的照跑,之後可續用。沒有輪在跑時什麼都不做。
func (a *Agent) Abort() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// SetProvider 在輪與輪之間生效:閒置時立刻換,否則排進佇列(排在它之前的輪仍用舊的)。找不到回 false。
func (a *Agent) SetProvider(name string) bool {
	next := a.find(name)
	if next == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.queue) == 0 {
		a.current = next
	} else {
		a.queue = append(a.queue, &qitem{to: next})
	}
	return true
}

// Provider 回目前 provider 的資訊(輪中切換時仍是這輪用的那個)。
func (a *Agent) Provider() ProviderInfo {
	a.mu.Lock()
	p := a.current
	a.mu.Unlock()
	return infoOf(p)
}

// On 訂閱事件;回傳取消訂閱的函式。listener 收到深複本,panic 被吞掉。
func (a *Agent) On(l Listener) (off func()) { return a.deps.Emit.On(l) }

// RunID 是這個 agent 的執行編號,每次 New 都不同;稽核的 Run 就是它。還原 session 後是新編號。
func (a *Agent) RunID() string { return a.runID }

// Messages 回對話紀錄的深複本。
func (a *Agent) Messages() []entity.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out, err := entity.CloneJSON(a.history)
	if err != nil { // 紀錄裡的值都已經 JSON 來回過,實際不會發生
		return nil
	}
	return out
}

// ActiveTools 回開放給模型的工具名稱(複本)。
func (a *Agent) ActiveTools() []string { return slices.Clone(a.deps.Policy.Tools) }

// Save 回整個 session 的存檔(契約 session-restore)。沒有 SessionKey、Dispose 之後、一輪正在跑或排隊中都回錯。
// 檢查與讀取都在 a.mu 裡:Prompt 入隊也拿 a.mu,佇列為空時沒有 turn goroutine 碰 MaskSet、NumberBook
// (被放棄的驗證器只碰複本)。在 turn_end listener 裡呼叫一定回錯(那時佇列還沒清),要在 Prompt 返回後才存。
func (a *Agent) Save() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.disposed:
		return nil, errDisposed
	case len(a.sessionKey) == 0:
		return nil, errors.New("沒有 sessionKey,不能存檔")
	case len(a.queue) > 0:
		return nil, errors.New("對話進行中,不能存檔")
	}
	return entity.EncodeSession(a.sessionKey, entity.SessionState{
		Messages: a.history, Budget: a.deps.Budget.Snapshot(), Mask: a.deps.MaskSet, Book: a.deps.NumberBook,
	})
}

// Budget 回額度的快照(可存檔,之後用 AgentOptions.Restore 還原)。
func (a *Agent) Budget() entity.BudgetState { return a.deps.Budget.Snapshot() }

// Dispose 停用 agent:中止目前這輪,排隊中與之後的 Prompt 都回「agent 已停用」。可重複呼叫。
// 同時關閉 ReadDirs 釘住的資料夾:之後才呼叫 ToolCtx.FS(被放棄的工具 goroutine)回錯。
func (a *Agent) Dispose() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.disposed {
		close(a.done)
		_ = a.closeFS()
	}
	a.disposed = true
	if a.cancel != nil {
		a.cancel()
	}
}
