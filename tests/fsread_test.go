//go:build test

package cuirass_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// fsreadRead 讀 ReadDirs[0] 裡的 a.log,再試著跳出資料夾;兩個結果放進工具結果。
// 路徑從 tc.ReadDirs 拿,不靠測試的區域變數(沙箱裡跑時碰不到)。
var fsreadRead = cuirass.ToolDef{
	Name: "fsread_read", Description: "d", Parameters: cuirass.Schema{"type": "object", "additionalProperties": false}, Effects: cuirass.EffectsFSRead,
	Execute: func(ctx context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		var read cuirass.FSReader = tc.FS
		inside, _ := read(ctx, filepath.Join(tc.ReadDirs[0], "a.log"))
		outside := ""
		if _, err := read(ctx, tc.ReadDirs[0]+"/../secret"); err != nil {
			outside = err.Error()
		}
		out := map[string]any{"inside": inside, "outside": outside}
		return cuirass.ToolOutput{Content: out, Details: out}, nil
	},
}

// 經 cuirass.New 建的 agent:fs-read 工具讀得到 ReadDirs 裡的檔案;跳出資料夾被擋,fs_block 稽核(帶工具與 agent 名稱)進使用者的 Audit。
func TestFSReadViaRoot(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.log"), []byte("ok log"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "secret"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "fsread_read"}}, {Text: "完"}}
	var inside, outside string
	var events []cuirass.AuditEvent
	audit := memAudit{mu: &sync.Mutex{}, out: &events}
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Privacy: cuirass.Remote, Script: &script})},
		System:    func() string { return "s" },
		Tools:     []cuirass.ToolDef{fsreadRead},
		Policy:    cuirass.PolicyOptions{ReadDirs: []string{dir}},
		Audit:     audit,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	a.On(func(e cuirass.Event) {
		if d, ok := e.Details.(map[string]any); ok && e.Type == cuirass.EventToolEnd {
			inside, _ = d["inside"].(string)
			outside, _ = d["outside"].(string)
		}
	})
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if inside != "ok log" || outside != "blocked path" {
		t.Fatalf("%q %q", inside, outside)
	}
	n := 0
	audit.mu.Lock()
	defer audit.mu.Unlock()
	for _, e := range events {
		if e.Kind == "fs_block" && e.Tool == "fsread_read" && e.Agent == "main" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("fs_block 稽核應該剛好一筆:%+v", events)
	}
}
