//go:build test

package usecase_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

// 不是 EffectsNetwork 的工具有 HTTPAuth、HTTPHeaders 的主機不在 Policy.Hosts、HTTPAuth 的主機沒設定 header、主機或 header 名稱(不分大小寫)重複、
// header 名稱不是 token、值含 CR/LF/NUL → New 回錯(訊息不帶值);主機比對不分大小寫。
func TestHTTPAuthNewErrors(t *testing.T) {
	auth := func(hosts ...string) entity.ToolDef {
		return agentTool(func(d *entity.ToolDef) { d.Effects, d.HTTPAuth = entity.EffectsNetwork, hosts })
	}
	noNet := func(e entity.Effects) entity.ToolDef {
		d := auth("a.com")
		d.Effects = e
		return d
	}
	cases := []struct {
		hosts   []string
		headers map[string]map[string]string
		tool    entity.ToolDef
		want    string
	}{
		{[]string{"api.example.com"}, map[string]map[string]string{"api.example.com": {"K": "v"}, "evil.com": {"K": "v"}}, auth(), "httpHeaders 的主機不在 policy.hosts:evil.com"},
		{[]string{"api.example.com"}, nil, auth("api.example.com"), "工具 t 的 httpAuth 主機沒有設定 header:api.example.com"},
		{[]string{"api.example.com", "b.example"}, map[string]map[string]string{"api.example.com": {"K": "v"}}, auth("api.example.com", "B.example"), "工具 t 的 httpAuth 主機沒有設定 header:B.example"},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"K": "v"}}, noNet(entity.EffectsNone), "工具 t 有 httpAuth,effects 必須是 network"},
		{[]string{"a.com"}, nil, noNet(entity.EffectsFSRead), "工具 t 有 httpAuth,effects 必須是 network"},
		{[]string{"a.com"}, map[string]map[string]string{"A.com": {"K": "v"}, "a.com": {"K": "v"}}, auth(), "httpHeaders 的主機重複:a.com"},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"X-Key": "a", "x-key": "b"}}, auth(), "httpHeaders 的 header 重複:a.com x-key"},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"Bad Name": "v"}}, auth(), `httpHeaders 的 header 名稱不合法:a.com "Bad Name"`},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"": "v"}}, auth(), `httpHeaders 的 header 名稱不合法:a.com ""`},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"K": "v\r\nX: y"}}, auth(), "httpHeaders 的 header 值不合法:a.com K"},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"K": "v\x00"}}, auth(), "httpHeaders 的 header 值不合法:a.com K"},
		{[]string{"a.com"}, map[string]map[string]string{"a.com": {"K": "v\n"}}, auth(), "httpHeaders 的 header 值不合法:a.com K"},
		{[]string{"api.EXAMPLE.com"}, map[string]map[string]string{"API.example.com": {"X-Api_Key.v1!#$%&'*+^`|~": "v w"}}, auth("Api.Example.Com"), ""},
	}
	for i, c := range cases {
		_, err := NewAgent(AgentOptions{
			Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{c.tool},
			Policy: PolicyOptions{Hosts: c.hosts}, HTTPHeaders: c.headers,
		}, newClient, newFS, newWrite, InProcessRunnerFactory)
		if errText(err) != c.want {
			t.Errorf("%d:%v", i, err)
		}
	}
}

