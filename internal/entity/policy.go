package entity

import (
	"context"
	"errors"
	"slices"
)

// Effects 是工具的副作用等級。
// fs-read / fs-write 走 ToolCtx:fs-read 只能透過 ToolCtx.FS 讀 Policy.ReadDirs 裡的一般檔案;
// fs-write 另可透過 ToolCtx.Write 寫 Policy.WriteDirs,每次呼叫都要先經 Consent 同意。兩者都不是沙箱:工具自己用 os 擋不到。
// ToolCtx.HTTP 只有 network 能用:同一個工具不能又讀寫檔案又用 ToolCtx.HTTP。
// fs / exec 只在有沙箱的平台能註冊。
type Effects string

const (
	EffectsNone    Effects = "none"
	EffectsNetwork Effects = "network"
	EffectsFSRead  Effects = "fs-read"
	EffectsFSWrite Effects = "fs-write"
	EffectsFS      Effects = "fs"
	EffectsExec    Effects = "exec"
)

type HTTPResponse struct {
	Status  int
	Headers map[string]string
	Body    string
}

type HTTPOptions struct {
	Method  string
	Headers map[string]string
	Body    string
}

// HTTPClient 由 Agent 依 policy.Hosts 建立;取消走 ctx。
type HTTPClient func(ctx context.Context, url string, opts HTTPOptions) (HTTPResponse, error)

// FSReader 讀 Policy.ReadDirs 裡的一般檔案,回整個內容(UTF-8 字串);擋下回 "blocked path"。
type FSReader func(ctx context.Context, path string) (string, error)

// FSWriter 把 content 原子地寫進 Policy.WriteDirs 裡的檔案(覆寫或新建);擋下回 "blocked path"。
type FSWriter func(ctx context.Context, path, content string) error

// HostCallInfo 是主機呼叫的來源:哪個 agent 的哪個工具、這次工具呼叫的參數。
type HostCallInfo struct {
	Agent, Tool string
	ToolArgs    map[string]any
}

// HostCall 是在主機端執行、讓沙箱裡的工具呼叫的函式;args 先依 Parameters 檢查。
type HostCall struct {
	Parameters Schema
	Run        func(ctx context.Context, call HostCallInfo, args map[string]any) (any, error)
}

// HostFunc 讓工具依名稱呼叫 ToolDef.HostCalls 宣告過的主機呼叫。
type HostFunc func(ctx context.Context, name string, args map[string]any) (any, error)

// ToolCtx 是工具執行時拿到的能力;取消走 Execute 的 ctx。
// HTTP 只有宣告 EffectsNetwork 的工具能用。
// FS 只有宣告 EffectsFSRead、EffectsFSWrite、EffectsFS 的工具能用;Write 只有 EffectsFSWrite、EffectsFS 的工具能用,
// 而且只在這次呼叫期間有效,呼叫結束就撤銷。其他工具呼叫一律回錯。
type ToolCtx struct {
	HTTP  HTTPClient
	FS    FSReader
	Write FSWriter
	// Host 呼叫 ToolDef.HostCalls 宣告過的主機呼叫。
	Host HostFunc
	// ReadDirs、WriteDirs 是 Policy.ReadDirs、Policy.WriteDirs 的深複本。
	ReadDirs, WriteDirs []string
}

// ConsentRequest 是送給 Consent hook 的同意請求;Args 是完整參數的深複本(不經 AuditArgs 過濾)。
type ConsentRequest struct {
	Agent   string
	Tool    string
	Effects Effects
	Args    map[string]any
}

// ConsentAnswer 是 Consent hook 的回答。OK 為 true 而且 By 能用才放行。
type ConsentAnswer struct {
	OK bool
	// By 是誰決定的:使用者代號,或自動規則的名稱(例如 "auto:allow-tests")。只寫進稽核。同意時必填。
	// 最長 200 個 UTF-16 code unit、單行、前後沒有空白、沒有看不見的字元、至少有一個字母或數字,而且不能是會被機密遮蔽改掉的值,例如 email。框架不驗證身分。
	By string
}

