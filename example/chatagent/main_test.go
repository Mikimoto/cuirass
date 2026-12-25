//go:build test

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// TestMain 照 main 先用 SandboxMain 登記工具:沙箱的子 process 也是這個測試 binary。
func TestMain(m *testing.M) {
	cuirass.SandboxMain([]cuirass.ToolDef{getPrice})
	os.Exit(m.Run())
}

func chat(t *testing.T, input string, steps ...cuirass.StubStep) string {
	t.Helper()
	p := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &steps})
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader(input), &out, p); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// 兩輪都印出回答,空行後結束;串流與最終回答相同時不出現改寫提示。
func TestChatTwoTurns(t *testing.T) {
	out := chat(t, "hi\nbye\n\n", cuirass.StubStep{Text: "你好"}, cuirass.StubStep{Text: "再見"})
	if !strings.Contains(out, "你好") || !strings.Contains(out, "再見") || strings.Contains(out, "以這段為準") {
		t.Fatalf("%q", out)
	}
	if n := strings.Count(out, "> "); n != 3 {
		t.Fatalf("提示字元 %d 次:%q", n, out)
	}
}

// 工具開始與被擋都要印一行,不能靜默。
func TestChatToolEvents(t *testing.T) {
	out := chat(t, "2330?\n",
		cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
		cuirass.StubStep{Text: "台積電收盤價 1000 元"})
	if !strings.Contains(out, "[工具] get_price") || !strings.Contains(out, "1000") {
		t.Fatalf("%q", out)
	}
	// 每輪最多查 3 次,第 4 次被額度擋下
	call := cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}}
	out = chat(t, "x\n", call, call, call, call, cuirass.StubStep{Text: "好"})
	if strings.Count(out, "[工具] get_price") != 3 || !strings.Contains(out, "[工具被擋] get_price") {
		t.Fatalf("%q", out)
	}
}

// 最後一行沒有換行(echo -n hi | go run)照常送出。
func TestChatLastLineWithoutNewline(t *testing.T) {
	if out := chat(t, "hi", cuirass.StubStep{Text: "收到"}); !strings.Contains(out, "收到") {
		t.Fatalf("%q", out)
	}
}

// 串流文字被輸出檢查改寫時,要印出以最終回答為準。
func TestChatFinalReplacesStream(t *testing.T) {
	out := chat(t, "hi\n", cuirass.StubStep{Text: "看 [這](javascript:alert(1))"})
	if !strings.Contains(out, "以這段為準") || !strings.Contains(out, "[連結已移除]") {
		t.Fatalf("%q", out)
	}
}

// 沒有 SPLASH_MODEL 時用內建劇本離線跑:查一次股價再回答。
func TestChatOfflineDemo(t *testing.T) {
	t.Setenv("SPLASH_MODEL", "")
	p, err := provider()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader("2330 收盤價?\n還有嗎\n"), &out, p); err != nil {
		t.Fatal(err)
	}
	// 劇本第一輪就用完;第二輪要說清楚離線示範結束,不能看起來像工具出錯
	if s := out.String(); !strings.Contains(s, "[工具] get_price") || !strings.Contains(s, "台積電收盤價 1000 元") ||
		!strings.Contains(s, "離線示範已結束") || strings.Contains(s, "stub:") {
		t.Fatalf("%q", s)
	}
}

// provider 回錯(例如金鑰打錯)時要印出錯誤,不能只印一行空白。
func TestChatProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
	}))
	defer srv.Close()
	p, err := cuirass.CreateProvider(cuirass.ProviderConfig{
		Name: "claude", API: "anthropic-messages", Model: "m", BaseURL: srv.URL, APIKey: "bad",
	}, cuirass.CreateDeps{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader("hi\n"), &out, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "錯誤:") {
		t.Fatalf("%q", out.String())
	}
}

// cancelOn 在輸出出現 mark 時取消 ctx,模擬使用者中途中止。
type cancelOn struct {
	bytes.Buffer
	mark   string
	cancel context.CancelFunc
}

func (w *cancelOn) Write(b []byte) (int, error) {
	n, err := w.Buffer.Write(b)
	if strings.Contains(w.String(), w.mark) {
		w.cancel()
	}
	return n, err
}

// 這輪被中止、沒有最終回答時,要說上面的文字未經檢查。
func TestChatTurnAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	script := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
		{Text: "台積電收盤價 1000 元"},
	}
	p := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &script})
	out := &cancelOn{mark: "[工具]", cancel: cancel}
	_ = run(ctx, strings.NewReader("x\n"), out, p)
	if s := out.String(); !strings.Contains(s, "這輪沒有完成") || strings.Contains(s, "1000 元") {
		t.Fatalf("%q", s)
	}
}

// sse 把 Anthropic Messages 串流事件寫成 SSE。
func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		_, _ = w.Write([]byte("data: " + e + "\n\n"))
	}
}

// 模型先寫文字再呼叫工具時,中間訊息也經過連結清理:畫面要換成清理後的版本。
func TestChatIntermediateMessageRewritten(t *testing.T) {
	const start = `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			sse(w, start,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"看 [這](javascript:alert(1))"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"get_price","input":{}}}`,
				`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"symbol\":\"2330\"}"}}`,
				`{"type":"content_block_stop","index":1}`,
				`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
				`{"type":"message_stop"}`)
			return
		}
		sse(w, start,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"完"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
			`{"type":"message_stop"}`)
	}))
	defer srv.Close()
	p, err := cuirass.CreateProvider(cuirass.ProviderConfig{
		Name: "claude", API: "anthropic-messages", Model: "m", BaseURL: srv.URL, APIKey: "k",
	}, cuirass.CreateDeps{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader("x\n"), &out, p); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "以這段為準") || !strings.Contains(s, "[連結已移除]") || !strings.Contains(s, "完") {
		t.Fatalf("%q", s)
	}
}

// 設 SPLASH_MODEL 時接本機 splash(OpenAI 相容 API),埠號照 SPLASH_PORT。
func TestChatSplashProvider(t *testing.T) {
	var model, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range []string{
			`{"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"嗨"},"finish_reason":null}]}`,
			`{"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`[DONE]`,
		} {
			_, _ = w.Write([]byte("data: " + e + "\n\n"))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv("SPLASH_MODEL", "qwen-test")
	t.Setenv("SPLASH_PORT", u.Port())
	p, err := provider()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), strings.NewReader("hi\n"), &out, p); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/chat/completions" || model != "qwen-test" || !strings.Contains(out.String(), "嗨") {
		t.Fatalf("path=%q model=%q out=%q", path, model, out.String())
	}
}
