package usecase

import (
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// newRunID 用十六進位:rand.Text() 的字元集偶爾會湊成金鑰的樣子,被稽核檔的機密遮蔽遮掉。
func newRunID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // 不會回錯(Go 1.24 起,讀不到亂數直接終止程式)
	return hex.EncodeToString(b)
}

// runAudit 包住使用者的 sink,填上執行編號與序號;agent 空白時補上名稱。
// 只用原子計數、不上鎖:sink 卡住時不能擋住其他寫入。寫入失敗也用掉號碼,才看得到跳號。
type runAudit struct {
	next       entity.AuditSink
	run, agent string
	seq        atomic.Uint64
}

func (r *runAudit) Write(e entity.AuditEvent) bool {
	e.Run, e.Seq = r.run, r.seq.Add(1)
	if e.Agent == "" {
		e.Agent = r.agent
	}
	return r.next.Write(e)
}

// turnAudit 填上輪次。每一輪各包一個:被放棄的 goroutine 晚寫時,記的仍是它原本那一輪。
type turnAudit struct {
	next entity.AuditSink
	turn int
}

func (t turnAudit) Write(e entity.AuditEvent) bool {
	e.Turn = t.turn
	return t.next.Write(e)
}
