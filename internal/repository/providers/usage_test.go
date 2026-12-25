//go:build test

package providers

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

type usageBody string

func (b usageBody) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}

// 快取、思考、工具提示的 token 都要算進用量,否則 session 的 token 上限會少算。
func TestProviderFullUsage(t *testing.T) {
	for api, body := range map[string]string{
		"anthropic-messages": `data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000}}}` + "\n\n" +
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}` + "\n\n" + `data: {"type":"message_stop"}` + "\n\n",
		// 出錯(工具參數被截斷)也要帶用量
		"openai-completions": `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"t","arguments":""}}]},"finish_reason":"length"}]}` + "\n\n" +
			`data: {"choices":[],"usage":{"prompt_tokens":3210,"completion_tokens":7}}` + "\n\n" + "data: [DONE]\n\n",
		"google-generative-ai": `data: {"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3010,"toolUsePromptTokenCount":200,"candidatesTokenCount":2,"thoughtsTokenCount":5}}` + "\n\n",
	} {
		p := mustCreate(t, cfg(api, "https://api.example.com"), CreateDeps{HTTP: &http.Client{Transport: usageBody(body)}})
		var u *entity.Usage
		for e := range p.Stream(context.Background(), usecase.LLMRequest{MaxTokens: 10}) {
			if e.Type == usecase.LLMEventDone {
				u = e.Message.Usage
			}
		}
		if u == nil || u.Input != 3210 || u.Output != 7 {
			t.Errorf("%s:%+v", api, u)
		}
	}
}
