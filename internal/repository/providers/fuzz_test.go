//go:build test

package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 伺服器回什麼都一樣:不 panic,剛好以一個 done 結束,工具呼叫的參數一定是物件,錯誤訊息不帶金鑰。
// 輸入分兩份:串流本文,以及填進本文裡 ~ 的值。只改一長串 JSON 多半改壞格式,到不了欄位的判斷;值分開改才到得了。
// 平常 go test 只跑種子;真的產生隨機輸入用 mise run fuzz。
func FuzzProviderStream(f *testing.F) {
	const key = "cfg-Zq7Xw9KjV2mTb8Rf"
	for _, s := range []string{
		"", "data: null\n\n", "data: [1]\n\n", "data: {}\n\ndata: [DONE]\n\n", "data: {\"error\":{\"message\":\"bad " + key + "\"}}\n\n",
		// anthropic
		`data: {"type":"content_block_start","index":~,"content_block":{"type":"tool_use","id":"a","name":"t"}}` + "\n\n" +
			`data: {"type":"content_block_delta","index":~,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}` + "\n\n" +
			`data: {"type":"content_block_stop","index":~}` + "\n\n" + `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}` + "\n\n",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":~}}` + "\n\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":~}}` + "\n\n" + `data: {"type":"message_delta","delta":{"stop_reason":~},"usage":{"output_tokens":~}}` + "\n\n",
		`data: {"type":"error","error":{"type":"x","message":"` + key + `"}}` + "\n\n",
		// openai
		`data: {"choices":[{"delta":{"content":"hi","tool_calls":[{"index":~,"id":"a","function":{"name":"t","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n",
		`data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":~}}]},"finish_reason":~}],"usage":{"prompt_tokens":~}}` + "\n\n",
		`data: {"choices":[{"delta":{"tool_calls":[{"function":{"name":"t","arguments":"null"}}]},"finish_reason":"stop"}]}` + "\n\n",
		// google
		`data: {"candidates":[{"content":{"parts":[{"text":"hi","thought":true},{"functionCall":{"name":"t","args":~}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":~}}` + "\n\n",
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"t","args":{}}}]},"finishReason":~}]}` + "\n\n",
	} {
		for _, v := range []string{"0", "-1.5", "1e300", "null", "[0]", `{"a":1}`, `"text"`, `"tool_use"`, `"stop"`} {
			f.Add(s, v)
		}
	}
	var body string
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var ps []usecase.LLMProvider
	for _, api := range apis {
		c := cfg(api, "https://api.example.com")
		c.APIKey = key
		p, err := CreateProvider(c, CreateDeps{HTTP: client})
		if err != nil {
			f.Fatal(err)
		}
		ps = append(ps, p)
	}
	f.Fuzz(func(t *testing.T, in, val string) {
		if len(in) > 4096 || len(val) > 256 || strings.Count(in, "~") > 16 {
			return
		}
		in = strings.ReplaceAll(in, "~", val)
		body = in
		for i, p := range ps {
			var done *entity.Message
			for e := range p.Stream(context.Background(), usecase.LLMRequest{MaxTokens: 10}) {
				if done != nil {
					t.Fatalf("%s:done 之後還有事件\n輸入 %q", apis[i], in)
				}
				if e.Type == usecase.LLMEventDone {
					if e.Message == nil {
						t.Fatalf("%s:done 沒有訊息\n輸入 %q", apis[i], in)
					}
					done = e.Message
				}
			}
			if done == nil {
				t.Fatalf("%s:沒有 done\n輸入 %q", apis[i], in)
			}
			if !slices.Contains([]string{"stop", "length", "toolUse", "error"}, done.StopReason) || (done.StopReason == "error") != (done.ErrorMessage != "") {
				t.Fatalf("%s:結束原因 %q、錯誤 %q\n輸入 %q", apis[i], done.StopReason, done.ErrorMessage, in)
			}
			if strings.Contains(done.ErrorMessage, key) {
				t.Fatalf("%s:錯誤訊息帶金鑰 %q\n輸入 %q", apis[i], done.ErrorMessage, in)
			}
			for _, part := range done.Content {
				if part.Type == entity.PartToolCall && part.Args == nil {
					t.Fatalf("%s:工具呼叫沒有參數物件\n輸入 %q", apis[i], in)
				}
			}
			if _, err := json.Marshal(done); err != nil {
				t.Fatalf("%s:訊息無法序列化 %v\n輸入 %q", apis[i], err, in)
			}
		}
	})
}
