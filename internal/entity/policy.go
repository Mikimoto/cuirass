package entity

import (
	"context"
	"errors"
)

// Effects 是工具的副作用等級;fs / exec 註冊時直接拒絕(等 #6 沙箱)。
// fs-read 只能透過 ToolCtx.FS 讀 Policy.ReadDirs 裡的一般檔案;fs-write 另可透過 ToolCtx.Write 寫 Policy.WriteDirs,
// 每次呼叫都要先經 Consent 同意。兩者都不是沙箱:工具自己用 os 擋不到。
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

// ToolCtx 是工具執行時拿到的能力;取消走 Execute 的 ctx。
// FS 只有宣告 EffectsFSRead 或 EffectsFSWrite 的工具能用;Write 只有 EffectsFSWrite 的工具能用,
// 而且只在這次呼叫期間有效,呼叫結束就撤銷。其他工具呼叫一律回錯。
type ToolCtx struct {
	HTTP  HTTPClient
	FS    FSReader
	Write FSWriter
}

// ConsentRequest 是送給 Consent hook 的同意請求;Args 是完整參數的深複本(不經 AuditArgs 過濾)。
type ConsentRequest struct {
	Agent   string
	Tool    string
	Effects Effects
	Args    map[string]any
}

// ConsentFunc 由 app 實作:回 (true, nil) 才放行。ctx 在框架不再等(逾時或中止)時取消。
// 可能被併發呼叫(被放棄的那次可能還在跑)。
type ConsentFunc func(ctx context.Context, req ConsentRequest) (bool, error)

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
}

type RuleCtx struct {
	Privacy   Privacy
	TurnCount func(tool string) int
}

// ToolRule 回 block=true 就擋(reason 空字串給預設原因);只有 block=false 才放行。
type ToolRule func(name string, args map[string]any, ctx RuleCtx) (reason string, block bool)

// Limits 是各項額度;PerTool 是 perToolPerTurn。
type Limits struct {
	PerTurn              int
	PerSession           int
	PerTool              map[string]int
	TurnTimeoutMs        int
	MaxOutputTokens      int
	ToolResultBytes      int
	MaxModelCallsPerTurn int
	// ConsentTimeoutMs 是等候 Consent 的上限;0 = 不呼叫 hook,直接當逾時拒絕。
	ConsentTimeoutMs int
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
}

type Policy struct {
	Tools []string
	Hosts []string
	// ReadDirs 是 ToolCtx.FS 能讀的資料夾(絕對路徑、Clean 過、不是根目錄)。
	ReadDirs []string
	// WriteDirs 是 ToolCtx.Write 能寫的資料夾,規則同 ReadDirs。
	WriteDirs []string
	Limits    Limits
	Rules     []ToolRule
	// Confirm 回 true 的呼叫要先經 Consent 同意;EffectsFSWrite 的工具不管 Confirm 一律要問。
	Confirm func(name string, args map[string]any) bool
	// AuditFailure 為 "" / "halt" / "warn";"" 時 effects none/network → warn,fs-read/fs-write/fs/exec → halt。
	AuditFailure string
	// PublicReason 給模型看的原因;nil 時回原因。
	PublicReason func(tool, reason string, cap bool) string
}

type callerKey struct{}

type caller struct{ agent, tool string }

// WithCaller 把執行中的 agent 與工具名稱放進 ctx;ToolCtx.HTTP、ToolCtx.FS 擋下時用 CallerFrom 寫進稽核的 Agent、Tool。
// 由框架在發 ToolCtx 時包進去,工具傳什麼 ctx 都會被蓋掉,改不掉名稱。
func WithCaller(ctx context.Context, agent, tool string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller{agent, tool})
}

// CallerFrom 取出 WithCaller 放的 agent 與工具名稱;沒有時都回 ""。
func CallerFrom(ctx context.Context) (agent, tool string) {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c.agent, c.tool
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
