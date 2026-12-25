package entity

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
)

// session 存檔(契約 session-restore):[1 byte 版本][payload][64 bytes HMAC-SHA512]。
// 存檔不可信:先驗長度、再驗章、再看版本,最後才解析 payload;任何壞值都整包失敗,不做部分還原。

// SessionKeyMin 是 session 金鑰的最短長度(bytes)。
const SessionKeyMin = 32

const (
	sessionVersion = 1
	sessionMACLen  = sha512.Size
	sessionPrefix  = "cuirass-session\x00" // 只進 HMAC 輸入,隔開用途;不寫進存檔
)

// SessionState 是存檔的內容。DecodeSession 成功時 Mask、Book 都不是 nil。
// Budget.Exhausted 為 true 代表合法的鎖死狀態(之前還原失敗後又存檔),Turn 照存檔。
type SessionState struct {
	Messages []Message
	Budget   BudgetState
	Mask     *MaskSet
	Book     *NumberBook
}

type sessionPayload struct {
	Messages []Message   `json:"messages"`
	Budget   BudgetState `json:"budget"`
	Mask     []float64   `json:"mask"`
	Numbers  []float64   `json:"numbers"`
	Data     []string    `json:"data"`
}

// nonNil:空集合一律編成 [] 而不是 null(null 在還原時算壞值)。
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// EncodeSession 編碼並簽章。簽章前先用還原時的同一套驗證檢查自己的輸出,不過就回錯,
// 不產出一份還原時會被打成用完的存檔。
func EncodeSession(key []byte, st SessionState) ([]byte, error) {
	if len(key) < SessionKeyMin {
		return nil, errors.New("session 金鑰至少 32 bytes")
	}
	if st.Mask == nil || st.Book == nil {
		return nil, errors.New("session 缺 MaskSet 或 NumberBook")
	}
	payload, err := Stringify(sessionPayload{
		Messages: nonNil(st.Messages), Budget: st.Budget, Mask: nonNil(st.Mask.Values()),
		Numbers: nonNil(slices.Clone(st.Book.nums)), Data: nonNil(slices.Clone(st.Book.data)),
	})
	if err != nil {
		return nil, err
	}
	if _, ok := decodeSessionPayload(payload); !ok {
		return nil, errors.New("session 內容不合法,無法存檔")
	}
	return sealSession(key, sessionVersion, payload), nil
}

func sessionMAC(key []byte, version byte, payload []byte) []byte {
	h := hmac.New(sha512.New, key)
	h.Write([]byte(sessionPrefix))
	h.Write([]byte{version})
	h.Write(payload)
	return h.Sum(nil)
}

func sealSession(key []byte, version byte, payload []byte) []byte {
	out := make([]byte, 0, 1+len(payload)+sessionMACLen)
	out = append(out, version)
	out = append(out, payload...)
	return append(out, sessionMAC(key, version, payload)...)
}

// DecodeSession 驗章並解析。成功回 (狀態, "");失敗回零值與失敗類別:"format"、"signature"、"version"、"content"。
func DecodeSession(key, blob []byte) (SessionState, string) {
	if len(blob) < 1+sessionMACLen {
		return SessionState{}, "format"
	}
	version, payload, mac := blob[0], blob[1:len(blob)-sessionMACLen], blob[len(blob)-sessionMACLen:]
	if !hmac.Equal(mac, sessionMAC(key, version, payload)) {
		return SessionState{}, "signature"
	}
	if version != sessionVersion {
		return SessionState{}, "version"
	}
	st, ok := decodeSessionPayload(payload)
	if !ok {
		return SessionState{}, "content"
	}
	return st, ""
}

// decodeStrict:message=true 時拒收未知欄位、數字解成 float64(與 CloneJSON 過的紀錄相同,工具參數才不會變成 json.Number);
// 否則數字解成 json.Number,給額度與數字清單自己驗。
func decodeStrict(raw []byte, v any, message bool) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if message {
		d.DisallowUnknownFields()
	} else {
		d.UseNumber()
	}
	if d.Decode(v) != nil {
		return false
	}
	return d.Decode(&struct{}{}) == io.EOF // 後面不准再有東西
}

func decodeSessionPayload(p []byte) (SessionState, bool) {
	var top map[string]json.RawMessage
	if !decodeStrict(p, &top, false) || len(top) != 5 {
		return SessionState{}, false
	}
	for _, k := range []string{"messages", "budget", "mask", "numbers", "data"} {
		if v, ok := top[k]; !ok || string(v) == "null" {
			return SessionState{}, false
		}
	}
	msgs, ok := decodeSessionMessages(top["messages"])
	if !ok {
		return SessionState{}, false
	}
	budget, ok := decodeSessionBudget(top["budget"])
	if !ok {
		return SessionState{}, false
	}
	mask, ok1 := finiteNumbers(top["mask"])
	nums, ok2 := finiteNumbers(top["numbers"])
	var rawData []any
	if !ok1 || !ok2 || !decodeStrict(top["data"], &rawData, false) {
		return SessionState{}, false
	}
	book := NewNumberBook(DefaultNumberBookMax)
	book.Add(nums)
	for _, d := range rawData {
		s, ok := d.(string)
		if !ok {
			return SessionState{}, false
		}
		book.AddData(s)
	}
	return SessionState{Messages: msgs, Budget: budget, Mask: NewMaskSet(mask...), Book: book}, true
}

