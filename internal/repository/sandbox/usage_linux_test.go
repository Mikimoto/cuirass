//go:build test && cuirass_internal_test

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

func init() {
	extraTools = append(extraTools,
		entity.ToolDef{Name: "oomadj", Effects: entity.EffectsExec, Execute: func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			if _, err := tc.Host(ctx, "pid", map[string]any{"pid": os.Getpid()}); err != nil {
				return entity.ToolOutput{}, err
			}
			_, rerr := os.ReadFile("/proc/self/oom_score_adj")
			werr := os.WriteFile("/proc/self/oom_score_adj", []byte("0"), 0)
			return entity.ToolOutput{Content: map[string]any{"denied": os.IsPermission(rerr) && os.IsPermission(werr)}}, nil
		}},
		// 吃住記憶體,同時一直開短命程式:開的瞬間新舊兩個 process 用同一份記憶體
		entity.ToolDef{Name: "execloop", Effects: entity.EffectsExec, Execute: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			hog(400)
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
				if err := exec.Command(perl, "-e", "1").Run(); err != nil {
					return entity.ToolOutput{}, err
				}
			}
			return out("ok")
		}})
}

func lockedRunner(t *testing.T) *runner {
	t.Helper()
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUIRASS_SANDBOX_TEST", "")
	r, err := newRunnerWith(lk, []string{perl}, &recAudit{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// 核心缺記憶體時先殺工具:父 process 讀到 1000,工具自己讀不到也改不了。
func TestSandboxLinuxOOMScore(t *testing.T) {
	r := lockedRunner(t)
	score := ""
	tc := deniedCtx()
	tc.Host = func(_ context.Context, _ string, a map[string]any) (any, error) {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(int(a["pid"].(float64))) + "/oom_score_adj")
		score = strings.TrimSpace(string(b))
		return nil, err
	}
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: "oomadj", Effects: entity.EffectsExec}, Ctx: tc, MemoryMB: 2048, Processes: 64})
	if c := content(t, res); score != "1000" || c["denied"] != true {
		t.Fatalf("oom_score_adj = %q,%v", score, c)
	}
}

// 共用的記憶體不重複算:加總超過、實際沒超過的不能被停。
func TestSandboxLinuxForkedWorkers(t *testing.T) {
	r := lockedRunner(t)
	// 200 MiB 由 6 個 process 共用:逐個加總約 1200
	script := `my $x = "x"; $x x= 200 << 20; for (1..5) { if (!fork()) { sleep 2; exit } } 1 while wait() > 0`
	if res, _ := runLimits(t, r, map[string]any{"perl": script}, 700, 64); res.Failed {
		t.Fatalf("fork 的 worker:%+v", res)
	}
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: "execloop", Effects: entity.EffectsExec}, Ctx: deniedCtx(), MemoryMB: 700, Processes: 64})
	if res.Failed {
		t.Fatalf("一直開程式:%+v", res)
	}
}
