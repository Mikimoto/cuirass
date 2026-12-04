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
- 連網有白名單:工具用 framework 給的 `tc.HTTP` 連線,只連得到白名單上的 https 主機,不跟轉址。工具自己用 `net/http` 目前擋不到,要等沙箱。
- 讀檔有白名單:宣告 `EffectsFSRead` 的工具用 `tc.FS` 讀檔,只讀得到 `Policy.ReadDirs` 裡的一般檔案。工具自己用 `os` 讀檔擋不到,這不是沙箱。
- 寫檔要使用者同意:宣告 `EffectsFSWrite` 的工具用 `tc.Write` 寫檔,只寫得到 `Policy.WriteDirs` 裡的檔案,而且每次呼叫前都先問你的 `Consent`。其他工具也可以用 `Policy.Confirm` 標成要問。
- 機密先遮再送:工具結果先遮掉機密才給模型看;回答照抄系統提示詞時,最後那則訊息整則攔下;送去雲端模型前,可以先遮掉敏感數字。
- 數字可以核對:加上 `NumberVerifier`,回答裡對不到工具資料的數字會標出來。
- 出事查得到:設了稽核,工具呼叫、被規則或上限擋下、連線被擋、輸出被攔,都會寫一筆。

還沒做的:沙箱(執行指令的工具與 `EffectsFS` 現在一律拒絕註冊;讀檔用 `EffectsFSRead`,寫檔用 `EffectsFSWrite`)。細節看下方「七層對照」。想直接跑看看,跳到下方「最小範例」。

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
- Network allowlist: tools connect through the framework's `tc.HTTP`, which only reaches allowlisted HTTPS hosts and does not follow redirects. A tool that uses `net/http` directly is not blocked yet; that needs the sandbox.
- File read allowlist: tools that declare `EffectsFSRead` read files through `tc.FS`, which only reads regular files inside `Policy.ReadDirs`. A tool that uses `os` directly is not blocked; this is not a sandbox.
- File writes need user consent: tools that declare `EffectsFSWrite` write files through `tc.Write`, which only writes inside `Policy.WriteDirs`, and every call asks your `Consent` hook first. `Policy.Confirm` can mark other tool calls as needing consent too.
- Secrets are masked first: tool results are masked before the model sees them; a final answer that copies the system prompt is blocked entirely; sensitive numbers can be masked before a request goes to a cloud model.
- Numbers can be checked: with `NumberVerifier`, numbers in an answer that don't match tool data are flagged.
  - Custom units: set `AgentOptions.NumberUnits: []cuirass.NumberUnit{{Name: "SOL", Mult: 1e9}}` and "1.5 SOL" or "1.5SOL" matches 1,523,000,000 lamports from any tool, at any nesting depth. Masking uses the same units, so a value the verifier can match is also masked before a request goes to a cloud model.
  - Matching uses the answer's own precision on the unit's scale, so a coarse answer matches a wider range ("3 K" matches 2,500 to 3,499). Built-in units (億, 萬, 千元) work the same way. The 0.5% tolerance stays fixed, and custom units can't override built-in ones.
  - Units are case-sensitive and must not be followed by an ASCII letter or digit: with `K` registered, "1.5k" and "12.5Kg" are not units.
  - Invalid units make `New` return an error (`ExtractNumbers` and `FindUnverified` panic): `Name` must be 1 to 16 ASCII letters with no duplicates, and `Mult` must be finite and greater than 1.
- Traceable: with an audit sink, tool calls, rule or limit blocks, blocked connections, and blocked output are each logged.
- Sessions can be saved: `Agent.Save` returns an HMAC-SHA512-signed blob (history, budget, masking state); pass it back as `AgentOptions.Session` with the same `SessionKey`. A tampered, truncated, or wrongly keyed blob does not error: history is cleared, the budget is exhausted, and a `session_restore_failed` audit event is attempted (a failing audit sink does not change the outcome). A locked agent (exhausted budget, empty history) can also come from a valid locked blob, so while locked, save to a new location instead of overwriting the original blob.

Not done yet: the sandbox (tools that run commands and `EffectsFS` are refused at registration; read files with `EffectsFSRead`, write files with `EffectsFSWrite`).

