//go:build test && cuirass_internal_test

package sandbox

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		}},
		// 邊載入 600 MiB、邊用幾條 goroutine 一直開短命程式
		entity.ToolDef{Name: "loadexec", Effects: entity.EffectsExec, Execute: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			var wg sync.WaitGroup
			var stop atomic.Bool
			for range 4 {
				wg.Go(func() {
					for !stop.Load() {
						_ = exec.Command(perl, "-e", "1").Run()
					}
				})
			}
			var data [][]byte
			for range 600 {
				data = append(data, bytes.Repeat([]byte{1}, 1<<20))
				time.Sleep(3 * time.Millisecond)
			}
			stop.Store(true)
			wg.Wait()
			return out(strconv.Itoa(len(data)))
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

// execLoopMB 要大於工具自己用的,小於它的兩倍:重複算一份就會被停。-race 下用得多,上限另外給。
var execLoopMB = map[string]int{"execloop": 700, "loadexec": 1000}

// 一直開短命程式的正常工具不能被停,邊開邊配置記憶體也一樣。
func TestSandboxLinuxExecLoop(t *testing.T) {
	r := lockedRunner(t)
	for name, mb := range execLoopMB {
		res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: name, Effects: entity.EffectsExec}, Ctx: deniedCtx(), MemoryMB: mb, Processes: 64})
		if res.Failed {
			t.Errorf("%s:%+v", name, res)
		}
	}
}

// 一直換新的程式、每個都拿著同一大塊記憶體:每次量都是新 pid,也要停得掉。
func TestSandboxLinuxForkChainMemory(t *testing.T) {
	r := lockedRunner(t)
	for _, life := range []string{"0.01", "0.0005"} { // 每一代活多久(秒)
		t.Run(life, func(t *testing.T) { chainMemory(t, r, life) })
	}
}

func chainMemory(t *testing.T, r *runner, life string) {
	// 先吃記憶體再一代換一代,10 秒後自己結束
	script := `my $x = "x"; $x x= 600 << 20; my $end = time + 10; while (time < $end) { exit if fork(); select(undef, undef, undef, ` + life + `) }`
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
			if u, err := m.sample(nil, max, 1); err != nil || u.procs != 1 || u.mem < 200<<20 {
				t.Fatalf("max %d:%+v,%v", max, u, err)
			}
		}
		return
	}
	t.Fatal("主執行緒沒結束")
}

func TestMergeShared(t *testing.T) {
	const mb = 1 << 20
	kid := stat{ppid: 1}
	for name, c := range map[string]struct {
		child stat
		mm    string
		mem   uint64
		seen  int
		par   forking
		want  uint64
	}{
		"上一代在等":        {kid, "a", 500, 0, forking{waiting: 1}, 500},
		"上次就在、上一代在等":   {kid, "a", 500, 1, forking{waiting: 1}, 500},
		"等太久":          {kid, "a", 500, maxMerge + 1, forking{1, 1}, 900},
		"上一代先醒了,數字一樣":  {kid, "a", 402, 1, forking{others: 1}, 402},
		"數字一樣,可是一直都在":  {kid, "a", 402, maxLate + 1, forking{others: 1}, 802},
		"上一代沒在等,數字差很多": {kid, "a", 500, 0, forking{others: 9}, 900},
		"已經 execve":    {kid, "b", 402, 0, forking{1, 1}, 802},
		"上一代不在群組":      {stat{ppid: 9}, "a", 402, 0, forking{1, 1}, 802},
	} {
		use := map[int]usage{1: {shared: 400 * mb, mm: "a"}, 2: {shared: c.mem * mb, mm: c.mm}}
		mergeShared(use, map[int]stat{1: {}, 2: c.child}, map[int]int{1: 9, 2: c.seen}, map[int]forking{1: c.par}, 1)
		if got := use[1].shared + use[2].shared; got != c.want*mb {
			t.Errorf("%s:%d MiB", name, got/mb)
		}
	}
	// 一條執行緒最多合併一個,數字最接近的優先
	use := map[int]usage{1: {shared: 400}, 2: {shared: 50}, 3: {shared: 401}, 4: {shared: 60}}
	mergeShared(use, map[int]stat{1: {}, 2: {ppid: 1}, 3: {ppid: 1}, 4: {ppid: 1}}, nil, map[int]forking{1: {waiting: 1}}, 1)
	if use[1].shared != 401 || use[2].shared != 50 || use[3].shared != 0 || use[4].shared != 60 {
		t.Errorf("一條執行緒:%+v", use)
	}
}

// 一層接一層的 vfork 全都用同一份記憶體:先處理哪一個都只算一份。
func TestMergeSharedNested(t *testing.T) {
	for _, mem := range [][3]uint64{{400, 401, 403}, {403, 402, 400}, {400, 400, 400}} { // 差距小的先處理
		use := map[int]usage{1: {shared: mem[0]}, 2: {shared: mem[1]}, 3: {shared: mem[2]}}
		mergeShared(use, map[int]stat{1: {}, 2: {ppid: 1}, 3: {ppid: 2}}, nil, map[int]forking{1: {waiting: 1}, 2: {waiting: 1}}, 1)
		if sum := use[1].shared + use[2].shared + use[3].shared; sum != max(mem[0], mem[1], mem[2]) {
			t.Errorf("%v:%+v", mem, use)
		}
	}
	// 讀到一半 pid 被重用,上一代的關係繞成一圈:要停得下來,也不能算成 0
	use := map[int]usage{1: {}, 2: {shared: 400}, 3: {shared: 400}}
	mergeShared(use, map[int]stat{1: {}, 2: {ppid: 3}, 3: {ppid: 2}}, nil, map[int]forking{2: {waiting: 1}, 3: {waiting: 1}}, 1)
	if sum := use[2].shared + use[3].shared; sum != 400 {
		t.Errorf("繞圈:%+v", use)
	}
}

// 很多閒置執行緒的程式同時 fork 很多短命小程式:閒著的執行緒不能讓它們少算。
func TestMergeSharedIdleThreads(t *testing.T) {
	const mb = 1 << 20
	use, all := map[int]usage{1: {shared: 6 * mb}}, map[int]stat{1: {}}
	for p := 2; p <= 31; p++ {
		use[p], all[p] = usage{shared: 50 * mb}, stat{ppid: 1}
	}
	mergeShared(use, all, nil, map[int]forking{1: {others: 30}}, 1)
	sum := uint64(0)
	for _, u := range use {
		sum += u.shared
	}
	if sum != 1506*mb {
		t.Fatalf("%d MiB", sum/mb)
	}
}