// decodeSessionMessages:只驗 role、part type、欄位型別、未知欄位與 badRawMessages 擋的鍵名、重複鍵、null;簽章已保證出自 Save,再嚴只會誤殺合法存檔。
func decodeSessionMessages(raw []byte) ([]Message, bool) {
	var msgs []Message
	if !decodeStrict(raw, &msgs, true) || msgs == nil || badRawMessages(raw) {
		return nil, false
	}
	for _, m := range msgs {
		if m.Role != RoleUser && m.Role != RoleAssistant && m.Role != RoleToolResult {
			return nil, false
		}
		for _, p := range m.Content {
			if p.Type != PartText && p.Type != PartThinking && p.Type != PartToolCall {
				return nil, false
			}
		}
	}
	return msgs, true
}

// badRawMessages 擋 encoding/json 放過的三種壞值,只看 Message、Part、Usage 這三層物件:
//   - 鍵名大小寫不同:它不分大小寫就收下。鍵名要與 json 標籤完全相同。
//   - 重複鍵(跳脫還原後比):struct 會合併兩份,只看最後一份會漏檢前面那份。
//   - 純量欄位是 null:它變零值。usage、content(訊息)與 args(part)是指標、slice、map,null 解成 nil
//     與沒給相同,不算型別錯。
//
// args 裡面不檢查:它是 map,重複鍵只留一份、不會合併;無效 UTF-8 的不同鍵序列化後也會撞成同一個鍵。
// 新增巢狀物件要在這裡補檢查。
func badRawMessages(raw []byte) bool {
	var msgs []json.RawMessage
	if json.Unmarshal(raw, &msgs) != nil {
		return true
	}
	for _, rm := range msgs {
		m, ok := objectOf(rm)
		if !ok || badKeys(m, messageKeys, "usage", "content") {
			return true
		}
		if u, has := m["usage"]; has {
			usage, ok := objectOf(u)
			if !ok || badKeys(usage, usageKeys) {
				return true
			}
		}
		var parts []json.RawMessage
		if c, has := m["content"]; has && json.Unmarshal(c, &parts) != nil {
			return true
		}
		for _, rp := range parts {
			p, ok := objectOf(rp)
			if !ok || badKeys(p, partKeys, "args") {
				return true
			}
		}
	}
	return false
}

// objectOf 把一個 JSON 物件拆成鍵值,有重複鍵回 false;null 回 nil map。只看這一層,不往下走。
func objectOf(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if string(raw) == "null" {
		return nil, true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	obj := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, false
		}
		k, _ := t.(string)
		var v json.RawMessage
		if _, dup := obj[k]; dup || d.Decode(&v) != nil {
			return nil, false
		}
		obj[k] = v
	}
	return obj, true
}

var (
	messageKeys = keySet("role", "content", "privacy", "ts", "provider", "stopReason", "errorMessage", "usage",
		"unverified", "toolCallId", "toolName", "isError", "notRun")
	partKeys  = keySet("type", "text", "id", "name", "args", "signature")
	usageKeys = keySet("input", "output")
)

func keySet(names ...string) map[string]bool {
	keys := map[string]bool{}
	for _, n := range names {
		keys[n] = true
	}
	return keys
}

// badKeys:有鍵名不在 keys(含大小寫不同),或 nullable 以外的鍵是 null。
func badKeys(obj map[string]json.RawMessage, keys map[string]bool, nullable ...string) bool {
	for k, v := range obj {
		if !keys[k] || string(v) == "null" && !slices.Contains(nullable, k) {
			return true
		}
	}
	return false
}

// decodeSessionBudget:不能用 BudgetState.UnmarshalJSON,它把所有壞值收成 Exhausted,分不出合法鎖死。
// session 剛好是 null、其餘完全合法 → 合法鎖死;其他壞值 → 失敗。
func decodeSessionBudget(raw []byte) (BudgetState, bool) {
	var v any
	if !decodeStrict(raw, &v, false) {
		return BudgetState{}, false
	}
	top, ok := v.(map[string]any)
	if !ok {
		return BudgetState{}, false
	}
	s, has := top["session"]
	locked := has && s == nil
	if locked {
		top["session"] = json.Number("0")
	}
	st := budgetStateFrom(top)
	if st.Exhausted {
		return BudgetState{}, false
	}
	if locked {
		return BudgetState{Turn: st.Turn, Tokens: st.Tokens, Exhausted: true}, true
	}
	return st, true
}

func finiteNumbers(raw []byte) ([]float64, bool) {
	var vs []any
	if !decodeStrict(raw, &vs, false) || vs == nil {
		return nil, false
	}
	out := make([]float64, 0, len(vs))
	for _, v := range vs {
		n, ok := v.(json.Number)
		if !ok {
			return nil, false
		}
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		out = append(out, f)
	}
	return out, true
}