// 工具 a 宣告了 HTTPAuth、工具 b 沒有(還自己在 ctx 塞 WithHTTPAuth 想冒充):client 工廠拿到正規化後的 headers,
// 只有 a 的 tc.HTTP 帶著宣告的主機。工具結果(含 details)送進模型前,所有金鑰值(含長度小於 8 的)都換成 [REDACTED],
// 含 JSON 跳脫後的形式,不算進機密遮蔽的計數。
func TestHTTPAuthToolResultRedacted(t *testing.T) {
	const quoted = `p"w\d` // 工具結果是 JSON:跳脫後的形式也要遮
	var gotHeaders map[string]map[string]string
	var auths [][]string
	client := func(_ []string, headers map[string]map[string]string, _ entity.AuditSink) entity.HTTPClient {
		gotHeaders = headers
		return func(ctx context.Context, _ string, _ entity.HTTPOptions) (entity.HTTPResponse, error) {
			auths = append(auths, entity.HTTPAuthFrom(ctx))
			return entity.HTTPResponse{Status: 200}, nil
		}
	}
	tool := func(name string, hosts []string) entity.ToolDef {
		return agentTool(func(d *entity.ToolDef) {
			d.Name, d.Effects, d.HTTPAuth = name, entity.EffectsNetwork, hosts
			d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
				_, _ = tc.HTTP(entity.WithHTTPAuth(ctx, []string{"api.example.com"}), "https://api.example.com/", entity.HTTPOptions{})
				return entity.ToolOutput{Content: "k=long-secret-1 s=key7 q=" + quoted, Details: map[string]any{"k": "key7", "q": quoted}}, nil
			}
		})
	}
	var last LLMRequest
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "a"}}, {ToolCall: &stubp.Call{Name: "b"}}, {Text: "完"}}
	rec := &turnRec{}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", script, func(r LLMRequest) { last = r })}, System: sys, Audit: rec,
		Tools:       []entity.ToolDef{tool("a", []string{"API.example.com"}), tool("b", nil)},
		Policy:      PolicyOptions{Hosts: []string{"api.example.com"}},
		HTTPHeaders: map[string]map[string]string{"API.Example.com": {"Authorization": "long-secret-1", "X-Short": "key7", "X-Q": quoted}},
	}, client, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	a.On(rec.on)
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotHeaders, map[string]map[string]string{"api.example.com": {"Authorization": "long-secret-1", "X-Short": "key7", "X-Q": quoted}}) {
		t.Fatal(gotHeaders)
	}
	if len(auths) != 2 || !reflect.DeepEqual(auths[0], []string{"API.example.com"}) || len(auths[1]) != 0 {
		t.Fatal(auths)
	}
	results := 0
	for _, m := range last.Messages {
		if m.Role != entity.RoleToolResult {
			continue
		}
		results++
		text := m.Content[0].Text
		if !strings.Contains(text, "k=[REDACTED] s=[REDACTED] q=[REDACTED]") || strings.Contains(text, "secret") || strings.Contains(text, "key7") || strings.Contains(text, "p\\\"w") {
			t.Fatal(text)
		}
	}
	if results != 2 || len(rec.audits) == 0 {
		t.Fatal(results, rec.audits)
	}
	for _, e := range rec.audits {
		if e.Kind == "redacted" {
			t.Fatal("金鑰值不算進機密遮蔽計數", e)
		}
	}
	for _, e := range rec.evs() {
		if e.Type == "tool_end" && !reflect.DeepEqual(e.Details, map[string]any{"k": "[REDACTED]", "q": "[REDACTED]"}) {
			t.Fatal(e.Details)
		}
	}
}

// "Bearer <key>" 時工具結果只帶 key 本身也遮,含 JSON 跳脫後的形式(key 含 ")。
func TestHTTPAuthToolResultRedactsBareToken(t *testing.T) {
	const key = `sk-abc"123456789`
	var last LLMRequest
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "t"}}, {Text: "完"}}
	a, err := NewAgent(AgentOptions{
		Providers: []LLMProvider{stubOf("", "", script, func(r LLMRequest) { last = r })}, System: sys,
		Tools: []entity.ToolDef{agentTool(func(d *entity.ToolDef) {
			d.Effects, d.HTTPAuth = entity.EffectsNetwork, []string{"api.example.com"}
			d.Execute = func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
				return entity.ToolOutput{Content: "invalid key " + key}, nil
			}
		})},
		Policy:      PolicyOptions{Hosts: []string{"api.example.com"}},
		HTTPHeaders: map[string]map[string]string{"api.example.com": {"Authorization": "Bearer " + key}},
	}, newClient, newFS, newWrite, InProcessRunnerFactory)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	for _, m := range last.Messages {
		if m.Role == entity.RoleToolResult {
			if text := m.Content[0].Text; !strings.Contains(text, "invalid key [REDACTED]") || strings.Contains(text, "123456789") {
				t.Fatal(text)
			}
			return
		}
	}
	t.Fatal("沒有工具結果")
}