**Install**

```sh
go get github.com/Mikimoto/cuirass
```

Needs Go 1.27 or later. Import only the root package `github.com/Mikimoto/cuirass`.

The rest of this README is in Traditional Chinese, but the code speaks for itself. Good places to start: the number-checking example right below, 最小範例 (minimal example), 接真的模型 (connecting real models), 自定義工具 (custom tools), and 七層對照 (the seven layers mapped to OWASP). Runnable examples are in `example/`.

## 看一個例子:數字核對

模型常把數字算錯或講錯。cuirass 會核對最終回答裡的數字:對不到工具資料的,先請模型複核,複核不認可就在那一行標上 `⚠未核對`,對得上的不動。下面用假的模型(stub,照劇本回答、不連網路)示範:它查到匯率 32.15,卻把 100 美元算成 3150 新台幣:

```go
script := []cuirass.StubStep{
	{ToolCall: &cuirass.StubCall{Name: "get_rate", Args: map[string]any{}}},
	{Text: "匯率 32.15\n100 美元約 3150 新台幣"},
	{Text: "[]"}, // 複核回覆:這裡寫死不認可(真的模型會依工具資料判斷)
}
provider := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &script})

getRate := cuirass.ToolDef{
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
```

輸出:

```
工具: get_rate 錯誤: false
回答: 匯率 32.15
100 美元約 3150 新台幣 ⚠未核對

有 1 個數字無法對到工具資料
結束: done
```

完整程式在 `example/example_test.go` 的 `ExampleNumberVerifier`,`go test` 會核對這段輸出。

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

需要 Go 1.27 以上。依賴只有標準函式庫與 `golang.org/x/text`。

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
| `mise run vuln` | `govulncheck` 弱點掃描(需要網路) |
| `mise run release <vX.Y.Z>` | 發版前檢查;預設只印出要做的事,加 `--yes` 才建 tag 與 release |
| `mise run test:release` | 在暫存 repo 驗證 release 的檢查 |

測試檔都帶 `test` build tag,直接跑要用 `go test -tags test ./...`;gopls 要設 `"buildFlags": ["-tags=test"]`。白箱測試留在 `internal/` 各套件目錄,其餘測試都放 `tests/`:

| 目錄 | 放什麼 |
|---|---|
| `tests/` | 使用者角度的測試,只能用公開 API(`layers_test.go` 會擋 import internal);掃原始碼的守門測試(分層、對外連線、公開 API 形狀) |
| `tests/internal/<路徑>` | 需要 internal 的外部測試,路徑對應原始碼;`tests/internal/root` 是根套件,透過 `testing.go`(只在 test tag 建置存在)拿未匯出成員 |
| `example/` | 教學範例,也是測試:`ExampleNew`、自己寫一個 coding agent(`example/codingagent`)、會動手退款但有煞車的客服(`example/refundagent`) |

### 行為契約(IMP)

對外行為先寫成契約再實作。`docs/contract/behaviors.md` 是行為清單,每個行為對到一份 `docs/contract/<id>.md`,裡面寫義務、原因,以及守住它的測試名稱。改對外行為時先改契約,新測試也要加進契約的 `tests`。檢查每個行為都有契約、契約列的測試都存在:

```sh
python3 scripts/imp-check.py --root .
```

## 最小範例

用 stub provider,不碰網路。這段就是 `example/example_test.go` 的 `ExampleNew`,`go test` 會核對輸出:

```go
script := []cuirass.StubStep{
	{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
	{Text: "台積電收盤價 1000 元"},
}
provider := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &script})

getPrice := cuirass.ToolDef{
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
```

接真的模型(其他廠商與本機模型見下一節「接真的模型」):

