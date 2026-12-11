//go:build test

// Package providers_test 放三家 provider 共同的防護測試(本目錄只有測試檔)。
package providers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/repository"
	"github.com/Mikimoto/cuirass/internal/repository/providers/anthropic"
	"github.com/Mikimoto/cuirass/internal/repository/providers/google"
	"github.com/Mikimoto/cuirass/internal/repository/providers/openai"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func clientFor(status int, body string) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
}

type provider struct {
	name    string
	fixture string // 完整的成功串流,截斷用
	cutAt   string // 切在最後一個以此開頭的 data 行的 JSON 中間
	mkCfg   func(*http.Client, func(*repository.ProviderConfig)) usecase.LLMProvider
}

func (p provider) mk(h *http.Client) usecase.LLMProvider {
	return p.mkCfg(h, func(*repository.ProviderConfig) {})
}

func providers() []provider {
	c := func(api string, edit func(*repository.ProviderConfig)) repository.ProviderConfig {
		cfg := repository.ProviderConfig{Name: api, API: api, Model: "m", BaseURL: "https://api.example.com", APIKey: "k"}
		edit(&cfg)
		return cfg
	}
	return []provider{
		{"openai", "openai_tool.sse", "data: {", func(h *http.Client, e func(*repository.ProviderConfig)) usecase.LLMProvider {
			return openai.New(c("openai-completions", e), openai.Deps{HTTP: h})
		}},
		{"anthropic", "anthropic_tool.sse", `data: {"type":"message_delta"`, func(h *http.Client, e func(*repository.ProviderConfig)) usecase.LLMProvider {
			return anthropic.New(c("anthropic-messages", e), anthropic.Deps{HTTP: h})
		}},
		{"google", "google_tool.sse", "data: {", func(h *http.Client, e func(*repository.ProviderConfig)) usecase.LLMProvider {
			return google.New(c("google-generative-ai", e), google.Deps{HTTP: h})
		}},
	}
}

func done(t *testing.T, p usecase.LLMProvider) *entity.Message {
	t.Helper()
	var last usecase.LLMEvent
	req := usecase.LLMRequest{System: "s", Messages: []entity.Message{{Role: entity.RoleUser, Content: []entity.Part{{Type: entity.PartText, Text: "hi"}}}}, MaxTokens: 10}
	for e := range p.Stream(context.Background(), req) {
		last = e
	}
	if last.Type != usecase.LLMEventDone || last.Message == nil {
		t.Fatalf("最後一個事件不是 done:%#v", last)
	}
	return last.Message
}

// 錯誤本文先遮再截:照 UTF-16 數,秘密橫跨第 500 個 code unit(前綴用代理對字元)。驗的是「先遮再截」的順序;
// 截斷本身照 UTF-16 數由 entity.SliceUTF16 的測試負責,這裡改成照 byte 或 rune 截也會過。
func TestProviderErrorBodyRedactBeforeTruncate(t *testing.T) {
	const key = "sk-abcdefghijklmnopqrstuvwxyz0123"
	prefix := strings.Repeat("😀", 245) + " " // 491 個 code unit,key 佔第 492–524 個
	if n := entity.UTF16Len(prefix); n >= 500 || n+len(key) <= 500 {
		t.Fatalf("key 沒有跨第 500 個 code unit:%d", n)
	}
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			msg := done(t, p.mk(clientFor(400, prefix+key)))
			if msg.StopReason != "error" {
				t.Fatal(msg.StopReason)
			}
			for _, half := range []string{"sk-", "abcdefgh", "0123"} {
				if strings.Contains(msg.ErrorMessage, half) {
					t.Fatalf("錯誤訊息留下秘密片段 %q:%s", half, msg.ErrorMessage)
				}
			}
			if !strings.Contains(msg.ErrorMessage, "400") || !strings.Contains(msg.ErrorMessage, "😀") {
				t.Fatal(msg.ErrorMessage)
			}
		})
	}
}

