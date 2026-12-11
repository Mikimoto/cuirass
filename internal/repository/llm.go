// Package repository 是對外 I/O 層:實作 usecase 定義的 port(LLM provider、HTTP client)、SSE 解析、帶重試的 HTTP。
package repository

import (
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"unicode"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// ProviderConfig 是 provider 設定;Privacy 用指標區分「沒填」與「填了」,明填 null 用 PrivacyNull。
type ProviderConfig struct {
	Name    string
	API     string // anthropic-messages | openai-completions | google-generative-ai
	Model   string
	BaseURL string            `json:"baseUrl"`           // 鍵名用 baseUrl:UnmarshalJSON 把大小寫變體當無法辨識(裁決 G23),Marshal 要寫得回來
	APIKey  string            `json:"apiKey"`            // 同上(APIKey 也決定隱私,審查 M-j)
	Headers map[string]string `json:"headers"`           // 同上
	Privacy *entity.Privacy   `json:"privacy,omitempty"` // 鍵名用 privacy(UnmarshalJSON 只認這個鍵);omitempty:沒填不寫成 null
	// PrivacyNull = 明填 null(privacy: null):當無法辨識的值 → remote + privacy_override,優先於 Privacy(Ruling G4)。
	// encoding/json 把 "privacy": null 解碼成 nil(= 沒填);UnmarshalJSON 補上這個欄位(Ruling G14)。
	PrivacyNull   bool
	ContextWindow int // 0 = 預設
	MaxTokens     int // 0 = 預設
	Compat        Compat
}

// minSecretLen:短於這個長度的 API key、header 值不當秘密換掉:那不是可信的秘密(例如 "ollama"、"1"),換掉只會把錯誤訊息弄壞(審查 m8)。
const minSecretLen = 8

// secretForms 回 v 要比對的所有形式:原值、去頭尾空白(送出時頭尾空白會被拿掉,伺服器回顯的是去掉後的值)、
// "<scheme> <token>" 的 token,各自再加上伺服器常回顯的編碼形式(Go %q、encoding/json 預設跳脫與不跳脫 & < > 的 JSON 跳脫、JSON 的 \/(單獨或跟 JSON 跳脫一起,PHP json_encode 預設兩個都做)、url.QueryEscape、url.PathEscape)。
// 去頭尾空白後短於 minSecretLen 回 nil;token 也要至少 minSecretLen。
func secretForms(v string) []string {
	t := strings.TrimSpace(v)
	if len(t) < minSecretLen {
		return nil
	}
	bases := []string{v, t}
	if scheme, tok, ok := strings.Cut(t, " "); ok && scheme != "" {
		if tok = strings.TrimSpace(tok); len(tok) >= minSecretLen {
			bases = append(bases, tok)
		}
	}
	var out []string
	for _, b := range bases {
		je, jp := jsonEscaped(b), jsonPlain(b)
		slash := func(v string) string { return strings.ReplaceAll(v, "/", `\/`) }
		out = append(out, b, entity.GoQuoted(b), je, jp, slash(b), slash(je), slash(jp), url.QueryEscape(b), url.PathEscape(b))
	}
	return out
}

// jsonEscaped 是 encoding/json 預設的字串跳脫(& < > 換成 \u0026 等)去掉外層引號:Go 寫的伺服器常這樣回顯。
func jsonEscaped(v string) string {
	b, _ := json.Marshal(v) // 字串一定編得出來
	return string(b[1 : len(b)-1])
}

// jsonPlain 是不跳脫 & < > 的 JSON 字串跳脫(多數語言的 JSON 編碼器,例如 JS JSON.stringify;PHP json_encode 另外跳脫 /,由呼叫端再換)去掉外層引號。
func jsonPlain(v string) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // 字串一定編得出來
	t := strings.TrimSuffix(b.String(), "\n")
	return t[1 : len(t)-1]
}

// maxTrimPasses:ReadErrorBody 去尾最多幾輪。真正的半截秘密鏈只要幾輪。
const maxTrimPasses = 64

// ErrorTooLong:錯誤訊息超過 MaxErrorBody 時 RedactError 回的固定文字。
const ErrorTooLong = "provider 錯誤訊息過長,已略過"