```go
audit := cuirass.NewFileAudit(".agent-audit", func(msg string) { log.Println(msg) })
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
	Tools: []cuirass.ToolDef{{
		Name:        "quote",
		Description: "查股價",
		Parameters: cuirass.Schema{ // 必須封閉
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{"code": map[string]any{"type": "string"}},
			"required":   []string{"code"},
		},
		Effects:   cuirass.EffectsNetwork,
		AuditArgs: []string{"code"},
		// 一定要用 tc.HTTP:只有它受主機白名單管
		Execute: func(ctx context.Context, args map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
			r, err := tc.HTTP(ctx, "https://api.example.com/quote/"+url.PathEscape(args["code"].(string)), cuirass.HTTPOptions{})
			if err != nil {
				return cuirass.ToolOutput{}, err
			}
			return cuirass.ToolOutput{Content: r.Body}, nil
		},
	}},
	Policy: cuirass.PolicyOptions{Hosts: []string{"api.example.com"}},
	Audit:  audit,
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
err = agent.Prompt(ctx, "2330 現在多少?")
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

- **金鑰不要寫死**:用環境變數或 secret manager。provider 的錯誤訊息會先把這把金鑰遮掉才回傳。
- **本機模型是 `local`,雲端是 `remote`**:沒填 `Privacy` 時,loopback 位址(localhost、127.x、::1)而且沒有自訂 `Headers` 的算 `local`,其他一律 `remote`。有設 `Masking` 時,`local` 輪的敏感數字送去 `remote` provider 之前會遮掉。明填 `Privacy: &local` 可以多一道保險:位址不是 loopback 就直接回錯,撥號時也只准連 loopback IP。反過來,本機轉發到雲端的服務(例如 `fm serve` 的 `pcc` 模型)位址是 loopback,要明填 `Privacy: &remote`。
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

工具是 agent 能做的事。每個工具是一個 `cuirass.ToolDef`,放進 `AgentOptions.Tools`:

| 欄位 | 說明 |
|---|---|
| `Name` | 模型呼叫時用的名字,符合 `^[a-zA-Z0-9_-]{1,64}$`,不能重複 |
| `Description` | 告訴模型這個工具做什麼、什麼時候用 |
| `Parameters` | 參數的 JSON Schema。根層必須是 `"type": "object"` 加 `"additionalProperties": false` |
| `Effects` | 工具會碰到什麼:`EffectsNone`(只在記憶體裡算)、`EffectsNetwork`(會連網)或 `EffectsFSRead`(透過 `tc.FS` 只讀 `Policy.ReadDirs` 內的一般檔案;其他工具呼叫 `tc.FS` 會回錯)或 `EffectsFSWrite`(透過 `tc.Write` 只寫 `Policy.WriteDirs` 內的檔案,每次呼叫前都要 `Consent` 同意;`tc.FS` 也能用)。`EffectsFS`、執行指令(`exec`)要等沙箱完成,現在註冊會失敗 |
| `Execute` | 真正做事的函式 |
| `AuditArgs` | 哪些參數可以寫進稽核紀錄;沒列的不記 |

下面是一個查天氣的工具,也示範怎麼用規則和次數上限管住它:

```go
getWeather := cuirass.ToolDef{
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
```

framework 在工具前後替你做的事:

- **呼叫前**:工具不在 `Policy.Tools`、參數不符 schema、被規則擋下、使用者不同意,工具都不會執行,模型看到的是被擋的原因。超過次數上限時也不會執行,而且這輪直接以 `cap` 結束。
- **呼叫後**:結果先遮掉機密、再依 `ToolResultBytes` 截斷,最後包成不可信資料才交給模型。所以工具回傳的內容就算夾帶「忽略前面的指示」這類文字,模型也知道那只是資料。
- **出錯時**:`Execute` 回 Go `error` 或 panic,這次呼叫算失敗,模型看到遮蔽過的錯誤訊息。模型能自己修正的錯誤,建議回 `IsError: true` 並寫清楚原因。

寫工具時的原則:

- `Parameters` 只用支援的關鍵字:`type`、`properties`、`required`、`additionalProperties`、`items`、`enum`、`const`、`anyOf`、`minimum`、`maximum`、`exclusiveMinimum`、`minLength`、`maxLength`、`minItems`、`maxItems`、`pattern`、`description`、`title`、`default`。用了其他的(例如 `$ref`、`oneOf`、`format`),`New` 會回 error。
- 參數盡量收窄:能用 `enum` 就不要開放任意字串,字串加 `maxLength`,數字加 `minimum`/`maximum`。
- `Effects` 照實宣告。會連網的工具不要標成 `EffectsNone`,讀寫檔案的工具不要為了過關改標別的。
- 不要在工具裡自己用 `net/http` 連網,那樣白名單擋不到。

完整的多工具範例看 `example/codingagent`;用規則、次數上限與稽核管住會動到錢的工具,看 `example/refundagent`。

### 寫檔與使用者同意

```go
save := cuirass.ToolDef{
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
agent, err := cuirass.New(cuirass.AgentOptions{
	// …
	Tools:  []cuirass.ToolDef{save},
	Policy: cuirass.PolicyOptions{
		WriteDirs: []string{"/home/me/notes"}, // tc.Write 能寫的資料夾,規則同 ReadDirs
		// 其他工具也要問:回 true 就問(panic 也算要問)
		Confirm: func(name string, args map[string]any) bool { return name == "send_mail" },
	},
	Audit: audit, // 要問同意時必填
	Consent: func(ctx context.Context, req cuirass.ConsentRequest) (bool, error) {
		return askUser(ctx, req.Tool, req.Args) // req.Args 是完整參數,只給使用者看,稽核仍只記 AuditArgs
	},
})
```

- 有 `EffectsFSWrite` 工具或設了 `Confirm`,`Consent` 與 `Audit` 都必填,不然 `New` 回錯。
- 拒絕、hook 回錯或 panic、等超過 `Limits.ConsentTimeoutMs`(預設 120000;`0` 不問直接當逾時)都擋下,寫 `consent_denied`;同意寫 `consent_granted`,這筆寫不進去就不執行。被擋的呼叫照樣算額度。
- 一次同意只涵蓋這一次呼叫:`Execute` 返回後 `tc.Write` 就失效,工具把它留到之後用也寫不進去。
- 等候同意的時間算進這輪的逾時。中止或逾時時不等 hook,`Consent` 拿到的 `ctx` 會被取消,請看 `ctx` 盡快返回。

## 併發與時序契約(寫 hook 前必讀)

**下面這些 hook 必須能併發呼叫**:

- `AgentOptions.Audit`(`AuditSink.Write`)
- `Masking.Snapshot`
- `AgentOptions.Consent`:中止或逾時後不等它返回,被放棄的那次還在跑時,下一次同意可能已經在問
- `AgentOptions.Rewrite`(`ContentRewrite`)
- `Masking.HideResult`(保守起見):它也交給複核 `Ask` 的送出管線;目前複核請求不含工具結果,實際不會在那裡被呼叫

`NewFileAudit` 已上鎖。自己寫的實作要自己上鎖,或不碰共用狀態。

**中止或逾時之後,還有被放棄的 goroutine 在跑**。`Abort()`、`Prompt` 的 `ctx` 取消、`Dispose()` 或本輪逾時時,`Prompt` 馬上返回,不等不理會 `ctx` 的工作。這時:

- 工具的 `Execute`、驗證器(`Verifiers`)與它呼叫的 `Ask`,如果還沒回來,就成了被放棄的 goroutine,會一直跑到它們自己返回。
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

## 建立時的檢查

`New` 遇到下面任一情況回 `error`,不會帶著壞設定跑:

- 工具名不符 `^[a-zA-Z0-9_-]{1,64}$`、名稱重複、`effects` 是 `fs`/`exec`(要等 L4 沙箱 [#6](https://github.com/Mikimoto/cuirass/issues/6))或無法辨識。
- 工具 schema 不是根層 `type: object` 且 `additionalProperties: false`,或用了不支援的關鍵字(fail closed)。
- `Policy.Tools` 含未註冊的工具。`nil` = 全部已註冊工具;空切片 = 一個都不開。
- `Policy.Limits` 有負數或超過 2^53-1。沒填(`nil`)用預設值;`0` 是有效值。
- `Policy.ReadDirs`、`Policy.WriteDirs` 有不是絕對路徑、沒 Clean 過、是根目錄或打不開的資料夾。
- 有 `EffectsFSWrite` 工具或 `Policy.Confirm`,但沒設 `Consent` 或 `Audit`;`Limits.ConsentTimeoutMs` 是負數。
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
| L4 沙箱 | 未實作([#6](https://github.com/Mikimoto/cuirass/issues/6)):`Effects` 為 `fs`/`exec` 的工具註冊時直接拒絕;`tc.FS`、`tc.Write` 不是沙箱 | LLM06 |
| L5 狀態層 | `Agent.Save` 存整個 session(HMAC-SHA512 簽章),`AgentOptions.Session` 還原;壞存檔 fail closed | LLM04 |
| L6 稽核 | 工具呼叫、擋下、出口擋下、讀寫檔擋下、寫檔、同意與拒絕、逾時、輸出攔截寫 JSON Lines(0600);只記宣告過的參數 | 可究責 |
| L7 執行範圍 | 可用工具、可連主機、讀檔只能讀 `ReadDirs`、寫檔只能寫 `WriteDirs`、上限都強制;寫檔與 `Confirm` 標記的呼叫要使用者同意 | LLM06 |

另外:有設 `Masking` 時,送到 remote provider 前,`local` 輪的敏感數字會依 `Masking` 遮掉(沒設就不遮);回答含系統提示詞會整則攔下。

## 注意

- **出口白名單的範圍**:`Policy.Hosts` 只管 `ToolCtx.HTTP`;provider 的請求只送到它設定的 `BaseURL`。工具自己用 `net/http` 等**擋不到**,要等 L4 沙箱([#6](https://github.com/Mikimoto/cuirass/issues/6))才真正強制。工具請一律用 `tc.HTTP`。framework 自己的程式碼由 `TestNetworkSites` 鎖住:只有 `internal/repository/http.go`、`internal/repository/sse.go` 與 `internal/repository/providers/**` 可以連線。
- **唯讀檔案(`tc.FS`)不是沙箱**:`Policy.ReadDirs` 只管 `tc.FS`;工具自己用 `os.Open` 等**擋不到**。`tc.FS` 的行為:
  - 請求路徑不解 symlink,照字面比對:路徑大小寫不同(Windows 除外,那裡比對不分大小寫)、macOS `/var` 與 `/private/var` 對不上、相對路徑,一律擋(`blocked path`,寫 `fs_block` 稽核)。請用跟 `ReadDirs` 一致的路徑。
  - 資料夾裡指向絕對路徑的 symlink(例如 `current -> /var/log/app/x.log`)會被擋,就算目標在資料夾裡也一樣。只讀一般檔案,FIFO、裝置檔、資料夾都擋。類型在開檔之後才檢查,開裝置檔本身可能有副作用,也可能卡住,`ReadDirs` 裡不要放裝置檔。js、plan9 上有 `ReadDirs` 時 `New` 回錯(那裡的 `os.Root` 釘不住資料夾)。
  - 上限 2 MiB、內容必須是 UTF-8。但工具結果預設只留 200,000 bytes(`ToolResultBytes`),大檔直接回傳會被截掉大半;請在工具裡自己取尾端或先過濾。
  - `AuditFailure` 不填時,`fs-read` 工具跟 `fs`/`exec` 一樣稽核寫不進去就不執行(halt)。
- **寫檔(`tc.Write`)也不是沙箱**:`Policy.WriteDirs` 只管 `tc.Write`;工具自己用 `os` 寫檔**擋不到**。`tc.Write` 的行為:
  - 路徑比對、symlink、平台限制都跟 `tc.FS` 一樣;擋下回 `blocked path`,寫 `fs_block` 稽核(Reason `write`)。成功寫 `fs_write`。稽核不記路徑。
  - 整檔寫入、原子替換:同資料夾先寫 `.cuirass-tmp-` 暫存檔再改名蓋過目標,失敗時目標不動。上層資料夾要已存在,開始寫時就釘住。覆寫會換成新的 inode:擁有者變成這個行程,hard link 不跟著更新。行程在寫到一半被砍掉時,可能留下 `.cuirass-tmp-` 暫存檔。
  - 新檔權限 0644(受 umask 影響);覆寫保留原檔權限。目標檔唯讀、或這個行程開不了來寫,就不蓋(`目標檔唯讀`)。只寫一般檔案,上限 2 MiB、內容必須是 UTF-8。
  - Windows 上的覆寫行為沒有測試覆蓋。
  - `AuditFailure` 不填時,`fs-write` 工具也是 halt。
- **保證範圍**:
  - 框架送給非 loopback provider 的請求,一定先經過送出管線;公開 API 沒有能看到或改走請求的管道。
  - 送給 remote 時遮什麼由 `Masking` 決定;沒設就不遮任何內容。`System()` 與 `Ask` 的 system 參數不經遮蔽。
  - 工具對外連線由 `Policy.Hosts` 與 `Rules` 管(工具拿到的參數可能含 local 輪的內容);開發者自己的程式連網,不在保證內。
- **連線一律由框架建**:公開 API 沒有注入 `http.Client`、`Transport` 的地方(`CreateDeps` 只有 `Audit`;`AgentOptions` 沒有 `Transport`;`StubOptions` 沒有看請求的 hook)。框架的所有對外連線(工具的 `tc.HTTP`、三家 provider)都**不讀** `HTTPS_PROXY` 等環境變數,傳輸也是全新建立,不複製 `http.DefaultTransport`:別的套件改過全域的 `DialContext`、`TLSClientConfig` 或整個換掉,都不影響框架。目前不支援 proxy。
- **privacy: local 只給 loopback**:provider 設定明填 `Privacy: local` 但 `BaseURL` 不是 loopback(localhost、127.x、::1)時,`CreateProvider` **回錯**(錯誤訊息含 provider 名稱),並寫一筆 `privacy_override` 稽核。local provider 撥號時還會再檢查一次實際連到的 IP:不是 loopback 就拒絕(例如 `localhost` 被解析成外部位址)。`privacy` 明填了 `"local"`、`"remote"` 以外的值(打錯字、大小寫不對、`null`)一律當 remote,也寫一筆 `privacy_override` 稽核。
- **檔案稽核(`NewFileAudit`)的平台與目錄前提**:開檔用 `O_NOFOLLOW`,`audit.log` 是 symlink 就拒寫。非 unix 平台(Windows)擋不住 symlink,所以**一律拒寫**(`Write` 回 `false`),這些平台上不會有稽核檔。寫入失敗時呼叫 `warn`;`warn` 傳 `nil` 就寫到標準 log(stderr),不會沒聲音。稽核目錄本身是不是 symlink、上層目錄有沒有被換成 symlink **不檢查**:目錄要放在只有執行者可寫的位置,不要放在 `/tmp` 這類共用可寫的地方。
- **輸出的連結與圖片**:每則送出的 `message`(包含出錯、中止的半截回答與帶工具呼叫的中間訊息)都會拿掉非 https 連結;markdown 圖片 `![…](…)` 不論協定一律拿掉,因為畫面自動載入圖片時,網址本身就能把資料帶出去。
- **JSON 鍵值的機密**:工具結果裡鍵名以 key、token、secret、password、passwd、pwd 結尾(不分大小寫)的字串值會被遮(例如 `"apiKey"`、`"DB_PASSWORD"`);`max_tokens`、`keyboard` 這類鍵不遮。數字值不遮。
- **`text_delta` 在輸出檢查之前送出**。畫面要用最後的 `message` 事件(`Final: true`)內容取代串流文字:那則可能已被攔下或改寫(例如換成「已攔下」、拿掉不安全連結、加上未核對標記)。
- **驗證器失敗看 `Message.Unverified`**:這輪沒被中止、驗證器回 error 或 panic 時,最後那則 `message` 的 `Unverified` 是 `true`,回答文字不加任何句子(模型寫得出同樣的句子)。畫面要照這個欄位,在回答區外自己畫「這則回答未能完成核對」。驗證期間整輪逾時或被中止時不會送出最後那則 `message`,看 `turn_end` 的原因(例如 `timeout`)。`NumberVerifier` 的複核逾時不算驗證器失敗:數字照樣標 `⚠未核對`,`Unverified` 是 `false`。
- **`TurnTimeout`** 回 ≤ 0 代表「用 `Policy.Limits.TurnTimeoutMs`」。

## 授權

Apache-2.0,全文見 `LICENSE`。