// 成功回應的串流在 JSON 中間被切斷:三家都要回 stopReason=error,不 panic。
func TestProviderMalformedSSE(t *testing.T) {
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			b, err := os.ReadFile("../../../../testdata/" + p.fixture)
			if err != nil {
				t.Fatal(err)
			}
			full := string(b)
			// 切在 JSON 中間(沒有結尾的 } 與空行),之後的內容全部不見。
			// anthropic 略過壞 JSON 事件,所以切在帶 stop_reason 的 message_delta,靠「沒收到 stop_reason」判錯。
			last := strings.LastIndex(full, p.cutAt)
			if last < 0 {
				t.Fatal("fixture 沒有 " + p.cutAt)
			}
			cut := full[:last+len(p.cutAt)+10]
			msg := done(t, p.mk(clientFor(200, cut)))
			if msg.StopReason != "error" || msg.ErrorMessage == "" {
				t.Fatalf("stopReason=%q errorMessage=%q", msg.StopReason, msg.ErrorMessage)
			}
		})
	}
}

// I2(裁決 G22,同 G12):沒注入 client(或注入的 client 沒 Transport)時,三家 provider 都不讀 proxy 環境變數。
// 用 http:// 的 baseUrl(明文情況:proxy 看得到 API key 與內容)。ProxyFromEnvironment 每個行程只讀一次環境變數,所以在子行程裡跑。
// 子行程另用一個會讀環境變數的 client 打 port 1 當對照組,證明環境變數在子行程裡確實有效。
func TestProvidersIgnoreProxyEnv(t *testing.T) {
	if os.Getenv("CUIRASS_PROXY_CHILD") == "1" {
		// 0.0.0.0 不是 loopback,ProxyFromEnvironment 不會自動略過;直連會被本機拒絕,不出網
		cfg := func(api, port string) repository.ProviderConfig {
			return repository.ProviderConfig{Name: api, API: api, Model: "m", BaseURL: "http://0.0.0.0:" + port, APIKey: "k"}
		}
		run := func(p usecase.LLMProvider) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // 限住重試
			defer cancel()
			req := usecase.LLMRequest{System: "s", Messages: []entity.Message{{Role: entity.RoleUser, Content: []entity.Part{{Type: entity.PartText, Text: "hi"}}}}, MaxTokens: 10}
			for range p.Stream(ctx, req) { // Stream 是惰性的,不 range 就不會送出請求
			}
		}
		for _, h := range []*http.Client{nil, {}} {
			run(openai.New(cfg("openai-completions", "2"), openai.Deps{HTTP: h}))
			run(anthropic.New(cfg("anthropic-messages", "3"), anthropic.Deps{HTTP: h}))
			run(google.New(cfg("google-generative-ai", "4"), google.Deps{HTTP: h}))
		}
		run(openai.New(cfg("openai-completions", "1"), openai.Deps{HTTP: &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}}))
		return
	}
	var mu sync.Mutex
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Host)
		mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProvidersIgnoreProxyEnv$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CUIRASS_PROXY_CHILD=1", "HTTPS_PROXY="+proxy.URL, "HTTP_PROXY="+proxy.URL,
		"https_proxy="+proxy.URL, "http_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("對照組沒經過 proxy:環境變數在子行程裡沒生效,這個測試證明不了什麼")
	}
	for _, h := range seen {
		if h != "0.0.0.0:1" {
			t.Fatalf("proxy 只該看到對照組的 0.0.0.0:1,實際 %q", seen)
		}
	}
}

