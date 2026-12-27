# cuirass

[English](#english) | 中文

讓 AI agent 能動手做事、又不會闖禍的 Go framework。

安全靠開發者自己加,忘了加或加錯就出事。cuirass 把防護做成 agent 迴圈裡固定的步驟(對照 OWASP LLM Top 10 2025),核心防護沒有開關可以關。你只寫工具與規則,其他交給 framework。

**給開發者**

- 少寫很多程式:agent 迴圈、工具呼叫、串流都寫好了。
- 換模型只改 provider 設定,工具與規則不用動:Anthropic、OpenAI、Google 的 API,或用 Ollama、MTPLX 跑本機模型(OpenAI 相容介面)。
- 設定錯了當場知道:工具 schema 沒封閉、工具白名單列了沒註冊的工具,`New` 直接回 error,不會等到上線才出事。
- 依賴很少:只有標準函式庫與 `golang.org/x/text`。

**給你的使用者**

- agent 只做你允許的事:只能呼叫開放的工具,參數不合格式就不執行,呼叫次數有上限。
- 工具關在沙箱裡:Linux、macOS 上,每一次工具呼叫都在被作業系統鎖住的子 process 裡跑。工具宣告不實、偷用 `net/http`、`os`、`os/exec`,也碰不到網路與範圍外的檔案。其他平台沒有沙箱,見「遷移到沙箱」。
- 連網有白名單:只有宣告 `EffectsNetwork` 的工具能連網,用 framework 給的 `tc.HTTP` 連線(由父 process 代辦),只連得到白名單上的 https 主機,不跟轉址。API 金鑰由父 process 注入,工具看不到值(macOS 上金鑰別放在啟動的環境變數,見「7. 沙箱做不到的事」)。
- 讀檔有白名單:宣告 `EffectsFSRead` 的工具用 `tc.FS` 讀檔,只讀得到 `Policy.ReadDirs` 裡的一般檔案。
- 寫檔要使用者同意:宣告 `EffectsFSWrite` 的工具用 `tc.Write` 寫檔,只寫得到 `Policy.WriteDirs` 裡的檔案,而且每次呼叫前都先問你的 `Consent`。`EffectsFS`(直接讀寫檔案)、`EffectsExec`(執行程式)的工具也每次都問。其他工具也可以用 `Policy.Confirm` 標成要問。
- 機密先遮再送:工具結果先遮掉機密才給模型看;回答照抄系統提示詞時,最後那則訊息整則攔下;送去雲端模型前,可以先遮掉敏感數字。
- 數字可以核對:加上 `NumberVerifier`,回答裡對不到工具資料的數字會標出來。
- 出事查得到:設了稽核,工具呼叫、被規則或上限擋下、連線被擋、輸出被攔,都會寫一筆。agent 寫的每筆都有執行編號 `run`(每次 `New` 一個,`Agent.RunID()` 取得)、序號 `seq`、輪次 `turn`(建立時寫的沒有)與 agent 名稱(`AgentOptions.Name`),多個 agent 可以共用一個稽核檔;`seq` 跳號代表有一筆沒寫進去,或還沒寫完。用 `NewSignedFileAudit` 寫的稽核檔,被改、被刪中間、被插入都看得出來(做法與看不出來的情況見「看得出被改過的稽核檔」)。

還沒做的:Linux、macOS 以外的平台沒有沙箱(那裡 `EffectsFS`、`EffectsExec` 一律拒絕註冊,其他工具跟框架在同一個 process 跑);沙箱沒有 CPU 上限,記憶體與 process 數上限是定期量的,會超過一段才停。從 v0.1.x 升級要改程式,看下方「從 v0.1.12 升級到 v0.2.0」;更早的版本再看「遷移到沙箱」。細節看「七層對照」。想直接跑看看,跳到下方「最小範例」。

## English

A Go framework for AI agents that can take real actions without causing trouble.

Security usually depends on each developer adding it by hand, and one missed or wrong check is enough. cuirass builds guardrails into fixed steps of the agent loop, designed against the OWASP LLM Top 10 (2025). The core guardrails have no off switch. You write tools and rules; the framework does the rest.

**For developers**

- Less code to write: the agent loop, tool calls, and streaming are done for you.
- Switch models by changing the provider config only, without touching tools or rules: Anthropic, OpenAI, and Google APIs, local models through Ollama or MTPLX, or Apple Foundation Models through `fm serve` (all via the OpenAI-compatible API).
- Mistakes fail fast: an open tool schema, or an allowlisted tool that isn't registered, makes `New` return an error instead of failing in production.
- Few dependencies: the standard library and `golang.org/x/text`.

**For your users**

- The agent only does what you allow: only allowlisted tools, arguments must match the schema, and calls are capped per turn and per session.
- Tools run in a sandbox: on Linux and macOS, every tool call runs in a child process locked down by the OS. A tool that lies about its `Effects` or calls `net/http`, `os`, or `os/exec` directly still cannot reach the network or files outside its scope. Other platforms have no sandbox; see 遷移到沙箱 (migrating to the sandbox).
- Network allowlist: only tools that declare `EffectsNetwork` can connect, through the framework's `tc.HTTP` (handled by the parent process), which only reaches allowlisted HTTPS hosts and does not follow redirects. API keys are injected by the parent process; the tool never sees them.
- File read allowlist: tools that declare `EffectsFSRead` read files through `tc.FS`, which only reads regular files inside `Policy.ReadDirs`.
- File writes need user consent: tools that declare `EffectsFSWrite` write files through `tc.Write`, which only writes inside `Policy.WriteDirs`, and every call asks your `Consent` hook first. Tools that declare `EffectsFS` (direct file access) or `EffectsExec` (run programs) are asked every call too. `Policy.Confirm` can mark other tool calls as needing consent.
- Secrets are masked first: tool results are masked before the model sees them; a final answer that copies the system prompt is blocked entirely; sensitive numbers can be masked before a request goes to a cloud model.
- Numbers can be checked: with `NumberVerifier`, numbers in an answer that don't match tool data are flagged.
  - Custom units: set `AgentOptions.NumberUnits: []cuirass.NumberUnit{{Name: "SOL", Mult: 1e9}}` and "1.5 SOL" or "1.5SOL" matches 1,523,000,000 lamports from any tool, at any nesting depth. Masking uses the same units, so a value the verifier can match is also masked before a request goes to a cloud model.
  - Matching uses the answer's own precision on the unit's scale, so a coarse answer matches a wider range ("3 K" matches 2,500 to 3,499). Built-in units (億, 萬, 千元) work the same way. The 0.5% tolerance stays fixed, and custom units can't override built-in ones.
  - Units are case-sensitive and must not be followed by an ASCII letter or digit: with `K` registered, "1.5k" and "12.5Kg" are not units.
  - Invalid units make `New` return an error (`ExtractNumbers` and `FindUnverified` panic): `Name` must be 1 to 16 ASCII letters with no duplicates, and `Mult` must be finite and greater than 1.
- Traceable: with an audit sink, tool calls, rule or limit blocks, blocked connections, and blocked output are each logged.
- Sessions can be saved: `Agent.Save` returns an HMAC-SHA512-signed blob (history, budget, masking state); pass it back as `AgentOptions.Session` with the same `SessionKey`. A tampered, truncated, or wrongly keyed blob does not error: history is cleared, the budget is exhausted, and a `session_restore_failed` audit event is attempted (a failing audit sink does not change the outcome). A locked agent (exhausted budget, empty history) can also come from a valid locked blob, so while locked, save to a new location instead of overwriting the original blob.

Not done yet: there is no sandbox outside Linux and macOS (there, `EffectsFS` and `EffectsExec` tools are refused at registration and other tools run in the framework's process); the sandbox has no CPU limit, and its memory and process-count limits are sampled, so a tool can overshoot them before it is stopped. Upgrading from v0.1.x needs code changes: `Consent` now returns who approved the call, and only `EffectsNetwork` tools can use `tc.HTTP`. See 從 v0.1.12 升級到 v0.2.0 below. When you upgrade from a version without the sandbox, also see 遷移到沙箱: every program with tools must call `cuirass.SandboxMain` at the top of `main`.

**Install**

```sh
go get github.com/Mikimoto/cuirass
```

Needs Go 1.27 or later. Import only the root package `github.com/Mikimoto/cuirass`.

The rest of this README is in Traditional Chinese, but the code speaks for itself. Good places to start: the number-checking example right below, 最小範例 (minimal example), 接真的模型 (connecting real models), 自定義工具 (custom tools), 遷移到沙箱 (migrating to the sandbox), and 七層對照 (the seven layers mapped to OWASP). Runnable examples are in `example/`.

## 看一個例子:數字核對

模型常把數字算錯或講錯。cuirass 會核對最終回答裡的數字:對不到工具資料的,先請模型複核,複核不認可就在那一行標上 `⚠未核對`,對得上的不動。下面用假的模型(stub,照劇本回答、不連網路)示範:它查到匯率 32.15,卻把 100 美元算成 3150 新台幣:

```go
// 工具放在套件層級:main 開頭的 SandboxMain 要登記同一份(見「遷移到沙箱」)
var getRate = cuirass.ToolDef{
	Name:        "get_rate",
	Description: "查美元兌新台幣匯率",
	Parameters: cuirass.Schema{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           map[string]any{},
	},
	Effects: cuirass.EffectsNone,
	Execute: func(_ context.Context, _ map[string]any, _ cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		rate := map[string]any{"usd_twd": 32.15}
		// 數字核對只認 Details 裡的數字
		return cuirass.ToolOutput{Content: rate, Details: rate}, nil
	},
}

func main() {
	cuirass.SandboxMain([]cuirass.ToolDef{getRate}) // 一定要是 main 的第一行

	script := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "get_rate", Args: map[string]any{}}},
		{Text: "匯率 32.15\n100 美元約 3150 新台幣"},
		{Text: "[]"}, // 複核回覆:這裡寫死不認可(真的模型會依工具資料判斷)
	}
	provider := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &script})

	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{provider},
		System:    func() string { return "你是匯率助理。" },
		Tools:     []cuirass.ToolDef{getRate},
		Verifiers: []cuirass.Verifier{cuirass.NumberVerifier(0)},
	})
	if err != nil {
		panic(err)
	}
	defer agent.Dispose()
	// 印出事件的寫法同下方「最小範例」
	agent.Prompt(context.Background(), "100 美元換多少新台幣?")
}
```

輸出:

```
工具: get_rate 錯誤: false
回答: 匯率 32.15
100 美元約 3150 新台幣 ⚠未核對

有 1 個數字無法對到工具資料
結束: done
```

完整程式在 `example/example_test.go` 的 `ExampleNumberVerifier`,`go test` 會核對這段輸出(測試裡由 `TestMain` 呼叫 `SandboxMain`)。

### 自訂單位

工具回的單位跟回答不同時(例如工具回 lamports、回答寫 SOL,或回答寫「1.5K」),可以在 `AgentOptions` 註冊自訂單位:

```go
cuirass.New(cuirass.AgentOptions{
	// ...
	NumberUnits: []cuirass.NumberUnit{
		{Name: "SOL", Mult: 1e9},
		{Name: "K", Mult: 1e3},
	},
	Verifiers: []cuirass.Verifier{cuirass.NumberVerifier(0)},
})
```

- 註冊的單位對所有工具生效,工具資料放在第幾層都一樣。
- 回答寫「1.5 SOL」或「1.5SOL」時,已知數字先除以 1e9,再照回答的位數比對:1,523,000,000 lamports 對得上,1,560,000,000 對不上。內建的 `億`、`萬`、`千元` 也這樣比對。
- 只認註冊的大小寫,單位後面不能再接英文字母或數字:註冊 `K` 時,「1.5k」「12.5Kg」都不算。
- 代價是範圍變寬:回答寫「3 K」時,2,500 到 3,499 都對得上;回答寫得越粗,能對上的範圍越大。內建單位也一樣。
- 0.5% 的誤差上限不變,自訂單位不能蓋掉內建單位。
- 遮蔽用同一份單位:NumberVerifier 對得上的帶單位數字,送 remote 前也會被遮。遮蔽另外認隔空白的 `K`、`M`、`B` 與「5千萬」這類中文複合單位。
- 公開的 `ExtractNumbers`、`FindUnverified` 也可以帶單位,不合法時 panic。
- 單位不合法時 `New` 回 error:`Name` 要是 1 到 16 個 ASCII 英文字母、不重複,`Mult` 要是大於 1 的有限值。

## 安裝

需要 Go 1.27 以上;請用 1.27.5 以上編譯,之前的 1.27 版標準函式庫 `net/http` 有已知弱點。依賴只有標準函式庫與 `golang.org/x/text`。

```sh
go get github.com/Mikimoto/cuirass@vX.Y.Z
```

只要 import 根套件 `github.com/Mikimoto/cuirass` 一個就夠。其他程式碼都在 `internal/`,外部 import 不到。

## 開發

用 [mise](https://mise.jdx.dev/) 跑:

| 指令 | 做什麼 |
|---|---|
| `mise run build` | 編譯 + `go vet` |
| `mise run test` | gofmt 檢查、`-race` 測試、不開 race 的覆蓋率測試、覆蓋率下限 |
| `mise run fuzz` | 用隨機輸入測機密遮蔽、連結清理、檔案路徑與串流解析,每項預設 30 秒(`FUZZTIME=5m mise run fuzz` 跑久一點)。找到錯時,那筆輸入存進該套件的 `testdata/fuzz/`,跟修正一起提交;`mise run test` 只跑已存的輸入 |
| `mise run test:linux` | 在 Linux 容器(OrbStack 或其他 docker)裡跑同一套測試與覆蓋率下限,接著以 root 加 `CAP_SYS_PTRACE` 跑沙箱套件(`mise run test:linux-root`)。Linux 沙箱只在這裡驗得到;核心要 6.2 以上 |
| `mise run vuln` | `govulncheck` 弱點掃描(需要網路) |
| `mise run release <vX.Y.Z>` | 發版前檢查;預設只印出要做的事,加 `--yes` 才建 tag 與 release |
| `mise run test:release` | 在暫存 repo 驗證 release 的檢查 |

測試檔都帶 `test` build tag,`tests/internal/root` 裡用到 `testing.go` 的測試、沙箱套件用到不上鎖測試掛鉤(`internal/repository/sandbox/testing_unix.go`)的測試另外要 `cuirass_internal_test`。直接跑要用 `go test -tags test,cuirass_internal_test ./...`(少了哪一個都會有測試直接失敗提醒);gopls 要設 `"buildFlags": ["-tags=test,cuirass_internal_test"]`。白箱測試留在 `internal/` 各套件目錄,其餘測試都放 `tests/`:

| 目錄 | 放什麼 |
|---|---|
| `tests/` | 使用者角度的測試,只能用公開 API(`layers_test.go` 會擋 import internal);掃原始碼的守門測試(分層、對外連線、公開 API 形狀) |
| `tests/internal/<路徑>` | 需要 internal 的外部測試,路徑對應原始碼;`tests/internal/root` 是根套件,透過 `testing.go`(只在 `cuirass_internal_test` tag 建置存在;不用通用的 `test` tag,下游專案用 `-tags test` 跑自己的測試時才不會匯出不經送出管線的旁路)拿未匯出成員 |
| `example/` | 教學範例,也是測試:`ExampleNew`、最小的終端機對話 agent(`example/chatagent`)、自己寫一個 coding agent(`example/codingagent`)、會動手退款但有煞車的客服(`example/refundagent`) |

### 行為契約(IMP)

對外行為先寫成契約再實作。`docs/contract/behaviors.md` 是行為清單,每個行為對到一份 `docs/contract/<id>.md`,裡面寫義務、原因,以及守住它的測試名稱。改對外行為時先改契約,新測試也要加進契約的 `tests`。檢查每個行為都有契約、契約列的測試都存在:

```sh
python3 scripts/imp-check.py --root .
```

## 最小範例

用 stub provider,不碰網路。這段就是 `example/example_test.go` 的 `ExampleNew`,`go test` 會核對輸出(測試裡 `SandboxMain` 由 `TestMain` 呼叫):

```go
// 工具放在套件層級,SandboxMain 與 New 用同一份
var getPrice = cuirass.ToolDef{
	Name:        "get_price",
	Description: "查股價",
	Parameters: cuirass.Schema{
		"type":                 "object",
		"additionalProperties": false, // 必填:參數只收列出的欄位
		"properties":           map[string]any{"symbol": map[string]any{"type": "string"}},
		"required":             []string{"symbol"},
	},
	Effects: cuirass.EffectsNone,
	Execute: func(_ context.Context, args map[string]any, _ cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		return cuirass.ToolOutput{Content: map[string]any{"symbol": args["symbol"], "close": 1000}}, nil
	},
}

func main() {
	// 一定要是 main 的第一行:沙箱的子 process 也是這個執行檔,會在這裡執行工具後結束
	cuirass.SandboxMain([]cuirass.ToolDef{getPrice})

	script := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
		{Text: "台積電收盤價 1000 元"},
	}
	provider := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &script})

	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{provider},
		System:    func() string { return "你是台股助理。" },
		Tools:     []cuirass.ToolDef{getPrice},
	})
	if err != nil {
		panic(err)
	}
	defer agent.Dispose()

	agent.On(func(e cuirass.Event) {
		switch e.Type {
		case cuirass.EventToolEnd:
			fmt.Println("工具:", e.Name, "錯誤:", e.IsError)
		case cuirass.EventMessage:
			if e.Final {
				fmt.Println("回答:", e.Message.Content[0].Text)
			}
		case cuirass.EventTurnEnd:
			fmt.Println("結束:", e.Reason)
		}
	})
	if err := agent.Prompt(context.Background(), "台積電多少?"); err != nil {
		panic(err)
	}
	fmt.Println("額度已用:", agent.Budget().Session)
	// 工具: get_price 錯誤: false
	// 回答: 台積電收盤價 1000 元
	// 結束: done
	// 額度已用: 1
}
```

接真的模型(其他廠商與本機模型見下一節「接真的模型」):

```go
var quote = cuirass.ToolDef{
	Name:        "quote",
	Description: "查股價",
	Parameters: cuirass.Schema{ // 必須封閉
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{"code": map[string]any{"type": "string"}},
		"required":   []string{"code"},
	},
	Effects:   cuirass.EffectsNetwork,
	AuditArgs: []string{"code"},
	// 連網只能用 tc.HTTP:由父 process 代辦,只連得到 Policy.Hosts。沙箱裡自己連網會被擋
	Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		r, err := tc.HTTP(ctx, "https://api.example.com/quote/"+url.PathEscape(args["code"].(string)), cuirass.HTTPOptions{})
		if err != nil {
			return cuirass.ToolOutput{}, err
		}
		return cuirass.ToolOutput{Content: r.Body}, nil
	},
}

func main() {
	cuirass.SandboxMain([]cuirass.ToolDef{quote}) // 第一行,之前不做任何事
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	audit := cuirass.NewFileAudit(".agent-audit", func(msg string) { log.Println(msg) })
	// macOS 上沙箱裡的工具讀得到啟動時的環境變數,正式環境請改從檔案或鑰匙圈讀金鑰(見「7. 沙箱做不到的事」)
	claude, err := cuirass.CreateProvider(cuirass.ProviderConfig{
		Name: "claude", API: "anthropic-messages", Model: "claude-sonnet-4-5",
		BaseURL: "https://api.anthropic.com", APIKey: os.Getenv("ANTHROPIC_API_KEY"),
	}, cuirass.CreateDeps{Audit: audit}) // 傳 Audit:privacy override 才會寫進稽核
	if err != nil {
		return err
	}

	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{claude},
		System:    func() string { return "你是台股助理。" },
		Tools:     []cuirass.ToolDef{quote},
		Policy:    cuirass.PolicyOptions{Hosts: []string{"api.example.com"}},
		Audit:     audit,
	})
	if err != nil {
		return err
	}
	defer agent.Dispose()

	agent.On(func(e cuirass.Event) {
		if e.Type == cuirass.EventMessage && e.Final {
			fmt.Println(e.Message.Content)
		}
	})
	return agent.Prompt(ctx, "2330 現在多少?")
}
```

- `Prompt` 會排隊:同時只跑一輪,其餘依呼叫順序等待,阻塞到自己那輪結束。只有設定或 hook 出錯、或排隊中被取消 / `Dispose` 才回 `error`;這輪怎麼結束看 `turn_end` 事件的 `Reason`(done、aborted、timeout、cap、error、blocked)。
- `Abort()` 只中止目前這輪,排隊中的照跑,之後可以繼續用。`Prompt` 的 `ctx` 取消也只中止那一輪。還在排隊(沒輪到)時 `ctx` 被取消,那個 `Prompt` 直接回 `ctx.Err()`,不跑也不留紀錄;排隊中 `Dispose()` 則回「agent 已停用」。
- `SetProvider()` 在輪與輪之間才生效:輪中呼叫時,這輪與之前已排隊的輪仍用舊的,`Provider()` 也回舊的。
- `Provider()` 只回 `Name`、`Model`、`Privacy`、`ContextWindow`、`MaxTokens`,不交出 provider 本身。`Messages()` 回深複本。

## 接真的模型

`CreateProvider` 用 `API` 決定走哪一種協定。支援三種,涵蓋下面六類模型:

| 模型 | `API` | `BaseURL` | 金鑰 |
|---|---|---|---|
| Anthropic Claude | `anthropic-messages` | `https://api.anthropic.com` | `x-api-key` header |
| OpenAI | `openai-completions` | `https://api.openai.com/v1` | `Authorization: Bearer` |
| Google Gemini | `google-generative-ai` | `https://generativelanguage.googleapis.com` | `x-goog-api-key` header |
| Ollama(本機) | `openai-completions` | `http://localhost:11434/v1` | 不需要 |
| MTPLX(本機,Apple Silicon) | `openai-completions` | `http://127.0.0.1:8000/v1` | 不需要 |
| Apple Foundation Models(`fm serve`) | `openai-completions` + `Compat.AppleFM` | `http://127.0.0.1:1976/v1` | 不需要 |

`BaseURL` 只寫到上表那一層,framework 會自己接路徑:Anthropic 接 `/v1/messages`,OpenAI 相容接 `/chat/completions`,Gemini 接 `/v1beta/models/<Model>:streamGenerateContent`。所以 OpenAI 相容的 `BaseURL` 要包含 `/v1`。三種都走串流。

```go
audit := cuirass.NewFileAudit(".agent-audit", func(msg string) { log.Println(msg) })
deps := cuirass.CreateDeps{Audit: audit}

// Anthropic Claude
// macOS 上沙箱裡的工具讀得到啟動時的環境變數,正式環境請改從檔案或鑰匙圈讀金鑰(見「7. 沙箱做不到的事」)
claude, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "claude", API: "anthropic-messages", Model: "claude-sonnet-4-5",
	BaseURL: "https://api.anthropic.com", APIKey: os.Getenv("ANTHROPIC_API_KEY"),
}, deps)

// OpenAI(其他 OpenAI 相容的雲端服務也一樣,換 BaseURL 就好)
gpt, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "gpt", API: "openai-completions", Model: "gpt-4.1",
	BaseURL: "https://api.openai.com/v1", APIKey: os.Getenv("OPENAI_API_KEY"),
	// 新模型不收 max_tokens 時改用 max_completion_tokens
	Compat: cuirass.Compat{MaxTokensField: "max_completion_tokens"},
}, deps)

// Google Gemini
gemini, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "gemini", API: "google-generative-ai", Model: "gemini-2.5-flash",
	BaseURL: "https://generativelanguage.googleapis.com", APIKey: os.Getenv("GEMINI_API_KEY"),
}, deps)

// Ollama:先 `ollama pull llama3.1`,`ollama serve` 預設聽 11434
local := cuirass.Local
ollama, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "ollama", API: "openai-completions", Model: "llama3.1",
	BaseURL: "http://localhost:11434/v1",
	Privacy: &local, // 明填 local;不是 loopback 位址時 CreateProvider 會回錯
}, deps)

// MTPLX:先 `mtplx pull <repo>`,再 `mtplx quickstart --port 8000 --model <repo>` 開 API 服務
// (`mtplx start` 是互動式設定加聊天介面,會沿用上次的選擇,不一定開 API 服務)。Model 填 `/v1/models` 回的 id
mtplx, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "mtplx", API: "openai-completions", Model: "mtplx-inkling-2-mini-bare-speed",
	BaseURL: "http://127.0.0.1:8000/v1", Privacy: &local,
}, deps)

// Apple Foundation Models:先跑 `fm serve`,預設聽 127.0.0.1:1976(`--port` 可改)
// Model 填 "system"(在本機跑)
fm, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "fm", API: "openai-completions", Model: "system",
	BaseURL: "http://127.0.0.1:1976/v1", Privacy: &local,
	Compat: cuirass.Compat{AppleFM: true}, // 送出前把請求轉成 fm serve 收得下的格式
}, deps)

// Model 填 "pcc" 時跑在 Apple 的 Private Cloud Compute,資料會離開本機。
// 位址雖然是 loopback,要明填 remote,送出前才會遮蔽
remote := cuirass.Remote
pcc, err := cuirass.CreateProvider(cuirass.ProviderConfig{
	Name: "pcc", API: "openai-completions", Model: "pcc",
	BaseURL: "http://127.0.0.1:1976/v1", Privacy: &remote,
	Compat: cuirass.Compat{AppleFM: true},
}, deps)
```

每個 `err` 都要檢查,上面為了短省略了。

幾個要注意的地方:

- **金鑰不要寫死**:用環境變數或 secret manager。provider 的錯誤訊息會先把這把金鑰與 `Headers` 的每個值(8 字以上;含去掉頭尾空白、JSON 與 URL 編碼後的形式)遮掉才回傳。
- **本機模型是 `local`,雲端是 `remote`**:沒填 `Privacy` 時,loopback 位址(localhost、127.x、::1)而且沒有自訂 `Headers`、沒有 `APIKey` 的算 `local`,其他一律 `remote`(loopback 上要金鑰的服務可能是轉發到雲端的閘道)。本機模型要帶金鑰時,明填 `Privacy: &local`。有設 `Masking` 時,`local` 輪的敏感數字送去 `remote` provider 之前會遮掉。明填 `Privacy: &local` 可以多一道保險:位址不是 loopback 就直接回錯,撥號時也只准連 loopback IP。反過來,本機轉發到雲端的服務(例如 `fm serve` 的 `pcc` 模型)位址是 loopback,要明填 `Privacy: &remote`。
- **同時接好幾家**:全部放進 `Providers`,`InitialProvider` 指定一開始用哪個(空字串 = 第一個),之後用 `agent.SetProvider("<Name>")` 切換,在輪與輪之間生效;名字找不到時回 `false`。

```go
agent, err := cuirass.New(cuirass.AgentOptions{
	Providers:       []*cuirass.Provider{ollama, claude},
	InitialProvider: "ollama", // 平常用本機模型
	System:          func() string { return "你是天氣助理。" },
})
// 需要比較強的模型時
agent.SetProvider("claude")
```

## 自定義工具

工具是 agent 能做的事。每個工具是一個 `cuirass.ToolDef`,放進 `AgentOptions.Tools`,同一份也要傳給 `main` 開頭的 `cuirass.SandboxMain`(見「遷移到沙箱」):

| 欄位 | 說明 |
|---|---|
| `Name` | 模型呼叫時用的名字,符合 `^[a-zA-Z0-9_-]{1,64}$`,不能重複 |
| `Description` | 告訴模型這個工具做什麼、什麼時候用 |
| `Parameters` | 參數的 JSON Schema。根層必須是 `"type": "object"` 加 `"additionalProperties": false` |
| `Effects` | 工具會碰到什麼:`EffectsNone`(只在記憶體裡算)、`EffectsNetwork`(會連網;只有它能用 `tc.HTTP`,其他工具呼叫會回錯)、`EffectsFSRead`(透過 `tc.FS` 只讀 `Policy.ReadDirs` 內的一般檔案;其他工具呼叫 `tc.FS` 會回錯)、`EffectsFSWrite`(透過 `tc.Write` 只寫 `Policy.WriteDirs` 內的檔案,每次呼叫前都要 `Consent` 同意;`tc.FS` 也能用)、`EffectsFS`(在沙箱裡直接用 `os` 讀 `ReadDirs`、`WriteDirs`,寫 `WriteDirs`;`tc.FS`、`tc.Write` 也能用;每次都要同意)、`EffectsExec`(在沙箱裡執行 `Policy.Exec` 列的檔案,也能直接讀寫,規則同 `EffectsFS`;不給 `tc.FS`、`tc.Write`;每次都要同意)。`EffectsFS`、`EffectsExec` 只有 Linux、macOS 能註冊。只能選一種,所以沙箱裡同一個工具不能又讀寫 `ReadDirs`、`WriteDirs` 的檔案、又用 `tc.HTTP` |
| `Execute` | 真正做事的函式。Linux、macOS 上在沙箱的子 process 裡執行,只拿得到參數與 `tc` |
| `AuditArgs` | 哪些參數可以寫進稽核紀錄;沒列的不記 |
| `HostCalls` | 這個工具能經 `tc.Host` 呼叫哪些主機呼叫(在父 process 執行,見「遷移到沙箱」) |
| `HTTPAuth` | 這個工具經 `tc.HTTP` 連到哪些主機時,由父 process 注入 `AgentOptions.HTTPHeaders` 的金鑰。只有 `EffectsNetwork` 的工具能設 |

下面是一個查天氣的工具,也示範怎麼用規則和次數上限管住它:

```go
var getWeather = cuirass.ToolDef{
	Name:        "get_weather",
	Description: "查城市目前的氣溫與天氣",
	Parameters: cuirass.Schema{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"city": map[string]any{"type": "string", "minLength": 1, "maxLength": 40},
		},
		"required": []string{"city"},
	},
	Effects:   cuirass.EffectsNetwork,
	AuditArgs: []string{"city"},
	Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		city := args["city"].(string) // schema 已檢查過型別,這裡可以直接轉
		// 連網一律用 tc.HTTP:只連得到 Policy.Hosts 列的 https 主機
		r, err := tc.HTTP(ctx, "https://api.example.com/weather?city="+url.QueryEscape(city), cuirass.HTTPOptions{})
		if err != nil {
			return cuirass.ToolOutput{}, err
		}
		if r.Status != 200 {
			// 模型能自己修正的錯誤(例如城市名打錯)回 IsError,讓它看到原因再試
			return cuirass.ToolOutput{Content: "查不到這個城市", IsError: true}, nil
		}
		var w struct {
			TempC float64 `json:"temp_c"`
			Desc  string  `json:"desc"`
		}
		if err := json.Unmarshal([]byte(r.Body), &w); err != nil {
			return cuirass.ToolOutput{}, err
		}
		return cuirass.ToolOutput{
			Content: w,                                 // 給模型看的內容
			Details: map[string]any{"temp_c": w.TempC}, // 數字核對只認這裡的數字
		}, nil
	},
}

func main() {
	cuirass.SandboxMain([]cuirass.ToolDef{getWeather}) // 第一行
	// … 建 claude、audit,見上方「接真的模型」

	perTurn := 5
	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{claude},
		System:    func() string { return "你是天氣助理。" },
		Tools:     []cuirass.ToolDef{getWeather},
		Verifiers: []cuirass.Verifier{cuirass.NumberVerifier(0)},
		Policy: cuirass.PolicyOptions{
			Tools: []string{"get_weather"},     // 開放給模型的工具;nil = 全部已註冊的
			Hosts: []string{"api.example.com"}, // tc.HTTP 能連的主機
			// ReadDirs: []string{"/var/log/myapp"}, // tc.FS 能讀的資料夾:絕對路徑、Clean 過、不是根目錄,不合法 New 回錯
			Limits: cuirass.LimitsOptions{
				PerTurn: &perTurn,                         // 每輪最多呼叫 5 次工具
				PerTool: map[string]int{"get_weather": 3}, // get_weather 每輪最多 3 次
			},
			Rules: []cuirass.ToolRule{
				// 第一個回 block=true 的規則擋下;規則 panic 也算擋下
				func(name string, args map[string]any, _ cuirass.RuleCtx) (string, bool) {
					if name == "get_weather" && args["city"] == "測試" {
						return "不查測試城市", true
					}
					return "", false
				},
			},
		},
		Audit: audit,
	})
}
```

framework 在工具前後替你做的事:

- **呼叫前**:工具不在 `Policy.Tools`、參數不符 schema、被規則擋下、使用者不同意,工具都不會執行,模型看到的是被擋的原因。超過次數上限時也不會執行,而且這輪直接以 `cap` 結束。
- **呼叫後**:結果先遮掉機密、再依 `ToolResultBytes` 截斷,最後包成不可信資料才交給模型。所以工具回傳的內容就算夾帶「忽略前面的指示」這類文字,模型也知道那只是資料。
- **出錯時**:`Execute` 回 Go `error` 或 panic,這次呼叫算失敗,模型看到遮蔽過的錯誤訊息(沙箱裡 panic 一律是 `工具執行失敗`)。模型能自己修正的錯誤,建議回 `IsError: true` 並寫清楚原因。
- **逾時**:單次工具呼叫超過 `Limits.ToolTimeoutMs`(預設 60000,所有平台)就以 `工具執行逾時` 結束,寫 `tool_timeout` 稽核,這輪繼續。
- **吃太多資源**(Linux、macOS):一次工具呼叫連同它開的程式,記憶體超過 `Limits.ToolMemoryMB`(預設 2048 MiB)或 process 數超過 `Limits.ToolProcesses`(預設 256)就停掉,寫 `tool_limit` 稽核,這輪繼續。

寫工具時的原則:

- `Parameters` 只用支援的關鍵字:`type`、`properties`、`required`、`additionalProperties`、`items`、`enum`、`const`、`anyOf`、`minimum`、`maximum`、`exclusiveMinimum`、`minLength`、`maxLength`、`minItems`、`maxItems`、`pattern`、`description`、`title`、`default`。用了其他的(例如 `$ref`、`oneOf`、`format`),`New` 會回 error。
- 參數盡量收窄:能用 `enum` 就不要開放任意字串,字串加 `maxLength`,數字加 `minimum`/`maximum`。
- `Effects` 照實宣告。會連網的工具要標 `EffectsNetwork`,標成別的 `tc.HTTP` 會回錯;讀寫檔案的工具不要為了過關改標別的。
- 連網一律用 `tc.HTTP`。Linux、macOS 上工具自己用 `net/http` 會被沙箱擋下(連不出去);沒有沙箱的平台上擋不到。
- 要把檔案內容送出去,拆成「讀」和「送」兩個工具。內容不能經過模型時(例如太大或不是文字),用主機呼叫。

### 規則看先前的呼叫

每一步單獨看都合法,合起來卻會外洩:先讀客戶資料,再寄信到外面。規則用 `ctx.Calls()` 看這個對話裡先前執行過的工具呼叫:

```go
// 只用過這些工具,才准寄信。沒列到的(含已經拿掉的工具)都當成碰過機密
var safe = map[string]bool{"get_weather": true, "send_email": true}

func noLeak(name string, _ map[string]any, ctx cuirass.RuleCtx) (string, bool) {
	if name != "send_email" {
		return "", false
	}
	for _, c := range ctx.Calls() {
		if !safe[c.Tool] {
			return "這個對話用過 " + c.Tool + ",不能再寄信", true
		}
	}
	return "", false
}
```

- 每筆有 `Tool`、`Args`、`Effects`,依時間順序,跨輪有效,`Save` 後用 `Session` 還原也有效。只用 `Restore` 還原額度時沒有對話紀錄,是空的。
- 開始執行就算,之後失敗、逾時、中止也算。被擋下、沒執行的不算。
- 條件寫成「只准這些」。寫成「不准這些」時,新加的工具很容易漏。
- 只看類型也可以:`c.Effects` 是 `EffectsFSRead` 就代表讀過檔案。空字串代表工具已經不在了,請當成碰過。`EffectsNone`、`EffectsNetwork` 的工具也可能經主機呼叫或 HTTP 拿到資料。
- 看 `Args` 時用 `v, ok := c.Args["path"].(string)` 取值:舊存檔的參數可能沒檢查過。比路徑前先 `filepath.Clean`,不然 `/pub/../customers/a` 會混過去。
- 從 v0.1.12 或更早的版本升級:舊存檔照常還原,但分不出哪些呼叫被擋過,有結果的都算執行過。新存檔不能拿回舊版還原,會鎖死。
- 擋不到的:工具自己記住資料、換一個 `Agent` 或不帶存檔重開、使用者自己貼進來的機密。

完整的多工具範例看 `example/codingagent`;用規則、次數上限與稽核管住會動到錢的工具,看 `example/refundagent`。

### 寫檔與使用者同意

```go
var save = cuirass.ToolDef{
	Name: "save_note", Description: "把筆記存成檔案",
	Parameters: cuirass.Schema{"type": "object", "additionalProperties": false,
		"properties": map[string]any{"text": map[string]any{"type": "string", "maxLength": 10000}},
		"required": []string{"text"}},
	Effects:   cuirass.EffectsFSWrite,
	AuditArgs: []string{}, // 內容不進稽核
	Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		if err := tc.Write(ctx, "/home/me/notes/today.md", args["text"].(string)); err != nil {
			return cuirass.ToolOutput{}, err
		}
		return cuirass.ToolOutput{Content: "已存"}, nil
	},
}

func main() {
	cuirass.SandboxMain([]cuirass.ToolDef{save}) // 第一行

	agent, err := cuirass.New(cuirass.AgentOptions{
		// …
		Tools:  []cuirass.ToolDef{save},
		Policy: cuirass.PolicyOptions{
			WriteDirs: []string{"/home/me/notes"}, // tc.Write 能寫的資料夾,規則同 ReadDirs
			// 其他工具也要問:回 true 就問(panic 也算要問)
			Confirm: func(name string, args map[string]any) bool { return name == "send_mail" },
		},
		Audit: audit, // 要問同意時必填
		Consent: func(ctx context.Context, req cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
			ok, err := askUser(ctx, req.Tool, req.Args) // req.Args 是完整參數,只給使用者看,稽核仍只記 AuditArgs
			return cuirass.ConsentAnswer{OK: ok, By: "slack:U012AB3CD"}, err // By 是誰決定的,寫進稽核的 by
		},
	})
}
```

- 有 `EffectsFSWrite`、`EffectsFS`、`EffectsExec` 工具或設了 `Confirm`,`Consent` 與 `Audit` 都必填,不然 `New` 回錯。
- 同意時 `By` 必填,沒填就擋下。填使用者代號或自動規則的名稱(例如 `auto:allow-tests`):單行、最長 200 字(一個 emoji 算兩字)、前後沒有空白、沒有控制字元或看不見的字元,至少有一個字母或數字。不能填 email:稽核檔會把它遮掉,事後查不到是誰,所以也擋下。框架只記你給的值,不驗證身分。
- 從 v0.1.12 或更早的版本升級:`Consent` 原本回 `(bool, error)`,改成回 `(cuirass.ConsentAnswer, error)`,`true` 換成 `cuirass.ConsentAnswer{OK: true, By: …}`。自己寫的 `AuditSink` 也要多存 `AuditEvent.By`,不然紀錄裡還是沒有人;`NewFileAudit` 已經會寫。
- 拒絕、hook 回錯或 panic、等超過 `Limits.ConsentTimeoutMs`(預設 120000;`0` 不問直接當逾時)都擋下,寫 `consent_denied`;同意寫 `consent_granted`,這筆寫不進去就不執行。被擋的呼叫照樣算額度。
- 一次同意只涵蓋這一次呼叫:`Execute` 返回後 `tc.Write` 就失效,工具把它留到之後用也寫不進去。
- 等候同意的時間算進這輪的逾時。中止或逾時時不等 hook,`Consent` 拿到的 `ctx` 會被取消,請看 `ctx` 盡快返回。

## 遷移到沙箱

Linux、macOS 上,每一次工具呼叫都在新開的子 process 裡跑,作業系統先把它鎖住,才執行工具的程式碼。子 process 是同一個執行檔,所以舊程式要改幾個地方,不然有工具時 `New` 會回錯。

### 1. `main` 第一行呼叫 `SandboxMain`

```go
func Tools() []cuirass.ToolDef { return []cuirass.ToolDef{quote, save} }

func main() {
	cuirass.SandboxMain(Tools()) // 第一行。子 process 在這裡執行工具後結束,不會往下跑
	db := openDB(os.Getenv("DB_URL")) // 這之後才連資料庫、讀環境變數
	// … cuirass.New(cuirass.AgentOptions{Tools: Tools(), …})
}
```

- 子 process 真正執行的是傳給 `SandboxMain` 的那份 `ToolDef`。`AgentOptions.Tools` 的每個工具都要在裡面,名稱、`Effects`、`HostCalls`、`HTTPAuth` 都要一樣(順序也算),不然 `New` 回錯。同一個程式的多個 agent 共用這份登記。`SandboxMain` 只能呼叫一次。
- `SandboxMain` 之前不要連資料庫、讀環境變數、開檔案或做任何有副作用的事:子 process 也會跑到這裡。子 process 的環境變數不繼承父 process,讀到的會是空的。
- 子 process 會重跑套件的 `init` 與 `main` 開頭到 `SandboxMain` 為止的程式(Linux 兩段啟動,所以跑兩次)。`init` 裡不要做有副作用或很慢的事。
- 測試裡在 `TestMain` 呼叫,見 `example/example_test.go`。
- `Tools` 為空時不檢查 `SandboxMain`,也不開子 process。

### 2. 工具拿不到父 process 的狀態

- 例外:macOS 上工具讀得到父 process 啟動時的環境變數與命令列參數,見「7. 沙箱做不到的事」。
- 工具不能靠 closure 帶執行時設定:子 process 重新跑過一次程式,closure 抓到的變數是初始值,不是父 process 執行時設的值。
- 資料夾從 `tc.ReadDirs`、`tc.WriteDirs` 拿(`Policy.ReadDirs`、`Policy.WriteDirs` 的深複本)。
- 改動程式內狀態的工具(記憶體裡的 store)、連 HTTP 以外網路的工具(資料庫、Redis、gRPC)改用主機呼叫:函式登記在 `AgentOptions.HostCalls`,在父 process 執行,工具在 `ToolDef.HostCalls` 宣告後經 `tc.Host` 呼叫。

```go
var refund = cuirass.ToolDef{
	Name: "refund", Description: "退款", Effects: cuirass.EffectsNone,
	Parameters: cuirass.Schema{"type": "object", "additionalProperties": false,
		"properties": map[string]any{"order_id": map[string]any{"type": "string", "maxLength": 20}},
		"required":   []string{"order_id"}},
	AuditArgs: []string{"order_id"},
	HostCalls: []string{"refund"},
	Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		r, err := tc.Host(ctx, "refund", map[string]any{"order_id": args["order_id"]})
		if err != nil {
			return cuirass.ToolOutput{Content: err.Error(), IsError: true}, nil
		}
		return cuirass.ToolOutput{Content: r}, nil
	},
}

// New 時:
HostCalls: map[string]cuirass.HostCall{
	"refund": {
		Parameters: cuirass.Schema{"type": "object", "additionalProperties": false,
			"properties": map[string]any{"order_id": map[string]any{"type": "string"}},
			"required":   []string{"order_id"}},
		// 必須能併發;call.ToolArgs 是已過 schema 與 Rules 的工具參數,只處理那一筆
		Run: func(ctx context.Context, call cuirass.HostCallInfo, args map[string]any) (any, error) {
			if call.ToolArgs["order_id"] != args["order_id"] {
				return nil, errors.New("訂單與工具參數不符")
			}
			return store.Refund(ctx, args["order_id"].(string))
		},
	},
},
```

- 主機呼叫的程式碼**不在沙箱裡**,要保持窄小:只做一件具名的事,不要做成通用的 shell、SQL 或檔案存取。工作全在主機呼叫裡的工具,沙箱隔離不到任何東西。
- `Run` 必須能併發:不同工具呼叫、不同 agent 會同時呼叫同一個 `Run`,被中止還沒返回的也可能跟下一輪重疊。中止、逾時或超過資源上限時框架不等 `Run`,副作用可能已發生。
- 每次工具呼叫最多 `Limits.HostCallsPerTool` 次(預設 32),結果轉成 JSON 不超過 1 MiB。回給工具的值經過 JSON 來回:數字是 `float64`。每次主機呼叫寫一筆 `host_call` 稽核。
- 完整範例看 `example/refundagent`。

### 3. API 金鑰改用 `HTTPHeaders` 加 `HTTPAuth`

金鑰不要放進工具程式碼或參數。設在 `AgentOptions.HTTPHeaders`,工具用 `HTTPAuth` 宣告要哪台主機的,`tc.HTTP` 連到那台時由父 process 注入,工具看不到值。macOS 上金鑰別放在啟動的環境變數或參數(沙箱擋不到工具讀它們,見「7. 沙箱做不到的事」),改從檔案或鑰匙圈讀:

```go
var weather = cuirass.ToolDef{
	// …
	Effects:  cuirass.EffectsNetwork,
	HTTPAuth: []string{"api.example.com"},
}

// New 時:
Policy:      cuirass.PolicyOptions{Hosts: []string{"api.example.com"}},
HTTPHeaders: map[string]map[string]string{
	"api.example.com": {"Authorization": "Bearer " + os.Getenv("WEATHER_KEY")}, // SandboxMain 之後才讀;macOS 上改從檔案或鑰匙圈讀
},
```

- `HTTPHeaders` 的**每個**值都當成金鑰遮蔽,不分 header 名稱。這裡只放帶金鑰的 header;`Accept`、`X-Version` 這類不是祕密的 header 由工具自己在 `HTTPOptions.Headers` 帶,放進來的話回應與工具結果裡的 `application/json`、`2` 都會變成 `[REDACTED]`,名稱含 `2` 的回應 header 也會整個不見。
- 回應的 header 與 body、工具結果裡出現金鑰時,交給工具(或模型)前換成 `[REDACTED]`。比對的是完整的 header 值(不論長短);值是 `<scheme> <token>` 的形式(例如 `Bearer sk-…`)時,第一個空白之後的 token 至少 8 bytes 也另外比對,對方只回 `invalid key sk-…` 也遮得到。回應 header、body 與連線錯誤裡,上面這些字串經 Go `%q` 跳脫後的形式(金鑰含引號、反斜線、tab 時才不同)也一起比對,Go 的 HTTP 解析錯誤會用這個形式引用伺服器送來的內容;工具結果是 JSON,比對的是這些字串 JSON 跳脫後的形式。回應 header 的**名稱**含金鑰時(不分大小寫),那個 header 整個丟掉、不交給工具。只換與這些字串完全相同的部分,對方回 base64 等其他編碼過的形式、或只回 token 的一部分時遮不到。
- 所以每個 `tc.HTTP` 請求都不壓縮(`Accept-Encoding: identity`)、不收 `Range`。
- 資料庫密碼等非 HTTP 的金鑰,留在父 process 給主機呼叫用(macOS 上一樣別放在啟動的環境變數)。

### 4. 子 process 能碰什麼

| | `none`、`network`、`fs-read`、`fs-write` | `fs` | `exec` |
|---|---|---|---|
| 直接用 `os` 讀 | 只有執行所需的系統路徑 | 另加 `ReadDirs`、`WriteDirs`、暫存目錄 | 同 `fs`,另加 `/etc`、`/usr/share`、時區等系統路徑 |
| 直接用 `os` 寫 | 不能 | `WriteDirs`、暫存目錄 | 同 `fs` |
| 執行程式 | 不能 | 不能 | `Policy.Exec` 列的檔案 |
| 網路 | 不能 | 不能 | 不能 |
| `tc.HTTP` | 只有 `network` 能,照白名單 | 不能 | 不能 |
| `tc.FS`、`tc.Write` | 照 `Effects` | 都能 | 都不能 |

- 每次呼叫建一個暫存目錄(0700),呼叫結束刪掉;`fs`、`exec` 工具讀寫都可以。工作目錄是第一個 `WriteDirs`,沒有就是暫存目錄。
- 環境變數只有 `CUIRASS_SANDBOX`、`LANG=C.UTF-8`;`exec` 另加 `PATH`(`Policy.Exec` 各檔所在的資料夾)、`HOME`、`TMPDIR`(都是暫存目錄)。
- 工具印到 stdout、stderr 的內容丟掉。工具 panic → `工具執行失敗`。
- 每次呼叫結束(含逾時、中止)都殺掉整個 process 群組,背景程式活不過這次呼叫。
- `Limits.ToolTimeoutMs` 是新的單次工具呼叫上限,預設 60000(所有平台都生效,含主機呼叫的時間)。原本跑很久的工具要調大。
- `Limits.ToolMemoryMB`、`Limits.ToolProcesses` 不是硬上限:框架約每 20ms 量一次,配置得快的工具會先超過幾百 MiB 才被停,很多程式共用大量記憶體時會更多。機器記憶體接近 2 GiB 時要自己調低;要硬上限,把整個 agent 放進容器或 cgroup。設 0 是不准執行,沒有「不限制」的值。哪些記憶體不算,看 `docs/contract/tool-sandbox.md` 的「資源上限」。
- 每次呼叫多開一個 process,比同一個 process 跑慢。

### 5. 執行程式(`Policy.Exec`)

```go
Policy: cuirass.PolicyOptions{
	Exec: []string{"/usr/bin/git", "/usr/lib/git-core/git-remote-https"}, // 只收檔案,EvalSymlinks 後要是一般檔案
},
```

- `Policy.Exec` 只收檔案,不收資料夾。每一次 exec 都檢查,被執行的程式再開的程式也要列:`go build` 要列 `compile`、`asm`、`link` 等;`git` 要列 `git-core` 底下用到的子程式;腳本的直譯器也要列。macOS 的 `/bin/sh` 會再 exec 真正的 shell,那個也要列。
- 白名單擋的是「哪些檔案能被 exec」,不是「能跑哪些程式碼」:清單裡只要有直譯器(`sh`、`python`),就能執行任何讀得到的腳本。
- Linux 上動態連結的程式需要 `ld.so` 的執行權(核心以 exec 模式開它,拿掉的話動態連結的程式都跑不起來)。所以執行檔本身是動態連結時(例如 `-race` 或 cgo 編的),所有工具(包括 `none`)都能用 `ld.so <讀得到的 ELF>` 執行讀得到的程式;`Policy.Exec` 列了動態連結的程式時也一樣。被執行的程式仍在同一個沙箱裡,不會多出權限。
- `HOME` 指向每次呼叫的暫存目錄,所以 `go build` 每次都是冷快取,很慢。

### 6. 路徑與平台差異

- **Linux 需要核心 6.2 以上**(landlock ABI 3),而且只支援 amd64、arm64(seccomp 只有這兩個架構的號碼表)。比較舊的核心或其他架構上有工具時 `New` 回錯,只有 `none` 工具也一樣。
- **以 root 跑也沒有特權**:Linux 子 process 丟掉所有 capability,包括 root 繞過檔案權限的能力。`ReadDirs`、`WriteDirs`、`Policy.Exec` 要用一般的檔案權限就能存取。
- **給真實路徑**:macOS 上經過自己建的符號連結的路徑會被沙箱拒絕(`/etc`、`/tmp`、`/var` 這三個系統連結可以)。`Policy.ReadDirs`、`Policy.WriteDirs` 請給 `filepath.EvalSymlinks` 後的路徑。
- macOS 上 `ReadDirs` 含 `/Users` 時,工具列不出 `/Users` 這一層(底下的檔案不受影響):沙箱的自我檢查固定拒絕讀它。
- **macOS 的時區**:`none`、`fs` 工具讀不到時區資料,Go 的 `time.Local` 是 UTC;`exec` 工具執行的程式不受影響。要本地時間的話,由主機呼叫算好傳回。
- **macOS 的網路**:沙箱不管 `socket()` 本身,開得起來,但 `connect`、`bind`、`listen`、送封包都被拒,一樣碰不到網路。
- `Masking.Collect` 拿到的是 `Details` JSON 正規化後的值(`map[string]any`、`[]any`、`float64` 等),不是工具回的原始 Go 型別。所有平台都一樣。
- 其他平台(Windows、js、plan9 等)沒有沙箱:工具在同一個 process 跑,`fs`/`exec` 拒絕註冊,`Policy.Exec` 非空回錯。有工具時 `New` 寫一筆 `sandbox_unavailable` 稽核;有 `fs`/`exec` 工具時這筆先寫,再回拒絕的錯誤,所以建不起來的 agent 也會留下這一筆。

### 7. 沙箱做不到的事

- 記憶體與 process 數沒有硬上限:Linux、macOS 上由父 process 定期量,超過 `Limits.ToolMemoryMB`、`Limits.ToolProcesses` 一段才停得掉。要硬上限,把整個 agent 放進容器或 cgroup。
- macOS 擋不到 `setsid`、`setpgid`:被執行的程式自己呼叫就能離開 process 群組;工具自己換了群組之後才開的程式也在群組外。這些程式活過這次呼叫(仍在沙箱 profile 裡,`fs`、`exec` 工具開的還能寫 `WriteDirs`)。Linux 用 seccomp 擋住。跑工具的子 process 本身換了群組也一定被殺,逾時與中止不會因此卡住。
- Linux landlock ABI 低於 6(核心低於 6.12)時,任何工具都能送 signal 給同使用者的其他 process,包括父 process。
- Linux 上任何工具都能改同使用者擁有的檔的權限位元、時間與延伸屬性,也能把群組改成使用者自己所屬的群組(`chmod`、`chgrp` 等;改擁有者會失敗,capability 已全部丟掉),包括開放範圍外的檔:landlock 不管中繼資料,seccomp 也不擋,因為 `exec` 工具裡的 `cp -p`、`tar x`、`git` 會用到。內容仍讀不到、寫不到,但能把檔改成其他使用者讀得到。
- 用到 System V IPC(共享記憶體、號誌、訊息佇列)或 POSIX 訊息佇列的程式在沙箱裡跑不了:Linux 用 seccomp 擋(landlock 管不到,同使用者的 process 就能互相接上),macOS 的 profile 也不放行。
- seccomp 的 x86_64(amd64)分支只有號碼表的單元測試,沒有整合測試;Linux 整合測試只在 arm64 上跑過。
- `WriteDirs` 含暫存目錄的上層(`os.TempDir()`,Linux 通常是 `/tmp`)時,能寫那裡的其他程式可以把這次呼叫的暫存目錄換成符號連結,讓工具拿到別的目錄。別把暫存目錄的上層放進 `WriteDirs`。
- 工作全在主機呼叫裡的工具,沙箱隔離不到任何東西(見第 2 點)。
- macOS 上任何工具(包括 `none`)都讀得到 agent process 啟動時的環境變數與命令列參數(`sysctl` 的 `KERN_PROCARGS2`,沙箱擋不到),同使用者其他 process 的也讀得到。API 金鑰等祕密在 macOS 上不要放在啟動的環境變數或參數,改從檔案或鑰匙圈讀。Linux 讀 `/proc/<pid>/environ` 會被擋。

### 8. 用 `tc.HTTP` 的工具要標 `EffectsNetwork`

v0.1.12 或更早的版本,`tc.HTTP` 不分 `Effects` 都能用。現在只有 `EffectsNetwork` 的工具能用,其他工具呼叫會回 `工具未宣告 EffectsNetwork`;有 `HTTPAuth` 卻不是 `EffectsNetwork` 時,`New` 回錯。

- 只連網的工具:改標 `EffectsNetwork`。
- 又讀寫檔案又連網的工具:拆成兩個,或把要一起做的事放進主機呼叫。

## 從 v0.2.1 升級

- `password: 值`、`db_password = "值"`、`--password 值` 的值會遮成 `[REDACTED:password]`。工具結果、錯誤訊息與稽核會比以前多遮;讀程式碼的工具,寫死在程式裡的密碼模型也看不到。
- `client_secret: 值`、`api_key = "值"`、`--token 值` 的值像憑證時會遮成 `[REDACTED:secret]`。有數字的變數名與資源名稱(`secret: db-creds-2024`)也會被遮。

## 從 v0.2.0 升級到 v0.2.1

- 一次工具呼叫用超過 2048 MiB 記憶體,或同時開超過 256 個 process,會被停掉。原本就會用這麼多的工具(例如編譯大專案),要調高 `Limits.ToolMemoryMB`、`Limits.ToolProcesses`。
- Linux 的 `/proc` 掛了 `hidepid` 時,有工具的 `New` 會回錯:框架量不到工具用的資源。agent 是容器的 PID 1 時 `New` 看不出來,改成工具跑一下就被停,`tool_limit` 的原因是 `unmeasurable`。

## 從 v0.1.12 升級到 v0.2.0

### 一定要改的

1. `Consent` 改回 `cuirass.ConsentAnswer`,要寫明是誰核准的。沒改編譯不過;`OK` 是 `true` 但 `By` 沒填時,工具不執行。

   ```go
   // 舊
   Consent: func(ctx context.Context, r cuirass.ConsentRequest) (bool, error) {
   	return ask(ctx, r), nil
   },
   // 新
   Consent: func(ctx context.Context, r cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
   	return cuirass.ConsentAnswer{OK: ask(ctx, r), By: "alice"}, nil
   },
   ```

   `By` 能填什麼看「寫檔與使用者同意」。
2. 用 `tc.HTTP` 或 `HTTPAuth` 的工具,`Effects` 要標 `EffectsNetwork`。沒改的話,呼叫 `tc.HTTP` 會回錯,設了 `HTTPAuth` 的 `New` 就回錯。又讀寫檔案又連網的工具要拆開,看「遷移到沙箱」第 8 點。
3. 自己寫的 `AuditSink` 要多存 `AuditEvent` 的 `Run`、`Seq`、`Turn`、`By`。沒改也能編譯,只是紀錄裡沒有這些資料。`NewFileAudit` 已經會寫。

### 升級前先備份存檔

- 舊存檔可以在新版還原。設了新的 `Limits.TokensPerSession` 時,舊存檔沒有 token 用量,當成已用完。
- 新存檔不能拿回舊版還原(`Save` 與 `Budget` 的都是):舊版會當成壞存檔,額度用完。要退版就得用升級前的備份。

### 不用改,但行為不同

- 文字裡出現 `authorization` 時,那一行和後面兩個有內容的行整行遮掉。工具結果、錯誤訊息與稽核會比以前多遮。
- provider 的 `MaxTokens` 是 0 或負數時,請求改送 `Limits.MaxOutputTokens`(預設 4096)。
- token 用量比以前完整:加上 Anthropic 的快取、Google 的思考與工具提示。數字會變大。
- 超過 64 KiB 的 HTTP 錯誤訊息換成固定文字。
- hook 用 `runtime.Goexit` 結束一輪時(例如誤用 `t.FailNow`),agent 會停用。

### 新功能

- 規則用 `ctx.Calls()` 看先前執行過的工具,能擋「先讀機密、再往外送」。看「規則看先前的呼叫」。
- `Limits.TokensPerSession` 限制整個 session 的 token。看「額度存檔與還原」。
- `AgentOptions.Name` 設定 agent 名稱,多個 agent 可以共用一個稽核檔。

## 併發與時序契約(寫 hook 前必讀)

**下面這些 hook 必須能併發呼叫**:

- `AgentOptions.Audit`(`AuditSink.Write`)
- `Masking.Snapshot`
- `AgentOptions.Consent`:中止或逾時後不等它返回,被放棄的那次還在跑時,下一次同意可能已經在問
- `AgentOptions.Rewrite`(`ContentRewrite`)
- `HostCall.Run`:不同工具呼叫、不同 agent 會同時呼叫同一個 `Run`,被中止還沒返回的 `Run` 也可能跟下一輪重疊
- `Masking.HideResult`(保守起見):它也交給複核 `Ask` 的送出管線;目前複核請求不含工具結果,實際不會在那裡被呼叫

`NewFileAudit` 已上鎖。自己寫的實作要自己上鎖,或不碰共用狀態。

**中止或逾時之後,還有被放棄的 goroutine 在跑**。`Abort()`、`Prompt` 的 `ctx` 取消、`Dispose()` 或本輪逾時時,`Prompt` 馬上返回,不等不理會 `ctx` 的工作。這時:

- 工具的 `Execute`、驗證器(`Verifiers`)與它呼叫的 `Ask`,如果還沒回來,就成了被放棄的 goroutine,會一直跑到它們自己返回。Linux、macOS 上 `Execute` 跑在沙箱的子 process 裡,中止時整個 process 群組與子 process 本身馬上被殺掉(macOS 上離開群組的程式除外:被執行的程式自己呼叫 `setsid`,或工具換了群組之後才開的程式);還沒返回的主機呼叫 `Run` 在父 process,框架不等它,它會跑到自己返回。
- 它們在 `Prompt` 返回**之後**(甚至下一輪進行中)仍可能呼叫上面那些 hook:例如 `Ask` 會呼叫 `Masking.Snapshot` 與 `Rewrite`,被放棄的驗證器可能觸發稽核寫入。
- 它們的結果一律丟掉,寫不進對話紀錄、遮蔽集合與數字帳本。`Prompt` 返回之後,被放棄的 `Ask` 也不會再扣額度(還沒返回時扣到的那次算在這一輪)。
- 所以工具與驗證器要尊重 `ctx`:取消後盡快返回,不要在取消後還做有副作用的事。

其他 hook(`System`、`LeakSources`、`Masking.Collect`、`Policy.Rules`、`Policy.Confirm`、`Policy.PublicReason`、listener、`TurnTimeout`)只在這輪自己的 goroutine 上同步呼叫,不會併發。它們卡住,這輪就卡住,中止也救不回來。

**listener 與這些 hook 不可以同步呼叫 `Prompt`。** 新的那輪會排在自己這輪後面,兩邊互等,會卡死。要在事件裡接著問,用 goroutine:

```go
agent.On(func(e cuirass.Event) {
	if e.Type == cuirass.EventTurnEnd && e.Reason == "done" {
		go agent.Prompt(ctx, "接著問") // 不要同步呼叫
	}
})
```

萬一同步呼叫了,只有那個 `Prompt` 的 `ctx` 被取消(或逾時)、或另一個 goroutine 呼叫 `Dispose()`,才放得開。

## 額度存檔與還原

```go
st := agent.Budget()          // 存檔:可序列化成 JSON
b, _ := json.Marshal(st)
// …下次啟動…
var restored cuirass.BudgetState
_ = json.Unmarshal(b, &restored) // 壞值不回錯,而是標成用完
agent, err := cuirass.New(cuirass.AgentOptions{ /* … */ Restore: &restored })
```

還原的狀態不可信:任何壞值(負數、非整數、缺欄位、未知欄位、JSON 語法錯而留下零值)都讓**整個 session 的額度用完**,不會悄悄從 0 開始。

也可以限制整個 session 的 token(輸入加輸出),預設不限制:

```go
limit := 200_000
Policy: cuirass.PolicyOptions{Limits: cuirass.LimitsOptions{TokensPerSession: &limit}},
```

到了上限就不再呼叫模型,這輪以 `cap` 結束,最多超出一次呼叫。已用的量看 `agent.Budget().Tokens`(`nil` = 不知道)。provider 沒回報用量或中途斷掉時用估算,輸出寧可多算。舊版的存檔沒有這個數字,設了上限就當成已用完;新版的存檔不能拿回舊版還原。細節看契約 `docs/contract/session-token-limit.md`。

## session 存檔與還原

連對話紀錄、遮蔽集合一起存,重啟後接著用:

```go
key := loadKey() // 至少 32 bytes,自己保管;給了 SessionKey 就要給 Audit
agent, _ := cuirass.New(cuirass.AgentOptions{ /* … */ Audit: audit, SessionKey: key})
_ = agent.Prompt(ctx, "…")
blob, err := agent.Save() // 在 Prompt 返回後才存;一輪進行中會回錯
// …下次啟動…
agent, err = cuirass.New(cuirass.AgentOptions{ /* … */ Audit: audit, SessionKey: key, Session: blob})
```

- 存檔用 HMAC-SHA512 簽章。改過的、截斷的、金鑰不對的存檔,`New` 不回錯,而是**紀錄清空、額度用完**,並嘗試寫一筆 `session_restore_failed` 稽核(稽核寫入失敗不影響結果)。不會只還原一部分,也不會從 0 開始。
- agent 鎖死(額度用完、紀錄為空)時,先別用新的存檔蓋掉原本的,要另存(可能只是金鑰設錯)。稽核可能沒寫成,不要只靠它判斷;合法的鎖死存檔還原後也長這樣。
- 存檔沒有加密,對話原文、要遮蔽的敏感數字、工具資料都是明文,存放位置的權限自己管。同一把金鑰簽的存檔可以互換,不同使用者要用不同金鑰。
- `Session` 與 `Restore` 只能給一個。細節看契約 `docs/contract/session-restore.md`。

## 看得出被改過的稽核檔

`NewFileAudit` 寫的是一般文字檔,能寫它的人改完不留痕跡。要看得出來,改用 `NewSignedFileAudit`:每行用 HMAC-SHA512 簽章並編號。

```go
key := loadAuditKey() // 至少 32 bytes,自己保管,別跟 SessionKey 用同一把
audit, err := cuirass.NewSignedFileAudit(".agent-audit", key, nil)
if err != nil {
	return err
}
defer audit.(io.Closer).Close() // 沒關的話,之後驗證會多一筆 open-end
```

事後檢查。有輪替出去的舊檔就一起給,舊的在前:

```go
f, err := os.Open(".agent-audit/audit.log")
if err != nil {
	return err
}
defer f.Close()
rep, err := cuirass.VerifyAudit([][]byte{key}, f)
if err != nil {
	return err
}
fmt.Println("簽章正確的行數:", rep.Records)
for _, p := range rep.Problems {
	fmt.Printf("%s 第 %d 到 %d 行,編號 %d 到 %d\n", p.Kind, p.Line, p.LastLine, p.From, p.To)
}
```

| `Kind` | 意思 | 也可能只是 |
|---|---|---|
| `bad-line` | 這幾行被改過,或不是框架寫的 | 寫到一半斷電;改用簽章前的舊紀錄;少給了金鑰 |
| `missing` | 編號 `From` 到 `To` 不見了 | 沒給輪替出去的舊檔;順序給反;輪替當下掉的 |
| `out-of-order` | 編號重複或倒退 | 同一個檔給了兩次;順序給反 |
| `no-predecessor` | 上一次執行的紀錄不在 | 舊檔已經刪掉;順序給反 |
| `unknown-predecessor` | 開始寫的時候,前面沒有簽章正確的紀錄 | 接在沒簽章的檔後面;換了金鑰 |
| `open-end` | 沒有正常關閉 | 還在跑;被強制結束;沒呼叫 `Close` |

- `Problems` 是空的,而且 `Records` 大於 0,才算沒看到刪改。
- **看不出來的**:最後一次執行的紀錄整段被刪、整個檔被刪;多個 `NewSignedFileAudit` 寫同一個檔時,其中一個的紀錄整段被刪(多個 agent 共用同一個 sink 就沒有這個問題);對調不同 `chain` 的行(把某個 `chain` 的第一筆移到它接續的 `chain` 之前除外,會報 `no-predecessor`);把同一把金鑰簽的別的稽核目錄整段搬過來。只截掉最後幾筆時只有 `open-end`,跟被強制結束一樣。要抓到,就把 `rep.Chains` 定期存到別台機器,下次比對:`Last` 變小或整個 `ID` 不見,就是被刪。
- **擋不住的**:拿得到金鑰的人。金鑰放在工具讀不到的地方,每個稽核目錄一把;macOS 上別放在啟動的環境變數(見「7. 沙箱做不到的事」)。
- 換金鑰:用新金鑰建新的 sink,驗證時新舊兩把都給。
- 很長的欄位會截到 1024 字。其他寫檔規則跟 `NewFileAudit` 一樣。完整規則看契約 `docs/contract/audit-log.md`。

## 建立時的檢查

`New` 遇到下面任一情況回 `error`,不會帶著壞設定跑:

- 工具名不符 `^[a-zA-Z0-9_-]{1,64}$`、名稱重複、`effects` 無法辨識,或在 Linux、macOS 以外的平台是 `fs`/`exec`(那些平台沒有沙箱)。
- 工具 schema 不是根層 `type: object` 且 `additionalProperties: false`,或用了不支援的關鍵字(fail closed)。
- `Policy.Tools` 含未註冊的工具。`nil` = 全部已註冊工具;空切片 = 一個都不開。
- `Policy.Limits` 有負數或超過 2^53-1。沒填(`nil`)用預設值;`0` 是有效值。
- `Policy.ReadDirs`、`Policy.WriteDirs` 有不是絕對路徑、沒 Clean 過、是根目錄或打不開的資料夾。
- 有 `EffectsFSWrite`、`EffectsFS`、`EffectsExec` 工具或 `Policy.Confirm`,但沒設 `Consent` 或 `Audit`;`Limits.ConsentTimeoutMs` 是負數。
- `ToolDef.HostCalls` 有沒登記的主機呼叫;`HostCall` 名稱不合法、`Parameters` 不是封閉 schema、`Run` 是 nil。
- `HTTPHeaders` 的主機不在 `Policy.Hosts`、主機或 header 名稱重複、header 名稱不合法、值含 CR/LF/NUL;`ToolDef.HTTPAuth` 的主機沒設定 header,或工具不是 `EffectsNetwork`。
- Linux、macOS 上有工具時:沒在 `main` 開頭呼叫 `SandboxMain`、`SandboxMain` 呼叫兩次或名稱重複、工具沒用 `SandboxMain` 登記、同名工具的 `Effects`、`HostCalls`、`HTTPAuth` 與登記的不一致。
- `Policy.Exec` 有不是絕對路徑、沒 Clean 過、`EvalSymlinks` 後不是存在的一般檔案的項目(訊息以 `policy.exec:` 開頭);沒有沙箱的平台上 `Policy.Exec` 非空。
- 這台機器不能用沙箱:Linux 的 landlock ABI 低於 3(核心低於 6.2)、Linux 架構不是 amd64 或 arm64,macOS 的 `/usr/bin/sandbox-exec` 不存在或無法執行(含已在 App Sandbox 裡)。不會退回不隔離的跑法。
- `Tools` 為空時,上面三項沙箱相關的檢查都不做。
- `Policy.AuditFailure` 不是 `""`、`"halt"`、`"warn"`(打錯字不會悄悄變成 warn)。
- `LeakAllow` 有正規化後短於 20 字的句子(空字串或短句會讓外洩偵測失效)。
- 沒有 provider、provider 是 nil 或名稱重複、`InitialProvider` 找不到、`System` 是 nil。
- `SessionKey` 短於 32 bytes、有 `Session` 沒 `SessionKey`、`Session` 與 `Restore` 同時給、有 `SessionKey` 沒 `Audit`。存檔本身壞掉不算設定錯誤,不回錯(見上方「session 存檔與還原」)。

## 七層對照

| 層 | 做什麼 | OWASP |
|---|---|---|
| L1 Agent Core | 只認註冊的工具,沒有內建危險工具;系統提示詞每輪重設,前面加固定安全前言 | LLM06 |
| L2 授權 gate | 工具白名單、schema 驗證、開發者規則、每輪/每 session 次數上限;預設擋 | LLM06、LLM01、LLM10 |
| L3 工具層 | 封閉 schema;工具結果(含錯誤文字)先遮機密,再包成不可信資料;大小上限;唯讀檔案(`tc.FS`)只能讀 `ReadDirs`;寫檔(`tc.Write`)只能寫 `WriteDirs` | LLM05、LLM01、LLM02、LLM10 |
| L4 沙箱 | Linux(landlock + seccomp,核心 6.2 以上)、macOS(`sandbox-exec`)上,每次工具呼叫都在鎖住的子 process 裡跑,不分 `Effects`:一律斷網,只讀得到執行所需的系統路徑;`fs`/`exec` 另外能讀寫宣告的資料夾,只有 `exec` 能執行 `Policy.Exec` 的檔案;呼叫結束殺掉整個 process 群組。`tc.HTTP`、`tc.FS`、`tc.Write`、`tc.Host` 由父 process 依宣告代辦。機器不能用沙箱時 `New` 回錯,不退回。其他平台沒有沙箱:`fs`/`exec` 拒絕註冊,寫 `sandbox_unavailable`。限制見「遷移到沙箱」 | LLM06 |
| L5 狀態層 | `Agent.Save` 存整個 session(HMAC-SHA512 簽章),`AgentOptions.Session` 還原;壞存檔 fail closed | LLM04 |
| L6 稽核 | 工具呼叫、擋下、出口擋下、讀寫檔擋下、寫檔、同意與拒絕、逾時、工具逾時、主機呼叫、沙箱子 process 起不來或異常結束、沒有沙箱的平台、輸出攔截寫 JSON Lines(0600);只記宣告過的參數;`NewSignedFileAudit` 每行簽章,`VerifyAudit` 檢查有沒有被改過 | 可究責 |
| L7 執行範圍 | 可用工具、可連主機、讀檔只能讀 `ReadDirs`、寫檔只能寫 `WriteDirs`、可執行的檔案、主機呼叫、上限都強制;寫檔、`fs`/`exec` 與 `Confirm` 標記的呼叫要使用者同意 | LLM06 |

另外:有設 `Masking` 時,送到 remote provider 前,`local` 輪的敏感數字會依 `Masking` 遮掉(沒設就不遮);回答含系統提示詞會整則攔下。

## 注意

- **出口白名單的範圍**:`Policy.Hosts` 只管 `ToolCtx.HTTP`;provider 的請求只送到它設定的 `BaseURL`。`tc.HTTP` 只給宣告 `EffectsNetwork` 的工具,由父 process 代辦、照白名單。擋不到的:連網工具從一台主機讀、送到另一台;主機呼叫自己讀了又送;沒有沙箱的平台上,連網工具把自己的 `tc.HTTP` 存起來給別的工具用。Linux、macOS 上工具自己用 `net/http` 等會被沙箱擋下(Linux 連 socket 都開不了;macOS 開得了 socket,但 `connect`、`bind`、送封包都被拒);其他平台**擋不到**。工具請一律用 `tc.HTTP`,HTTP 以外的網路(資料庫等)改用主機呼叫。framework 自己的程式碼由 `TestNetworkSites` 鎖住:只有 `internal/repository/http.go`、`internal/repository/sse.go` 與 `internal/repository/providers/**` 可以連線。
- **唯讀檔案(`tc.FS`)**:`Policy.ReadDirs` 管 `tc.FS`(在父 process 讀)。Linux、macOS 上,只有 `fs`/`exec` 工具能在沙箱裡直接用 `os` 讀 `ReadDirs`;其他工具直接讀會被擋。沒有沙箱的平台上,工具自己用 `os.Open` 等**擋不到**。`tc.FS` 的行為:
  - 請求路徑不解 symlink,照字面比對:路徑大小寫不同(Windows 除外,那裡比對不分大小寫)、macOS `/var` 與 `/private/var` 對不上、相對路徑,一律擋(`blocked path`,寫 `fs_block` 稽核)。請用跟 `ReadDirs` 一致的路徑。
  - 資料夾裡指向絕對路徑的 symlink(例如 `current -> /var/log/app/x.log`)會被擋,就算目標在資料夾裡也一樣。只讀一般檔案,FIFO、裝置檔、資料夾都擋。類型在開檔之後才檢查,開裝置檔本身可能有副作用,也可能卡住,`ReadDirs` 裡不要放裝置檔。js、plan9 上有 `ReadDirs` 時 `New` 回錯(那裡的 `os.Root` 釘不住資料夾)。
  - 上限 2 MiB、內容必須是 UTF-8。但工具結果預設只留 200,000 bytes(`ToolResultBytes`),大檔直接回傳會被截掉大半;請在工具裡自己取尾端或先過濾。
  - `AuditFailure` 不填時,`fs-read` 工具跟 `fs`/`exec` 一樣稽核寫不進去就不執行(halt)。
- **寫檔(`tc.Write`)**:`Policy.WriteDirs` 管 `tc.Write`(在父 process 寫)。Linux、macOS 上,只有 `fs`/`exec` 工具能在沙箱裡直接用 `os` 寫 `WriteDirs`;其他工具直接寫會被擋。沒有沙箱的平台上,工具自己用 `os` 寫檔**擋不到**。`tc.Write` 的行為:
  - 路徑比對、symlink、平台限制都跟 `tc.FS` 一樣;擋下回 `blocked path`,寫 `fs_block` 稽核(Reason `write`)。成功寫 `fs_write`。稽核不記路徑。
  - 整檔寫入、原子替換:同資料夾先寫 `.cuirass-tmp-` 暫存檔再改名蓋過目標,失敗時目標不動。上層資料夾要已存在,開始寫時就釘住。覆寫會換成新的 inode:擁有者變成這個行程,hard link 不跟著更新。行程在寫到一半被砍掉時,可能留下 `.cuirass-tmp-` 暫存檔。
  - 新檔權限 0644(受 umask 影響);覆寫保留原檔權限。目標檔唯讀、或這個行程開不了來寫,就不蓋(`目標檔唯讀`)。只寫一般檔案,上限 2 MiB、內容必須是 UTF-8。
  - Windows 上的覆寫行為沒有測試覆蓋。
  - `AuditFailure` 不填時,`fs-write` 工具也是 halt。
- **保證範圍**:
  - 框架送給非 loopback provider 的請求,一定先經過送出管線;公開 API 沒有能看到或改走請求的管道。
  - 送給 remote 時遮什麼數字由 `Masking` 決定;沒設就不遮數字。local 訊息裡不是這次宣告的工具名稱換成 `masked_tool`,tool call ID 跟著換成 `masked_call_N`;同一個名稱或 ID 也出現在 remote 訊息時不換,所以 toolCall 與 toolResult 的名稱、ID 仍配得起來。`System()` 與 `Ask` 的 system 參數不經遮蔽。
  - 工具對外連線由 `Policy.Hosts` 與 `Rules` 管(工具拿到的參數可能含 local 輪的內容);開發者自己的程式連網,不在保證內。
- **連線一律由框架建**:公開 API 沒有注入 `http.Client`、`Transport` 的地方(`CreateDeps` 只有 `Audit`;`AgentOptions` 沒有 `Transport`;`StubOptions` 沒有看請求的 hook)。框架的所有對外連線(工具的 `tc.HTTP`、三家 provider)都**不讀** `HTTPS_PROXY` 等環境變數,傳輸也是全新建立,不複製 `http.DefaultTransport`:別的套件改過全域的 `DialContext`、`TLSClientConfig` 或整個換掉,都不影響框架。目前不支援 proxy。
- **privacy: local 只給 loopback**:provider 設定明填 `Privacy: local` 但 `BaseURL` 不是 loopback(localhost、127.x、::1)時,`CreateProvider` **回錯**(錯誤訊息含 provider 名稱),並寫一筆 `privacy_override` 稽核。local provider 撥號時還會再檢查一次實際連到的 IP:不是 loopback 就拒絕(例如 `localhost` 被解析成外部位址)。`privacy` 明填了 `"local"`、`"remote"` 以外的值(打錯字、大小寫不對、`null`)一律當 remote,也寫一筆 `privacy_override` 稽核。
- **檔案稽核(`NewFileAudit`、`NewSignedFileAudit`)的平台與目錄前提**:開檔用 `O_NOFOLLOW`,`audit.log` 是 symlink 就拒寫。非 unix 平台(Windows)擋不住 symlink,所以**一律拒寫**(`Write` 回 `false`),這些平台上不會有稽核檔。寫入失敗時呼叫 `warn`;`warn` 傳 `nil` 就寫到標準 log(stderr),不會沒聲音。稽核目錄本身是不是 symlink、上層目錄有沒有被換成 symlink **不檢查**:目錄要放在只有執行者可寫的位置,不要放在 `/tmp` 這類共用可寫的地方。第一次寫入之後會一直開著同一個檔;不用了就以 `audit.(io.Closer).Close()` 關掉,之後的 `Write` 回 `false`。`Agent.Dispose` 不會替你關。
- **輸出的連結與圖片**:每則送出的 `message`(包含出錯、中止的半截回答與帶工具呼叫的中間訊息)都會拿掉非 https 連結;markdown 圖片(行內、參考式、HTML `<img>` 等各種寫法)不論協定一律拿掉,因為畫面自動載入圖片時,網址本身就能把資料帶出去。判斷協定前先解開反斜線跳脫與 HTML entity。其他原始 HTML 標籤(`<video>`、`<iframe>`、`style` 等)的 `<` 一律換成 `&lt;`,畫面當文字顯示;程式碼裡的 `<Tag` 也會顯示成 `&lt;Tag`。
- **JSON 鍵值的機密**:工具結果裡鍵名以 key、token、secret、password、passwd、passphrase、pwd 結尾(不分大小寫)的字串值會被遮(例如 `"apiKey"`、`"DB_PASSWORD"`);`max_tokens`、`keyboard` 這類鍵不遮。數字值不遮。一般文字裡,只有密碼(`password: 值`、`--password 值`)與全大寫的 `NAME=值` 會依鍵名遮;`client_secret`、`api_key`、`token` 這類鍵名,值像憑證(8 個字以上、同時有英文字母和數字、沒有空白)才遮。
- **`text_delta` 在輸出檢查之前送出**。畫面要用最後的 `message` 事件(`Final: true`)內容取代串流文字:那則可能已被攔下或改寫(例如換成「已攔下」、拿掉不安全連結、加上未核對標記)。
- **驗證器失敗看 `Message.Unverified`**:這輪沒被中止、驗證器回 error 或 panic 時,最後那則 `message` 的 `Unverified` 是 `true`,回答文字不加任何句子(模型寫得出同樣的句子)。畫面要照這個欄位,在回答區外自己畫「這則回答未能完成核對」。驗證期間整輪逾時或被中止時不會送出最後那則 `message`,看 `turn_end` 的原因(例如 `timeout`)。`NumberVerifier` 的複核逾時不算驗證器失敗:數字照樣標 `⚠未核對`,`Unverified` 是 `false`。
- **`TurnTimeout`** 回 ≤ 0 代表「用 `Policy.Limits.TurnTimeoutMs`」。

## 授權

Apache-2.0,全文見 `LICENSE`。
