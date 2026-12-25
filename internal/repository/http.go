package repository

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// HTTPClientOptions 是 NewHTTPClient 的選項。HTTP 照 CloneClient 處理:為 nil(或其 Transport 為 nil)時
// 不讀 HTTPS_PROXY 等環境變數;呼叫端自己給的 Transport 照用(含它的 proxy 設定)。
// MaxBodyBytes / TimeoutMs ≤ 0 用預設(2 MiB、8000ms)。Audit 為 nil 不記錄(照樣擋)。
type HTTPClientOptions struct {
	Hosts        []string
	HTTP         *http.Client
	Audit        entity.AuditSink
	MaxBodyBytes int
	TimeoutMs    int
	// Headers 以主機為鍵(不分大小寫),是 ctx 裡 HTTPAuthFrom 含該主機時要注入的 header。
	// 每個值在回應交出前都換成 [REDACTED]。
	Headers map[string]map[string]string
}

// CloneClient 複製呼叫端的 client(nil = 零值 client;不改原本那個),一律不跟隨轉址。
// Transport 為 nil 時換成框架全新建立、不讀 HTTPS_PROXY 等環境變數的傳輸(裁決 G12、G22):
// 出口白名單 client 與三家 provider 共用,沒有任何對外連線會悄悄經過環境變數指定的 proxy。
// 呼叫端自己給的 Transport 照用(含它的 proxy 設定);只有 internal 測試會注入,公開 API 沒有注入的管道。
func CloneClient(h *http.Client) *http.Client {
	c := http.Client{}
	if h != nil {
		c = *h
	}
	if c.Transport == nil {
		c.Transport = newTransport(nil)
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// ProviderClient 是三家 provider 的 client:同 CloneClient,但 local provider 沒注入 Transport 時用 LoopbackOnlyTransport。
func ProviderClient(h *http.Client, privacy entity.Privacy) *http.Client {
	if privacy == entity.Local && (h == nil || h.Transport == nil) {
		c := http.Client{}
		if h != nil {
			c = *h
		}
		c.Transport = LoopbackOnlyTransport()
		h = &c
	}
	return CloneClient(h)
}

// ErrNotLoopback:local provider 的連線撥號時,實際要連的 IP 不是 loopback。
var ErrNotLoopback = errors.New("local provider 只能連 loopback 位址,拒絕撥號")

// LoopbackOnlyTransport 是 local provider 的傳輸:撥號時在 net.Dialer.Control 檢查實際要連的 IP(DNS 解析之後、connect 之前),
// 不是 loopback 就回 ErrNotLoopback。localhost 被解析成外部位址、判斷隱私與送出時兩次解析不一致,都擋在這裡。
// 不可改成先查 DNS 再撥號(查到的與撥的可能不同)。
func LoopbackOnlyTransport() *http.Transport {
	return newTransport(func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !ap.Addr().Unmap().IsLoopback() {
			return ErrNotLoopback // 解析不了也拒絕(fail-closed)
		}
		return nil
	})
}

// newTransport 全新建立傳輸,設定同標準函式庫預設值但 Proxy 為 nil;不複製 http.DefaultTransport:
// 別的套件改過的全域 DialContext、DialTLSContext、TLSClientConfig(httpmock、instrumentation)不能被帶進來。
// control 非 nil 時掛在 net.Dialer.Control。沒設 DialTLSContext,https 也走這個 DialContext。
func newTransport(control func(network, address string, c syscall.RawConn) error) *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: control}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// NewHTTPClient 是出口白名單 http client(spec §7):只放行 https 且主機完全相符;不跟轉址;限制大小與逾時。
func NewHTTPClient(o HTTPClientOptions) entity.HTTPClient {
	c := CloneClient(o.HTTP)
	maxBytes := o.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	timeout := time.Duration(o.TimeoutMs) * time.Millisecond
	if o.TimeoutMs <= 0 {
		timeout = 8000 * time.Millisecond
	}
	audit := o.Audit
	if audit == nil {
		audit = entity.NullAudit()
	}
	hosts := map[string]bool{}
	for _, h := range o.Hosts {
		hosts[strings.ToLower(h)] = true
	}
	// 主機鍵照 hostOK 正規化(小寫);複製一份,之後改呼叫端的 map 改不到
	authHeaders := map[string]map[string]string{}
	var secrets []string
	for h, hs := range o.Headers {
		h = strings.ToLower(h)
		if authHeaders[h] == nil {
			authHeaders[h] = map[string]string{}
		}
		for k, v := range hs {
			authHeaders[h][k] = v
			secrets = append(secrets, v)
		}
	}
	// Go 的 HTTP 解析錯誤(狀態行、header 行、Content-Length 等)用 %q 引用伺服器送來的位元組:
	// 金鑰含引號、反斜線、tab 時以跳脫後的形式出現,也一起比對(回應 header、body 一樣套用)
	redact := entity.SecretReplacerWithForm(secrets, entity.GoQuoted)

	return func(ctx context.Context, rawURL string, opts entity.HTTPOptions) (entity.HTTPResponse, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout) // 涵蓋讀 body
		defer cancel()
		var body io.Reader
		if opts.Body != "" {
			body = strings.NewReader(opts.Body)
		}
		method := opts.Method
		if method == "" {
			method = http.MethodGet
		}
		// 檢查的就是要撥號的那個 URL:只解析一次,檢查 req.URL
		req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
		host, ok := "", false
		if err == nil {
			host, ok = hostOK(req.URL, hosts)
		}
		if !ok {
			agent, tool, turn := entity.CallerFrom(ctx)
			safeWrite(audit, entity.AuditEvent{Kind: "egress_block", Host: host, Tool: tool, Agent: agent, Turn: turn})
			return entity.HTTPResponse{}, errors.New("blocked host")
		}
		for k, v := range opts.Headers {
			req.Header.Set(k, v)
		}
		// 遮蔽比對的是完整的明文 body:工具不能要壓縮(遮的是壓縮後的 bytes,工具自己解壓就看到原文)
		// 或切段(每段都不是完整金鑰)。明確要 identity:transport 就不自己加 gzip、不解壓
		req.Header.Del("Range")
		req.Header.Del("If-Range")
		req.Header.Set("Accept-Encoding", "identity")
		// 金鑰最後才設:同名 header(Set 正規化名稱,不分大小寫)以設定值為準
		if slices.ContainsFunc(entity.HTTPAuthFrom(ctx), func(a string) bool { return strings.ToLower(a) == host }) {
			for k, v := range authHeaders[host] {
				req.Header.Set(k, v)
			}
		}
		res, err := c.Do(req)
		if err != nil {
			return entity.HTTPResponse{}, httpErr(ctx, err, redact)
		}
		defer res.Body.Close()
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			return entity.HTTPResponse{}, fmt.Errorf("不跟隨轉址(%d)", res.StatusCode)
		}
		// 伺服器沒照要求硬回壓縮或部分內容:遮不了,不交出 body
		if !identityOnly(res.Header.Values("Content-Encoding")) {
			return entity.HTTPResponse{}, errors.New("不接受壓縮的回應")
		}
		if res.StatusCode == http.StatusPartialContent {
			return entity.HTTPResponse{}, errors.New("不接受部分內容的回應(206)")
		}
		headers := map[string]string{}
		for k, v := range res.Header {
			if redact.ContainsFold(k) {
				continue // 名稱含金鑰(對方回顯在名稱裡):整個丟掉,改名可能撞到別的 header
			}
			headers[strings.ToLower(k)] = redact.Replace(strings.Join(v, ", "))
		}
		// 不信 Content-Length:多讀 1 byte 判斷是否超過
		b, err := io.ReadAll(io.LimitReader(res.Body, int64(maxBytes)+1))
		if err != nil {
			return entity.HTTPResponse{}, httpErr(ctx, err, redact)
		}
		if len(b) > maxBytes {
			return entity.HTTPResponse{}, fmt.Errorf("回應超過 %d bytes", maxBytes)
		}
		// 伺服器可能回顯收到的 header:金鑰值在交給工具(或子 process)之前遮掉
		return entity.HTTPResponse{Status: res.StatusCode, Headers: headers, Body: redact.Replace(string(b))}, nil
	}
}