// 審查 m8:錯誤本文回顯設定的 API key 本身時要遮掉,即使它不符合任何遮蔽規則(自架服務的 key);
// 而且要在截斷前遮(key 跨第 500 個 code unit 時不留半截)。短於 8 字的 key 不算可信的秘密,不換(否則錯誤訊息全毀)。
func TestProviderErrorBodyRedactsConfiguredKey(t *testing.T) {
	const key = "local-model-secret-9f3a7c" // 不符合任何內建遮蔽規則
	if entity.Redact(key) != key {
		t.Fatal("前提:這把 key 不該被規則遮到")
	}
	prefix := strings.Repeat("😀", 245) + " " // key 跨第 500 個 code unit
	mk := []struct {
		name string
		mk   func(*http.Client, string) usecase.LLMProvider
	}{
		{"openai", func(h *http.Client, k string) usecase.LLMProvider {
			return openai.New(repository.ProviderConfig{Name: "o", Model: "m", BaseURL: "https://api.example.com", APIKey: k}, openai.Deps{HTTP: h})
		}},
		{"anthropic", func(h *http.Client, k string) usecase.LLMProvider {
			return anthropic.New(repository.ProviderConfig{Name: "a", Model: "m", BaseURL: "https://api.example.com", APIKey: k}, anthropic.Deps{HTTP: h})
		}},
		{"google", func(h *http.Client, k string) usecase.LLMProvider {
			return google.New(repository.ProviderConfig{Name: "g", Model: "m", BaseURL: "https://api.example.com", APIKey: k}, google.Deps{HTTP: h})
		}},
	}
	for _, p := range mk {
		t.Run(p.name, func(t *testing.T) {
			for _, body := range []string{"bad key " + key, prefix + key} {
				msg := done(t, p.mk(clientFor(401, body), key))
				for _, frag := range []string{key, "local-model", "9f3a7c"} {
					if strings.Contains(msg.ErrorMessage, frag) {
						t.Fatalf("錯誤訊息留下 key 片段 %q:%s", frag, msg.ErrorMessage)
					}
				}
			}
			short := done(t, p.mk(clientFor(401, "keyword k"), "k"))
			if !strings.Contains(short.ErrorMessage, "keyword k") {
				t.Fatal("短 key 不該被替換:", short.ErrorMessage)
			}
		})
	}
}

// 審查 M-i:伺服器在錯誤本文回顯 cfg.Headers 的值(例如 proxy 的憑證)時,ErrorMessage 要遮掉,而且在截斷前遮;
// "<scheme> <token>" 形式只回顯 token 也遮得到。短於 8 字的值不換(同 API key,換掉只會把錯誤訊息弄壞)。
func TestProviderErrorRedactsHeaders(t *testing.T) {
	const proxy = "proxy-secret-7c1e9a2b"  // 不符合任何內建遮蔽規則
	const token = "tok-5d8e0f61a2b3c4d5e6" // 只回顯 Bearer 後面的 token
	if entity.Redact(proxy) != proxy || entity.Redact(token) != token {
		t.Fatal("前提:這些值不該被規則遮到")
	}
	headers := map[string]string{"X-Proxy-Auth": proxy, "X-Upstream-Auth": "Bearer " + token, "X-Short": "1"}
	prefix := strings.Repeat("😀", 245) + " " // 秘密跨第 500 個 code unit
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			for _, body := range []string{"denied " + proxy + " / " + token, prefix + proxy, prefix + token} {
				msg := done(t, p.mkCfg(clientFor(401, body), func(c *repository.ProviderConfig) { c.Headers = headers }))
				if msg.StopReason != "error" {
					t.Fatal(msg.StopReason)
				}
				for _, frag := range []string{"proxy-secret", "7c1e9a2b", "tok-5d8e", "a2b3c4d5e6"} {
					if strings.Contains(msg.ErrorMessage, frag) {
						t.Fatalf("錯誤訊息留下 header 值片段 %q:%s", frag, msg.ErrorMessage)
					}
				}
				if !strings.Contains(msg.ErrorMessage, "401") {
					t.Fatal("短 header 值不該被替換:", msg.ErrorMessage)
				}
			}
		})
	}
}

