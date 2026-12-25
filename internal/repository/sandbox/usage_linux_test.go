//go:build test && cuirass_internal_test

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

func init() {
	if os.Getenv("CUIRASS_THREAD_HELPER") == "1" {
		// init 一定在主執行緒上跑:吃了記憶體之後只結束這條執行緒,15 秒後整個結束
		hog(200)
		go func() { time.Sleep(15 * time.Second); os.Exit(0) }()
		_, _, _ = syscall.Syscall(syscall.SYS_EXIT, 0, 0, 0)
	}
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

// 一直換新的程式、每個都拿著同一大塊記憶體:每次量都是新 pid,也要停得掉。
func TestSandboxLinuxForkChainMemory(t *testing.T) {
	r := lockedRunner(t)
	// 每一代活 10ms 就換下一代;先開好再吃記憶體,10 秒後自己結束
	script := `my $x = "x"; $x x= 600 << 20; my $end = time + 10; while (time < $end) { exit if fork(); select(undef, undef, undef, 0.01) }`
	// 第一代結束後 perl 就算跑完,所以外面再包一層等著
	script = `if (!fork()) { ` + script + ` exit } sleep 12`
	start := time.Now()
	res, pg := runLimits(t, r, map[string]any{"perl": script}, 400, 64)
	if res.Limit != usecase.LimitMemory || time.Since(start) > 5*time.Second || !groupGone(pg) {
		t.Fatalf("%v 後:%+v", time.Since(start), res)
	}
}

// 主執行緒先結束、別的執行緒還拿著記憶體:照樣量得到。
func TestMeterLinuxMainThreadExited(t *testing.T) {
	c := exec.Command(os.Args[0], "-test.run=^TestMeterLinuxMainThreadExited$")
	c.Env = append(os.Environ(), "CUIRASS_THREAD_HELPER=1")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	m := newMeter(c.Process.Pid)
	for range 300 {
		time.Sleep(20 * time.Millisecond)
		st, err := procStat(c.Process.Pid)
		if err != nil || st.state != 'Z' {
			continue
		}
		for _, max := range []uint64{1 << 40, 1} {
			if n, mem, err := m.sample(max); err != nil || n != 1 || mem < 200<<20 {
				t.Fatalf("max %d:%d 個,%d MiB,%v", max, n, mem>>20, err)
			}
		}
		return
	}
	t.Fatal("主執行緒沒結束")
}

// 上一代在群組裡、虛擬大小差不多,而且剛開或上一代在等的才合併。
func TestMergeShared(t *testing.T) {
	const mb = 1 << 20
	for name, c := range map[string]struct {
		child stat
		seen  bool
		waits int
		want  uint64
	}{
		"共用同一份":      {stat{ppid: 1, vsize: 1040 * mb}, false, 0, 500 * mb},
		"上次就在":       {stat{ppid: 1, vsize: 1040 * mb}, true, 0, 900 * mb},
		"上次就在、上一代在等": {stat{ppid: 1, vsize: 1040 * mb}, true, 1, 500 * mb},
		"虛擬大小差很多":    {stat{ppid: 1, vsize: 1100 * mb}, false, 1, 900 * mb},
		"上一代不在群組":    {stat{ppid: 9, vsize: 1040 * mb}, false, 1, 900 * mb},
	} {
		use := map[int]usage{1: {shared: 400 * mb}, 2: {shared: 500 * mb}}
		mergeShared(use, map[int]stat{1: {vsize: 1000 * mb}, 2: c.child}, map[int]bool{1: true, 2: c.seen}, map[int]int{1: c.waits}, 1)
		if got := use[1].shared + use[2].shared; got != c.want {
			t.Errorf("%s:%d MiB", name, got/mb)
		}
	}
}
