//go:build test

package cuirass_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// 經 cuirass.New 存檔、還原、竄改:toInternal 漏轉 Session 或 SessionKey 會安靜地從 0 開始,這裡要抓得到。
func TestSessionViaNew(t *testing.T) {
	key := bytes.Repeat([]byte{4}, 32)
	newAgent := func(session []byte) *cuirass.Agent {
		t.Helper()
		script := []cuirass.StubStep{{Text: "好"}}
		a, err := cuirass.New(cuirass.AgentOptions{
			Providers:  []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
			System:     func() string { return "s" },
			Audit:      cuirass.NullAudit(),
			SessionKey: key,
			Session:    session,
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := newAgent(nil)
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	blob, err := a.Save()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(a.Messages())
	got, _ := json.Marshal(newAgent(blob).Messages())
	if len(a.Messages()) == 0 || !bytes.Equal(got, want) {
		t.Fatalf("還原後紀錄不同:%s", got)
	}

	// os.ReadFile 讀到 0 bytes 的檔回非 nil 空 slice:要鎖死,不能等於沒給
	if e := newAgent([]byte{}); !e.Budget().Exhausted || len(e.Messages()) != 0 {
		t.Fatal("空的存檔要鎖死")
	}

	blob[len(blob)/2] ^= 1
	b := newAgent(blob)
	if len(b.Messages()) != 0 || !b.Budget().Exhausted {
		t.Fatal("竄改的存檔要鎖死")
	}
}