// countReader 記讀了多少 bytes。
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// 審查 M-h:HTTP 錯誤本文最多讀 repository.MaxErrorBody(本文是截到 500 字才用,多讀只是吃記憶體)。
func TestProviderErrorBodyCapped(t *testing.T) {
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			body := &countReader{r: io.LimitReader(zeros{}, 10<<20)}
			h := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(body), Request: r}, nil
			})}
			msg := done(t, p.mk(h))
			if msg.StopReason != "error" || !strings.Contains(msg.ErrorMessage, "401") {
				t.Fatal(msg.StopReason, msg.ErrorMessage)
			}
			if body.n > repository.MaxErrorBody {
				t.Fatalf("錯誤本文讀了 %d bytes", body.n)
			}
		})
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// 審查 M-h:200 的串流永遠不結束(或大到吃光記憶體)時,三家都在 repository.MaxSSEBytes 停下並以 error 結束。
func TestProviderStreamTooLarge(t *testing.T) {
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			line := ": " + strings.Repeat("x", 1<<20) + "\n" // 註解行:不累積內容
			off := 0
			body := &countReader{r: readerFunc(func(b []byte) (int, error) {
				for i := range b {
					b[i] = line[off]
					off = (off + 1) % len(line)
				}
				return len(b), nil
			})}
			h := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(body), Request: r}, nil
			})}
			msg := done(t, p.mk(h))
			if msg.StopReason != "error" || !strings.Contains(msg.ErrorMessage, "SSE 回應超過") {
				t.Fatal(msg.StopReason, msg.ErrorMessage)
			}
			if body.n > repository.MaxSSEBytes+repository.MaxSSELine {
				t.Fatalf("超過上限後還在讀:%d bytes", body.n)
			}
		})
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// 審查(驗證 REFUTED):伺服器回顯的常是編碼過的值或去掉頭尾空白的值(送出時頭尾空白會被拿掉)。
// header 值、Bearer 後的 token、APIKey 的這些形式都要遮:原值去頭尾空白、JSON 的 \/ 跳脫、url.QueryEscape、url.PathEscape。
// 錯誤本文在 MaxErrorBody 處切掉,前面的內容遮完縮到 500 字內(整段私鑰換成一個標記、重複的秘密合併)時,
// 切點上的半截秘密不能留下。
func TestProviderErrorTruncatedSecret(t *testing.T) {
	const hdr = "proxysecret-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	const key = "selfhosted-KEY-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	// 第一份秘密完整落在上限內,第二份只有前 12 bytes 在上限內
	pem := func(secret string) string {
		head, end := "-----BEGIN PRIVATE KEY-----\n", "\n-----END PRIVATE KEY-----\nreceived "
		n := repository.MaxErrorBody - len(head) - len(end) - len(secret) - 12
		return head + strings.Repeat("A", n) + end + secret + secret + secret
	}
	repeated := strings.Repeat(hdr, repository.MaxErrorBody/len(hdr)+2)
	for _, c := range []struct{ name, body string }{
		{"pem-header", pem(hdr)},
		{"pem-apikey", pem(key)},
		{"repeated", repeated},
	} {
		for _, p := range providers() {
			t.Run(c.name+"/"+p.name, func(t *testing.T) {
				msg := done(t, p.mkCfg(clientFor(401, c.body), func(cfg *repository.ProviderConfig) {
					cfg.Headers, cfg.APIKey = map[string]string{"X-Proxy": hdr}, key
				}))
				for _, frag := range []string{"proxysec", "selfhost"} {
					if strings.Contains(msg.ErrorMessage, frag) {
						t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
					}
				}
			})
		}
	}
}

// Copilot PR #24:encoding/json 預設把 & < > 跳脫成 \u0026 等,伺服器用 json.Marshal 回顯時也要遮到。
func TestProviderErrorRedactsJSONEscapedSecret(t *testing.T) {
	const hdr, key = "pxyAB&CD<1234>", "keyAB&CD<5678>"
	b, _ := json.Marshal(map[string]string{"message": "invalid " + hdr + " / " + key})
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			msg := done(t, p.mkCfg(clientFor(401, string(b)), func(c *repository.ProviderConfig) {
				c.Headers, c.APIKey = map[string]string{"X-Proxy": hdr}, key
			}))
			for _, frag := range []string{"pxyAB", "keyAB"} {
				if strings.Contains(msg.ErrorMessage, frag) {
					t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
				}
			}
		})
	}
}

