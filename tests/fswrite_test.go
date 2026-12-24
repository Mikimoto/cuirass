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

// fswriteSave 把「你好」寫進 WriteDirs[0]/out.txt,寫入的錯誤(沒有就空字串)放進工具結果。
// 路徑從 tc.WriteDirs 拿,不靠測試的區域變數(沙箱裡跑時碰不到)。
var fswriteSave = cuirass.ToolDef{
	Name: "fswrite_save", Description: "d", Parameters: cuirass.Schema{"type": "object", "additionalProperties": false}, Effects: cuirass.EffectsFSWrite,
	Execute: func(ctx context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
		var write cuirass.FSWriter = tc.Write
		content, werr := "ok", ""
		if err := write(ctx, filepath.Join(tc.WriteDirs[0], "out.txt"), "你好"); err != nil {
			content, werr = err.Error(), err.Error()
		}
		return cuirass.ToolOutput{Content: content, Details: werr}, nil
	},
}

// 從 New 一路接到寫檔:同意後檔案寫入,稽核依序有 consent_granted、tool、fs_write,fs_write 記得是哪個工具、哪個 agent。
func TestFSWriteViaNew(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "fswrite_save"}}, {Text: "完"}}
	var events []cuirass.AuditEvent
	audit := memAudit{mu: &sync.Mutex{}, out: &events}
	werr := "工具沒有跑"
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Privacy: cuirass.Remote, Script: &script})},
		System:    func() string { return "s" },
		Tools:     []cuirass.ToolDef{fswriteSave},
		Policy:    cuirass.PolicyOptions{WriteDirs: []string{dir}},
		Audit:     audit,
		Consent: func(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
			return cuirass.ConsentAnswer{OK: true, By: "u1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	a.On(func(e cuirass.Event) {
		if e.Type == cuirass.EventToolEnd {
			werr, _ = e.Details.(string)
		}
	})
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(target); werr != "" || err != nil || string(b) != "你好" {
		t.Fatalf("寫檔 %v,讀回 %q %v", werr, b, err)
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	var kinds []string
	var fsWrite *cuirass.AuditEvent
	for i, e := range events {
		switch e.Kind {
		case "consent_granted", "tool", "fs_write":
			kinds = append(kinds, e.Kind)
		}
		if e.Kind == "fs_write" {
			fsWrite = &events[i]
		}
	}
	if len(kinds) != 3 || kinds[0] != "consent_granted" || kinds[1] != "tool" || kinds[2] != "fs_write" {
		t.Fatalf("稽核順序 %v", kinds)
	}
	if fsWrite.Tool != "fswrite_save" || fsWrite.Agent != "main" {
		t.Fatalf("fs_write %+v", fsWrite)
	}
}
