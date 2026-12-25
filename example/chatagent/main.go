// 終端機對話 agent:讀一行、問模型、印回答。工具白名單、沙箱、連結清理、提示詞外洩攔截由 cuirass 自動做。
//
//	go run ./example/chatagent                      # 離線,stub provider 照劇本回答
//	SPLASH_MODEL=<id> go run ./example/chatagent          # 本機 splash(先跑 splash serve)
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Mikimoto/cuirass"
)

// getPrice 是示範工具。放在套件層級:SandboxMain 與 New 要用同一份。
var getPrice = cuirass.ToolDef{
	Name:        "get_price",
	Description: "查股價",
	Parameters: cuirass.Schema{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           map[string]any{"symbol": map[string]any{"type": "string"}},
		"required":             []string{"symbol"},
	},
	Effects: cuirass.EffectsNone,
	Execute: func(_ context.Context, args map[string]any, _ cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		return cuirass.ToolOutput{Content: map[string]any{"symbol": args["symbol"], "close": 1000}}, nil
	},
}

func main() {
	// 一定要是第一行:沙箱的子 process 也是這個執行檔,會從這裡跑工具後結束
	cuirass.SandboxMain([]cuirass.ToolDef{getPrice})
	p, err := provider()
	if err == nil {
		err = run(context.Background(), os.Stdin, os.Stdout, p)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "錯誤:", err)
		os.Exit(1)
	}
}

// provider:有 SPLASH_MODEL 就接本機的 splash,沒有就用不連網路的 stub。
// SPLASH_MODEL 填 curl 127.0.0.1:8000/v1/models 回的 id;埠號跟 splash serve 一樣看 SPLASH_PORT,預設 8000。
func provider() (*cuirass.Provider, error) {
	if model := os.Getenv("SPLASH_MODEL"); model != "" {
		port := os.Getenv("SPLASH_PORT")
		if port == "" {
			port = "8000"
		}
		local := cuirass.Local // 明填 local:模型在本機跑,只准連 loopback
		return cuirass.CreateProvider(cuirass.ProviderConfig{
			Name: "splash", API: "openai-completions", Model: model,
			BaseURL: "http://127.0.0.1:" + port + "/v1", Privacy: &local,
		}, cuirass.CreateDeps{})
	}
	script := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
		{Text: "台積電收盤價 1000 元"},
	}
	return cuirass.NewStubProvider(cuirass.StubOptions{
		Name: "stub", Script: &script,
		FinalText: "離線示範已結束;開 splash serve 並設定 SPLASH_MODEL 才能繼續對話。", // 劇本用完後的回答
	}), nil
}

func run(ctx context.Context, in io.Reader, out io.Writer, p *cuirass.Provider) error {
	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{p},
		System:    func() string { return "你是台股助理。" },
		Tools:     []cuirass.ToolDef{getPrice},
		// 防護多數不用設;額度這類跟你的工具有關的才要寫
		Policy: cuirass.PolicyOptions{Limits: cuirass.LimitsOptions{PerTool: map[string]int{"get_price": 3}}},
	})
	if err != nil {
		return err
	}
	defer agent.Dispose()

	var streamed strings.Builder
	final := false
	agent.On(func(e cuirass.Event) {
		switch e.Type {
		case cuirass.EventTextDelta: // 邊收邊印,這是還沒檢查過的暫時文字
			fmt.Fprint(out, e.Text)
			streamed.WriteString(e.Text)
		case cuirass.EventToolStart:
			fmt.Fprintln(out, "[工具]", e.Name)
		case cuirass.EventToolBlocked:
			fmt.Fprintf(out, "[工具被擋] %s:%s\n", e.Name, e.Reason)
		case cuirass.EventMessage:
			if streamed.Len() > 0 {
				fmt.Fprintln(out)
			}
			// 每則訊息(含帶工具呼叫的中間訊息)都經過輸出檢查,可能被改寫或攔下:跟串流不同時以它為準
			if text := cuirass.TextOf(*e.Message); text != streamed.String() {
				fmt.Fprintln(out, "(上面的文字已被檢查改寫,以這段為準)\n"+text)
			}
			streamed.Reset()
			if !e.Final { // 帶工具呼叫的中間訊息:工具跑完還有下一則
				return
			}
			final = true
			if e.Message.ErrorMessage != "" { // 例如金鑰錯、連不上;Prompt 不回 error,錯誤在這裡
				fmt.Fprintln(out, "錯誤:", e.Message.ErrorMessage)
			}
			if e.Message.Unverified {
				fmt.Fprintln(out, "⚠ 這則回答未能完成核對")
			}
		case cuirass.EventTurnEnd: // 逾時或中止時沒有最終回答,已印的串流沒經過檢查
			if !final {
				fmt.Fprintf(out, "\n(這輪沒有完成:%s,上面的文字未經檢查)\n", e.Reason)
			}
			final = false
			streamed.Reset()
		}
	})

	sc := bufio.NewScanner(in)
	for fmt.Fprint(out, "> "); sc.Scan(); fmt.Fprint(out, "> ") {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			return nil
		}
		if err := agent.Prompt(ctx, line); err != nil {
			return err
		}
	}
	return sc.Err()
}