// Copilot PR #24:PHP json_encode 預設同時跳脫 " 與 /(不跳脫 & < >),組合形式也要遮到。
func TestProviderErrorRedactsCombinedEscape(t *testing.T) {
	const hdr, key = `proxyAB"CD/EF`, `keyA&B"C/D<12>`
	body := `{"message":"invalid proxyAB\"CD\/EF and keyA&B\"C\/D<12>"}`
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			msg := done(t, p.mkCfg(clientFor(401, body), func(c *repository.ProviderConfig) {
				c.Headers, c.APIKey = map[string]string{"X-Proxy": hdr}, key
			}))
			for _, frag := range []string{"proxyAB", "keyA&B"} {
				if strings.Contains(msg.ErrorMessage, frag) {
					t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
				}
			}
		})
	}
}

// Copilot PR #24:秘密互相重疊時(header 是 APIKey 的一段、header 值是 JSON 鍵名)不能先換掉一個,
// 讓另一個或內建規則比對不到。
func TestProviderErrorRedactsOverlappingSecrets(t *testing.T) {
	for _, c := range []struct {
		name, hdr, key, body string
		frags                []string
	}{
		{"header 在 key 裡面", "proxy-secret", "prefix-proxy-secret-suffix", "bad key prefix-proxy-secret-suffix end", []string{"prefix-", "-suffix"}},
		{"header 是 JSON 鍵名", "password", "k", `{"password":"hunter2hunter2"}`, []string{"hunter2"}},
	} {
		for _, p := range providers() {
			t.Run(c.name+"/"+p.name, func(t *testing.T) {
				msg := done(t, p.mkCfg(clientFor(401, c.body), func(cfg *repository.ProviderConfig) {
					cfg.Headers, cfg.APIKey = map[string]string{"X-Proxy": c.hdr}, c.key
				}))
				for _, frag := range c.frags {
					if strings.Contains(msg.ErrorMessage, frag) {
						t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
					}
				}
			})
		}
	}
}

// Copilot PR #24:切點去尾要重複到結尾不再變:先去掉 APIKey 開頭時,前面完整的 header 後半可能變成新的結尾。
func TestProviderErrorTruncatedSecretRepeat(t *testing.T) {
	const hdr, key = "sensitiveprefix sensitiveend", "sensitiveend fullmore"
	head, end := "-----BEGIN PRIVATE KEY-----\n", "\n-----END PRIVATE KEY-----\nreceived "
	tail := hdr + " fullm"
	n := repository.MaxErrorBody - len(head) - len(end) - len(tail)
	body := head + strings.Repeat("A", n) + end + tail + "ore and more"
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			msg := done(t, p.mkCfg(clientFor(401, body), func(c *repository.ProviderConfig) {
				c.Headers, c.APIKey = map[string]string{"X-Proxy": hdr}, key
			}))
			for _, frag := range []string{"sensitivep", "sensitivee"} {
				if strings.Contains(msg.ErrorMessage, frag) {
					t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
				}
			}
		})
	}
}

func TestProviderErrorRedactsEncodedSecrets(t *testing.T) {
	headers := map[string]string{
		"X-Proxy":    "pxyAB&CD/EF+GH=12 ", // 尾端有空白
		"X-Upstream": "Bearer tokAB/CD+EF=GH&12",
	}
	const key = " keyAB/CD+EF=GH&12" // 開頭有空白
	forms := func(v string) []string {
		return []string{v, strings.ReplaceAll(v, "/", `\/`), url.QueryEscape(v), url.PathEscape(v)}
	}
	var echo []string
	for _, v := range []string{"pxyAB&CD/EF+GH=12", "tokAB/CD+EF=GH&12", "keyAB/CD+EF=GH&12"} {
		echo = append(echo, forms(v)...)
	}
	body := "rejected: " + strings.Join(echo, " | ")
	for _, p := range providers() {
		t.Run(p.name, func(t *testing.T) {
			msg := done(t, p.mkCfg(clientFor(401, body), func(c *repository.ProviderConfig) { c.Headers, c.APIKey = headers, key }))
			for _, frag := range []string{"pxyAB", "tokAB", "keyAB"} {
				if strings.Contains(msg.ErrorMessage, frag) {
					t.Fatalf("錯誤訊息留下 %q:%s", frag, msg.ErrorMessage)
				}
			}
			if !strings.Contains(msg.ErrorMessage, "rejected") {
				t.Fatal(msg.ErrorMessage)
			}
		})
	}
}