// ConsentFunc 由 app 實作:回 ConsentAnswer{OK: true, By: …} 與 nil 才放行。ctx 在框架不再等(逾時或中止)時取消。
// 可能被併發呼叫(被放棄的那次可能還在跑)。
type ConsentFunc func(ctx context.Context, req ConsentRequest) (ConsentAnswer, error)

// ToolOutput 是工具的回傳:{ content, isError, details }。Content 會先 JSON 字串化再 redact、截斷,字串也照 JSON 規則處理。
type ToolOutput struct {
	Content any
	Details any
	IsError bool
}

type ToolDef struct {
	Name, Description string
	// Parameters 註冊時強制 additionalProperties:false,不是就丟錯。
	Parameters Schema
	Effects    Effects
	Execute    func(ctx context.Context, args map[string]any, tc ToolCtx) (ToolOutput, error)
	// AuditArgs 是可寫進稽核的參數名;未列的不寫。
	AuditArgs []string
	// HostCalls 是工具能透過 ToolCtx.Host 呼叫的主機呼叫名稱。
	HostCalls []string
	// HTTPAuth 是這個工具要用哪些主機的金鑰;經 ToolCtx.HTTP 連到該主機時由框架注入,工具看不到值。只有 EffectsNetwork 的工具能設。
	HTTPAuth []string
}

// RuleCtx 是規則看得到的狀態。
type RuleCtx struct {
	Privacy   Privacy
	TurnCount func(tool string) int
	// Calls 回這個對話裡先前執行過的工具呼叫,依時間順序,跨輪、跨存檔還原都有效;不含這一次。
	// 開始執行就算,失敗、逾時、中止也算。內容固定在這次檢查當下:留著 ctx 之後再呼叫,看不到後來的。每次回一份新的複本。整理失敗回 nil,這次工具呼叫一律擋下。
	Calls func() []PastCall
}

// PastCall 是一次執行過的工具呼叫。
type PastCall struct {
	Tool string
	Args map[string]any // 深複本;舊存檔的可能沒通過 schema,取值要用 v, ok :=
	// Effects 是目前註冊的同名工具的宣告;已經沒有這個工具時是空字串,代表不知道,請當成碰過資料。
	Effects Effects
}

// ToolRule 回 block=true 就擋(reason 空字串給預設原因);只有 block=false 才放行。
type ToolRule func(name string, args map[string]any, ctx RuleCtx) (reason string, block bool)

// Limits 是各項額度;PerTool 是 perToolPerTurn。
type Limits struct {
	PerTurn    int
	PerSession int
	// TokensPerSession 是一個 session 的 token 上限(輸入加輸出);nil = 不限制,0 = 不准呼叫模型。
	TokensPerSession     *int
	PerTool              map[string]int
	TurnTimeoutMs        int
	MaxOutputTokens      int
	ToolResultBytes      int
	MaxModelCallsPerTurn int
	// ConsentTimeoutMs 是等候 Consent 的上限;0 = 不呼叫 hook,直接當逾時拒絕。
	ConsentTimeoutMs int
	// ToolTimeoutMs 是單次工具呼叫的上限(含主機呼叫的時間)。
	ToolTimeoutMs int
	// HostCallsPerTool 是單次工具呼叫內主機呼叫的次數上限。
	HostCallsPerTool int
	// ToolMemoryMB 是一次工具呼叫(整個 process 群組)的記憶體上限,單位 MiB。定期量,會超過一段才停。
	// 沒有沙箱的平台不量;0 在所有平台都是不准執行。
	ToolMemoryMB int
	// ToolProcesses 是一次工具呼叫同時的 process 數上限,含跑工具的那個;規則同 ToolMemoryMB。
	ToolProcesses int
}