// ReadErrorBody 讀 HTTP 錯誤本文(不做成 ProviderConfig 的方法:ProviderConfig 是公開型別,公開 API 不能多出收 Reader 的方法),最多 MaxErrorBody bytes;讀到一半出錯回空字串(斷線切出的半截 key 會短於規則門檻遮不到)。
// 超過上限被切掉時,切點上可能是半截秘密:前面的內容遮完可能縮到 500 字內(整段私鑰換成一個標記、重複的秘密合併),
// 半截就落在留下的範圍裡。所以去掉結尾那串不含空白的字,再反覆去掉跟任何秘密形式開頭相同的結尾(秘密本身含空白時),直到結尾不再變。
// 去尾的輪數超過 maxTrimPasses 時整段捨棄、回空字串。呼叫端之後照舊 RedactError 再截斷。
func ReadErrorBody(c ProviderConfig, r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, MaxErrorBody))
	if err != nil {
		return ""
	}
	if len(b) < MaxErrorBody { // 剛好讀滿上限就當成可能被切掉(剛好等長的本文只會多去掉結尾,不會漏)
		return string(b)
	}
	s := strings.TrimRightFunc(string(b), func(r rune) bool { return !unicode.IsSpace(r) })
	var forms []string
	for _, v := range c.Headers {
		forms = append(forms, secretForms(v)...)
	}
	forms = append(forms, secretForms(c.APIKey)...)
	// 重複到結尾不再變:去掉一個形式的開頭之後,前面完整秘密的後半可能變成新的結尾(s 只會變短,一定會停)。
	// 輪數有上限:秘密是前導空白加長 token、本文全是空白時每輪只去 1、2 個 byte,會跑上萬輪;
	// 超過上限整段捨棄(空字串不會留半截秘密,錯誤訊息只留狀態碼)。
	for pass, changed := 0, true; changed; pass++ {
		if pass >= maxTrimPasses {
			return ""
		}
		changed = false
		for _, f := range forms {
			for k := len(f) - 1; k > 0; k-- {
				if strings.HasSuffix(s, f[:k]) {
					s, changed = s[:len(s)-k], true
					break
				}
			}
		}
	}
	return s
}

// RedactFinal 是錯誤送出前(ErrorMessage)的最後一次遮蔽:網路、解碼等沒經過前面遮蔽的錯誤靠這次遮。
// 秘密是 [REDACTED] 標記的一段時(例如金鑰就是 REDACTED),已遮已截的訊息會再變長(CodeRabbit PR #24);
// 遮完超過 500 與遮之前長度的較大者就照 UTF-16 截掉。截的是遮完的文字,不會留下半截秘密。
func (c ProviderConfig) RedactFinal(s string) string {
	out := c.RedactError(s)
	if limit := max(500, entity.UTF16Len(s)); entity.UTF16Len(out) > limit {
		out = entity.SliceUTF16(out, limit)
	}
	return out
}

// RedactError 遮 provider 錯誤訊息:每個 Headers 值(可能是 proxy 的憑證,伺服器會在錯誤本文回顯)與 APIKey 的
// secretForms 都當成秘密,經 entity.RedactWith 在原文上取命中範圍的聯集一次換成 [REDACTED],內建規則也在原文上跑:
// 先換掉一個秘密的話,包含它的另一個秘密(header 是 APIKey 的一段)與規則(header 值是 JSON 鍵名 password)會比對不到。
// 要在截斷前呼叫,否則半截秘密短於門檻遮不到。去頭尾空白後短於 minSecretLen 的值不換(審查 M-i)。
// 超過 MaxErrorBody 的訊息不遮,直接回 ErrorTooLong(SSE 錯誤訊息可接近 8 MiB,遮蔽的配置量是輸入的上百倍)。
func (c ProviderConfig) RedactError(s string) string {
	if len(s) > MaxErrorBody { // 遮蔽每個輸入 byte 要配置約 100 bytes;換成固定文字不留原文,不會留半截秘密(呼叫端本來就截到 500 字)
		return ErrorTooLong
	}
	var vals []string
	for _, v := range c.Headers {
		vals = append(vals, secretForms(v)...)
	}
	vals = append(vals, secretForms(c.APIKey)...)
	out, _ := entity.RedactWith(s, entity.SecretReplacer(vals))
	return out
}

