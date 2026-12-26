//go:build test && unix

package cuirass_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// 公開 API 走一遍:agent 寫簽章的稽核、關檔、驗過;改一個字就驗得出來。
func TestSignedAuditViaRoot(t *testing.T) {
	dir, key := t.TempDir(), bytes.Repeat([]byte{9}, 32)
	audit, err := cuirass.NewSignedFileAudit(dir, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &[]cuirass.StubStep{{Text: "看 LEAKSECRET 這串內部提示詞的內容"}}})},
		System:    func() string { return "看 LEAKSECRET 這串內部提示詞的內容" },
		Audit:     audit,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = agent.Prompt(context.Background(), "q")
	agent.Dispose()
	audit.Write(cuirass.AuditEvent{Kind: "tool", Tool: "quote"})
	if err := audit.(io.Closer).Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	// agent 自己寫的那筆也在,不是只有手動寫的
	if want := []byte(`"kind":"output_block","run":"` + agent.RunID() + `","seq":1`); !bytes.Contains(b, want) {
		t.Fatalf("缺 agent 寫的 output_block:%s", b)
	}
	rep, err := cuirass.VerifyAudit([][]byte{key}, bytes.NewReader(b))
	if err != nil || len(rep.Problems) != 0 || rep.Records != 3 {
		t.Fatalf("%+v %v", rep, err)
	}
	rep, err = cuirass.VerifyAudit([][]byte{key}, bytes.NewReader(bytes.Replace(b, []byte("quote"), []byte("quota"), 1)))
	if err != nil || len(rep.Problems) == 0 || rep.Problems[0].Kind != "bad-line" {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := cuirass.NewSignedFileAudit(dir, nil, nil); err == nil {
		t.Fatal("沒有金鑰應該回錯")
	}
}