// DefaultLimits 回預設額度的複本。回傳值的 PerTool 是 nil(等同 {}):直接寫入會 panic,要先 make。
func DefaultLimits() Limits { return defaultLimits }

var defaultLimits = Limits{
	PerTurn:              20,
	PerSession:           200,
	TurnTimeoutMs:        300_000,
	MaxOutputTokens:      4096,
	ToolResultBytes:      200_000,
	MaxModelCallsPerTurn: 50,
	ConsentTimeoutMs:     120_000,
	ToolTimeoutMs:        60_000,
	HostCallsPerTool:     32,
	ToolMemoryMB:         2048,
	ToolProcesses:        256,
}

type Policy struct {
	Tools []string
	Hosts []string
	// ReadDirs 是 ToolCtx.FS 能讀的資料夾(絕對路徑、Clean 過、不是根目錄)。
	ReadDirs []string
	// WriteDirs 是 ToolCtx.Write 能寫的資料夾,規則同 ReadDirs。
	WriteDirs []string
	// Exec 是 EffectsExec 的工具能執行的檔案(絕對路徑)。
	Exec   []string
	Limits Limits
	Rules  []ToolRule
	// Confirm 回 true 的呼叫要先經 Consent 同意;EffectsFSWrite、EffectsFS、EffectsExec 的工具不管 Confirm 一律要問。
	Confirm func(name string, args map[string]any) bool
	// AuditFailure 為 "" / "halt" / "warn";"" 時 effects none/network → warn,fs-read/fs-write/fs/exec → halt。
	AuditFailure string
	// PublicReason 給模型看的原因;nil 時回原因。
	PublicReason func(tool, reason string, cap bool) string
}

type callerKey struct{}

type caller struct {
	agent, tool string
	turn        int
}

// WithCaller 把執行中的 agent、工具名稱與輪次放進 ctx;ToolCtx.HTTP、FS、Write 用 CallerFrom 寫進稽核的 Agent、Tool、Turn。
// 由框架在發 ToolCtx 時包進去,工具傳什麼 ctx 都會被蓋掉,改不掉。
func WithCaller(ctx context.Context, agent, tool string, turn int) context.Context {
	return context.WithValue(ctx, callerKey{}, caller{agent, tool, turn})
}

// CallerFrom 取出 WithCaller 放的 agent、工具名稱與輪次;沒有時都回零值。
func CallerFrom(ctx context.Context) (agent, tool string, turn int) {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c.agent, c.tool, c.turn
}

type httpAuthKey struct{}

// WithHTTPAuth 把工具宣告的 ToolDef.HTTPAuth 主機放進 ctx;出口白名單 client 只對這些主機注入 HTTPHeaders。
// 由框架在發 ToolCtx.HTTP 時包進去(nil 也包),工具傳什麼 ctx 都會被蓋掉,改不掉要注入的主機。
func WithHTTPAuth(ctx context.Context, hosts []string) context.Context {
	return context.WithValue(ctx, httpAuthKey{}, slices.Clone(hosts))
}

// HTTPAuthFrom 取出 WithHTTPAuth 放的主機;沒有時回 nil。
func HTTPAuthFrom(ctx context.Context) []string {
	h, _ := ctx.Value(httpAuthKey{}).([]string)
	return h
}

// ErrRevoked:ToolCtx.Write 在這次工具呼叫結束後才被呼叫。
var ErrRevoked = errors.New("revoked")

type validityKey struct{}

// WithValidity 放一個檢查函式進 ctx:回非 nil 代表這次寫入已失效(撤銷或 turn 已中止)。
// 由框架在發 ToolCtx.Write 時包進去,寫檔在開始與 Rename 前各檢查一次。
func WithValidity(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, validityKey{}, check)
}

// ValidityFrom 執行 WithValidity 放的檢查;沒放時回 nil。
func ValidityFrom(ctx context.Context) error {
	if check, _ := ctx.Value(validityKey{}).(func() error); check != nil {
		return check()
	}
	return nil
}