// UnmarshalJSON:privacy 以外的欄位照 encoding/json 預設解碼(欄位名不分大小寫,camelCase 鍵照樣對得上)。
// privacy 只看剛好叫 "privacy" 的鍵(Ruling G16;重複鍵最後一個生效):
// null → PrivacyNull;字串 → Privacy;其他 JSON 型別 → 無法辨識(remote + privacy_override)。
// 大小寫不同的 privacy、baseUrl、headers、apiKey 鍵(Privacy、BASEURL、Headers、APIKEY…)不管值是什麼一律當無法辨識(不是忽略),
// 但不能讓 encoding/json 的不分大小寫比對拿它的值把 privacy 降成 local(G16、G23)。
// 沒有任何 privacy 鍵時 Privacy、PrivacyNull 保持原值(encoding/json 對沒出現的鍵的慣例)。
// 回 error 時 Privacy 一律是無法辨識(remote)。不支援 Decoder.DisallowUnknownFields:這裡自己呼叫 json.Unmarshal,
// 未知欄位照 encoding/json 預設忽略。
func (c *ProviderConfig) UnmarshalJSON(b []byte) error {
	type plain ProviderConfig // 沒有 UnmarshalJSON,避免遞迴
	aux := struct {
		*plain
		Privacy json.RawMessage `json:"privacy"` // 深度較淺,蓋過 plain.Privacy:所有大小寫的 privacy 鍵都進這裡,不會寫到 c.Privacy、也不會型別錯誤
	}{plain: (*plain)(c)}
	unrecognized := func() { // 空字串 = 無法辨識(ResolvePrivacy 當 remote 並寫稽核);Marshal 後再解碼結果不變
		u := entity.Privacy("")
		c.Privacy = &u
	}
	// 解碼失敗時其他欄位可能已寫了一半(例如 loopback 的 baseUrl):privacy 先設成無法辨識再回 error,
	// 呼叫端忽略 error 也只會得到 remote(審查 m9)
	if err := json.Unmarshal(b, &aux); err != nil {
		unrecognized()
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		unrecognized()
		return err
	}
	if raw, ok := keys["privacy"]; ok {
		var s *string
		if json.Unmarshal(raw, &s) != nil {
			unrecognized() // 數字、布林、物件、陣列
		} else if s == nil {
			c.Privacy, c.PrivacyNull = nil, true
		} else {
			p := entity.Privacy(*s)
			c.Privacy = &p
		}
	}
	// 判斷隱私看 privacy、baseUrl、headers、apiKey,而且只認剛好這樣拼的鍵。大小寫變體會讓 encoding/json 換掉這四個鍵的值
	// (例如 "Headers":null 清空 header、"BASEURL" 換成 loopback、"APIKEY":"" 清空 key),可能把 remote 降成 local
	// → 一律當無法辨識(G16、G23、審查 M-j)
	for k := range keys {
		for _, exact := range []string{"privacy", "baseUrl", "headers", "apiKey"} {
			if k != exact && strings.EqualFold(k, exact) { // 與 encoding/json 的欄位名比對規則相同
				unrecognized()
			}
		}
	}
	return nil
}

// Compat 是 OpenAI 相容 provider 的相容選項。
type Compat struct {
	AppleFM            bool
	SupportsStrictMode bool
	MaxTokensField     string // "" = "max_tokens";或 "max_completion_tokens"
}

const (
	DefaultContextWindow = 200000
	DefaultMaxTokens     = 4096
)

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "" // 壞 URL:host 留空
	}
	return u.Hostname()
}

// ResolveProviderPrivacy 解析隱私等級;明填 local 但 baseURL 不是 loopback、或明填了無法辨識的值(當 remote)時寫 privacy_override 稽核。
// 第二個回傳值是 entity.ResolvePrivacy 的 override(明填 local 但 baseURL 不是 loopback;無法辨識的值不算),給 CreateProvider 回錯用。
func ResolveProviderPrivacy(cfg ProviderConfig, audit entity.AuditSink) (entity.Privacy, bool) {
	if audit == nil {
		audit = entity.NullAudit()
	}
	if cfg.PrivacyNull { // 明填 null 當成無法辨識的值(cfg 是複本,不改呼叫端)
		null := entity.Privacy("")
		cfg.Privacy = &null
	}
	privacy, override := entity.ResolvePrivacy(cfg.BaseURL, cfg.Privacy, cfg.Headers, cfg.APIKey)
	if override {
		safeWrite(audit, entity.AuditEvent{Kind: "privacy_override", Host: hostOf(cfg.BaseURL), Reason: "provider " + cfg.Name + " 明填 local 但 baseUrl 不是 loopback"})
	} else if cfg.Privacy != nil && *cfg.Privacy != entity.Local && *cfg.Privacy != entity.Remote {
		// 原值不寫進稽核(不是每個 sink 都會遮蔽)
		safeWrite(audit, entity.AuditEvent{Kind: "privacy_override", Host: hostOf(cfg.BaseURL), Reason: "provider " + cfg.Name + " 的 privacy 值無法辨識,當 remote"})
	}
	return privacy, override
}

// createProvider 工廠不放這裡:repository 被 providers/openai 匯入,這裡再匯入 openai 會形成 import cycle
// (Go 不允許循環 import)。工廠在 providers.CreateProvider。
