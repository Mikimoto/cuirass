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

// 從 New 一路接到寫檔:同意後檔案寫入,稽核依序有 consent_granted、tool、fs_write,fs_write 記得是哪個工具、哪個 agent。
func TestFSWriteViaNew(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "save"}}, {Text: "完"}}
	var events []cuirass.AuditEvent
	audit := memAudit{mu: &sync.Mutex{}, out: &events}
	var werr error
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Privacy: cuirass.Remote, Script: &script})},
		System:    func() string { return "s" },
		Tools: []cuirass.ToolDef{{
			Name: "save", Description: "d", Parameters: cuirass.Schema{"type": "object", "additionalProperties": false}, Effects: cuirass.EffectsFSWrite,
			Execute: func(ctx context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				var write cuirass.FSWriter = tc.Write
				werr = write(ctx, target, "你好")
				return cuirass.ToolOutput{Content: "ok"}, nil
			},
		}},
		Policy:  cuirass.PolicyOptions{WriteDirs: []string{dir}},
		Audit:   audit,
		Consent: func(context.Context, cuirass.ConsentRequest) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "一"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(target); werr != nil || err != nil || string(b) != "你好" {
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
	if fsWrite.Tool != "save" || fsWrite.Agent != "main" {
		t.Fatalf("fs_write %+v", fsWrite)
	}
}
