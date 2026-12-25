package repository

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Mikimoto/cuirass/internal/entity"
)

const (
	auditTailMax  = 64 << 10 // 開檔時往回找上一筆的範圍
	auditFieldMax = 1024     // 簽章時每個字串欄位的上限(UTF-16 code unit);Host 等欄位來自工具,本身沒有長度限制
	auditNumMax   = 200      // 簽章時 args 裡 json.Number 的上限,與字串參數相同
)

// auditSigner 是一個 sink 的簽章狀態,fileAudit.mu 保護。
type auditSigner struct {
	key   []byte
	chain string
	n     uint64 // 已經寫進檔案的最後一個編號
	torn  bool   // 檔尾可能是半行:剛開檔,或上一次寫入出錯。寫成一筆才清掉
}

// NewSignedFileAudit 建立寫檔並簽章的稽核,格式見 entity/auditsign.go。
func NewSignedFileAudit(dir string, key []byte, warn func(string)) (entity.AuditSink, error) {
	if len(key) < entity.AuditKeyMin {
		return nil, fmt.Errorf("稽核金鑰至少 %d bytes", entity.AuditKeyMin)
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id) // 不會回錯(Go 1.24 起,讀不到亂數直接終止程式)
	a := NewFileAudit(dir, warn).(*fileAudit)
	a.sign = &auditSigner{key: bytes.Clone(key), chain: hex.EncodeToString(id)}
	return a, nil
}

// appendSigned 編號、簽章、寫一行(呼叫端持鎖)。檔案內容有沒有被動過不在這裡管,照樣寫。
func (a *fileAudit) appendSigned(rec auditRecord, end bool) error {
	f, opened, err := logHandle(a.dir, a.f, os.O_RDWR)
	a.f = f
	s := a.sign
	s.torn = s.torn || opened // 先記下:這一筆在寫入前就失敗的話,下一筆還是要看檔尾
	if err != nil {
		return err
	}
	rec.limit()
	rec.Chain, rec.N, rec.End = s.chain, s.n+1, end
	var buf []byte
	if s.torn || s.n == 0 {
		tail, empty, err := readTail(f)
		if err != nil || len(tail) > 0 && tail[len(tail)-1] != '\n' {
			buf = append(buf, '\n') // 檔尾是半行,或讀不到:先換行,這一筆才不會黏在後面
		}
		if s.n == 0 {
			switch {
			case err != nil:
				rec.After = entity.AuditAfterUnknown
			case empty:
				rec.After = entity.AuditAfterNew
			default:
				rec.After = entity.LastAuditRef(s.key, tail)
			}
		}
	}
	obj, err := encodeRecord(rec)
	if err != nil {
		return err
	}
	line := entity.SealAuditLine(s.key, bytes.TrimSuffix(obj, []byte("\n")))
	if len(line) > entity.AuditLineMax {
		return errors.New("稽核紀錄太長")
	}
	buf = append(append(buf, line...), '\n')
	w, err := f.Write(buf)
	s.wrote(w, len(buf), err)
	return err
}

// wrote 記下寫入結果:total bytes 裡寫了 w 個。只差換行也算寫進去了:驗證時讀得到這一行,編號不能重用。
func (s *auditSigner) wrote(w, total int, err error) {
	if w >= total-1 {
		s.n++
	}
	s.torn = err != nil
}

// readTail 讀檔尾最多 auditTailMax bytes。
func readTail(f *os.File) (tail []byte, empty bool, err error) {
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	n := min(st.Size(), auditTailMax)
	tail = make([]byte, n)
	got, err := f.ReadAt(tail, st.Size()-n)
	if err == io.EOF { // 讀的時候被截短
		err = nil
	}
	return tail[:got], st.Size() == 0, err
}

// limit 截短欄位(已經遮蔽過),讓一行不超過 entity.AuditLineMax。
func (r *auditRecord) limit() {
	for _, p := range []*string{&r.Kind, &r.Run, &r.Tool, &r.Host, &r.Reason, &r.From, &r.To, &r.Agent, &r.Name, &r.By} {
		*p = entity.SliceUTF16(*p, auditFieldMax)
	}
	args, _ := r.Args.(map[string]any)
	for k, v := range args {
		if num, ok := v.(json.Number); ok && len(num) > auditNumMax {
			args[k] = string(num[:auditNumMax])
		}
	}
}
