package repository

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// clean:寫入端一律先遮蔽再壓單行(呼叫端給的欄位可能帶參數原文或控制字元)。
func clean(s string) string { return entity.OneLine(entity.Redact(s), 0) }

// cleanName:識別名稱不套用 authorization 整行遮(見 entity.RedactName)。
func cleanName(s string) string { return entity.OneLine(entity.RedactName(s), 0) }

// auditRecord 的欄位順序固定;字串空值與 nil 不寫。
type auditRecord struct {
	Ts     string `json:"ts"`
	Kind   string `json:"kind"`
	Run    string `json:"run,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
	Turn   int    `json:"turn,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Args   any    `json:"args,omitempty"` // any:空 map 仍寫 {}
	Host   string `json:"host,omitempty"`
	Reason string `json:"reason,omitempty"`
	Count  *int   `json:"count,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Name   string `json:"name,omitempty"`
	By     string `json:"by,omitempty"`
	// 只有簽章時才有(entity/auditsign.go);mac 由 entity.SealAuditLine 接在最後
	Chain string `json:"chain,omitempty"`
	N     uint64 `json:"n,omitempty"`
	After string `json:"after,omitempty"`
	End   bool   `json:"end,omitempty"`
}

// fileAudit 是 append-only 稽核日誌(JSON Lines)。建立時不碰檔案系統;寫入失敗回 false、永不 panic;
// 連續失敗只 warn 一次,成功寫入過之後再失敗會再 warn。f 是重用的 handle(見 logHandle),mu 保護。sign 為 nil 時不簽章。
type fileAudit struct {
	dir    string
	warn   func(string)
	mu     sync.Mutex
	warned bool
	f      *os.File
	closed bool
	sign   *auditSigner
}

// NewFileAudit 建立寫檔的稽核。warn 為 nil 時寫到標準 log(stderr):稽核寫不進去不能沒有聲音。
func NewFileAudit(dir string, warn func(string)) entity.AuditSink {
	if warn == nil {
		warn = func(msg string) { log.Println("cuirass audit:", msg) }
	}
	return &fileAudit{dir: dir, warn: warn}
}

func (a *fileAudit) Write(e entity.AuditEvent) bool {
	msg, ok := a.write(e)
	if msg != "" && a.warn != nil {
		// 鎖外呼叫:warn 回頭寫同一個 sink 也不會死鎖;warn panic 也不外洩
		func() {
			defer func() { _ = recover() }()
			a.warn(msg)
		}()
	}
	return ok
}

// write 持鎖寫一行;失敗且還沒 warn 過時回傳要 warn 的訊息。
func (a *fileAudit) write(e entity.AuditEvent) (msg string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			msg, ok = a.fail(fmt.Errorf("%v", r)), false
		}
	}()
	if a.closed {
		return a.fail(errors.New("sink 已關閉")), false
	}
	if err := a.append(e, false); err != nil {
		return a.fail(err), false
	}
	a.warned = false
	return "", true
}

// append 編碼並寫一行(呼叫端持鎖)。end = 這是 Close 寫的最後一筆,只有簽章時用。
func (a *fileAudit) append(e entity.AuditEvent, end bool) error {
	rec := newRecord(e)
	if a.sign != nil {
		return a.appendSigned(rec, end)
	}
	line, err := encodeRecord(rec)
	if err != nil {
		return err
	}
	if a.f, _, err = logHandle(a.dir, a.f, os.O_WRONLY); err != nil {
		return err
	}
	_, err = a.f.Write(line)
	return err
}

// Close 關掉重用的 handle(實作 io.Closer,呼叫端以型別斷言取得)。之後的 Write 一律失敗並 warn,不重新開檔;
// 有簽章而且寫過時,先寫一筆結尾;寫不進去照樣關檔並回錯。重複呼叫回 nil。Agent.Dispose 不呼叫它:sink 可能被多個 agent 共用,由建立它的呼叫端負責關閉。
func (a *fileAudit) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	var end error
	if a.sign != nil && a.sign.n > 0 {
		end = a.append(entity.AuditEvent{Kind: "audit_close"}, true)
	}
	if a.f == nil {
		return end
	}
	err := a.f.Close()
	a.f = nil
	if end != nil {
		return errors.Join(end, err)
	}
	return err
}

// fail 只在連續失敗的第一次回傳 warn 訊息(呼叫端持鎖)。
func (a *fileAudit) fail(err error) string {
	if a.warned {
		return ""
	}
	a.warned = true
	return "audit 寫入失敗:" + entity.OneLine(entity.Redact(err.Error()), 0)
}

func newRecord(e entity.AuditEvent) auditRecord {
	rec := auditRecord{
		Ts:     time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Kind:   cleanName(e.Kind),
		Run:    cleanName(e.Run),
		Seq:    e.Seq,
		Turn:   e.Turn,
		Tool:   cleanName(e.Tool),
		Host:   clean(e.Host),
		Reason: clean(e.Reason),
		Count:  e.Count,
		From:   clean(e.From),
		To:     clean(e.To),
		Agent:  cleanName(e.Agent),
		Name:   cleanName(e.Name),
		By:     clean(e.By),
	}
	if e.Args != nil {
		// 呼叫端不一定先過濾過;寫入端再套同一套規則(只留原始型別、字串遮蔽截斷)
		keys := make([]string, 0, len(e.Args))
		for k := range e.Args {
			keys = append(keys, k)
		}
		args := entity.FilterAuditArgs(e.Args, keys)
		for k, v := range args {
			args[k] = jsonSafe(v)
		}
		rec.Args = args
	}
	return rec
}

// encodeRecord 編成一行 JSON,含結尾的 "\n"。
func encodeRecord(rec auditRecord) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // 與 JSON.stringify 一樣不轉 < > &
	if err := enc.Encode(rec); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil // Encode 已附 "\n"
}

// jsonSafe:JSON 寫不出來的值(NaN、±Inf、不合法的 json.Number)照 JSON.stringify 的規則寫成 null,不丟事件。
func jsonSafe(v any) any {
	if _, err := json.Marshal(v); err != nil {
		return nil
	}
	return v
}

// safeWrite 寫一筆稽核;sink panic 算寫入失敗(audit-log 契約),不讓呼叫端 panic。擋下照樣擋,不看寫入結果。
func safeWrite(audit entity.AuditSink, e entity.AuditEvent) {
	defer func() { _ = recover() }()
	audit.Write(e)
}