// identityOnly:Content-Encoding 的每一行、逗號分隔的每個值(去空白、不分大小寫)都是 identity(或沒有)。
// 只看第一行會被多行繞過:identity + gzip,或 gzip + gzip 壓兩層。
func identityOnly(lines []string) bool {
	for _, l := range lines {
		for v := range strings.SplitSeq(l, ",") {
			if !strings.EqualFold(strings.TrimSpace(v), "identity") {
				return false
			}
		}
	}
	return true
}

// hostOK 回傳要記進稽核的 hostname(對應 WHATWG URL.hostname:小寫、IPv6 帶中括號)與是否放行。
// 非 ASCII 主機一律擋:WHATWG 會先轉 punycode,Go 不會;strings.ToLower 還會把 U+212A(Kelvin)變成 k。
func hostOK(u *url.URL, hosts map[string]bool) (string, bool) {
	h := u.Hostname()
	for i := range len(h) {
		if h[i] >= 0x80 {
			return h, false
		}
	}
	h = strings.ToLower(h)
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	// 帶帳密的 URL:fetch 直接拒絕(不送出);Go 會改成 Basic auth 送出,所以擋
	return h, u.Scheme == "https" && u.User == nil && h != "" && hosts[h]
}

// httpErr:逾時或取消回 ctx 的錯誤(errors.Is 可判斷);其他錯誤丟掉 *url.Error 外層(會帶完整 URL,
// 查詢字串可能有 key),內層訊息用 entity.RedactWith 一起遮設定的金鑰
// (對方可能在錯誤裡回顯 header)與一般規則。超過 MaxErrorBody 的訊息不遮,換成固定文字(同 RedactError):
// 對方用很長的 Location 就能讓訊息變成好幾 MB,遮蔽的配置量是輸入的上百倍。
func httpErr(ctx context.Context, err error, redact entity.SecretRedactor) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	s := err.Error()
	if len(s) > MaxErrorBody {
		return errors.New("HTTP 錯誤訊息過長,已略過")
	}
	msg, _ := entity.RedactWith(s, redact)
	return errors.New(msg)
}
