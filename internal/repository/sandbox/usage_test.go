//go:build test && cuirass_internal_test && (linux || darwin)

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

const perl = "/usr/bin/perl"

// 每段腳本的 process 數固定,而且會自己結束:測試失敗時不會拖垮機器。
const (
	perlHold  = `my $x = "x"; $x x= %d << 20; sleep %d;`
	perlSplit = `for (1..6) { if (!fork()) { my $x = "x"; $x x= 100 << 20; sleep 15; exit } } sleep 15`
	perlMany  = `for (1..30) { if (!fork()) { sleep 15; exit } } sleep 15`
	// 200 MiB 由 6 個 process 共用而且都讀過:逐個加總約 1200
	perlShare = `my $x = "x"; $x x= 200 << 20; for (1..5) { if (!fork()) { my $s = 0; for (my $i = 0; $i < length $x; $i += 4096) { $s += ord substr($x, $i, 1) } sleep 2; exit } } 1 while wait() > 0`
	perlZombi = `for (1..30) { exit if !fork() } sleep 15`
)

var hogSink []byte

func hog(mb int) {
	hogSink = make([]byte, mb<<20)
	for i := 0; i < len(hogSink); i += 4096 {
		hogSink[i] = 1
	}
}

func init() {
	// limits:先回報自己的群組,再依參數吃記憶體(hog,MiB)、換群組(leave)、跑腳本(perl)
	extraTools = append(extraTools, entity.ToolDef{Name: "limits", Effects: entity.EffectsExec,
		Execute: func(ctx context.Context, args map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			if _, err := tc.Host(ctx, "pid", map[string]any{"pid": syscall.Getpgrp()}); err != nil {
				return entity.ToolOutput{}, err
			}
			if args["leave"] == true {
				pg, err := syscall.Getpgid(os.Getppid())
				if err == nil {
					err = syscall.Setpgid(0, pg)
				}
				if err != nil {
					return entity.ToolOutput{}, err
				}
			}
			if mb, ok := args["hog"].(float64); ok {
				hog(int(mb))
				time.Sleep(15 * time.Second)
			}
			if s, ok := args["perl"].(string); ok {
				if b, err := exec.Command(perl, "-e", s).CombinedOutput(); err != nil {
					return entity.ToolOutput{}, fmt.Errorf("%w:%s", err, b)
				}
			}
			return out("ok")
		}})
}

// groupGone 等群組清空(殭屍要等 init 回收)。
func groupGone(pg int) bool {
	for range 200 {
		if errors.Is(syscall.Kill(-pg, 0), syscall.ESRCH) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func runLimits(t *testing.T, r *runner, args map[string]any, mb, procs int) (usecase.RunResult, int) {
	t.Helper()
	tc, pidc := pidCtx()
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Args: args, Ctx: tc, MemoryMB: mb, Processes: procs,
		Def: entity.ToolDef{Name: "limits", Effects: entity.EffectsExec}})
	select {
	case pg := <-pidc:
		return res, pg
	default:
		t.Fatalf("工具沒開始:%+v", res)
		return res, 0
	}
}

// 真的上鎖:超過上限就停掉整個群組,原因正確,runner 自己不寫稽核;沒超過就照常。
func TestSandboxLimits(t *testing.T) {
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUIRASS_SANDBOX_TEST", "")
	for name, c := range map[string]struct {
		args      map[string]any
		mb, procs int
		want      string
	}{
		"工具自己吃記憶體":   {map[string]any{"hog": 1200.0}, 600, 64, usecase.LimitMemory},
		"拆給多個子程式":    {map[string]any{"perl": perlSplit}, 400, 64, usecase.LimitMemory},
		"太多 process": {map[string]any{"perl": perlMany}, 2048, 16, usecase.LimitProcesses},
		"殭屍也算":       {map[string]any{"perl": perlZombi}, 2048, 16, usecase.LimitProcesses},
		"共用的不重複算":    {map[string]any{"perl": perlShare}, 700, 64, ""},
		"沒超過":        {map[string]any{"perl": fmt.Sprintf(perlHold, 100, 1)}, 600, 16, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := &recAudit{}
			r, err := newRunnerWith(lk, []string{perl}, a)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			res, pg := runLimits(t, r, c.args, c.mb, c.procs)
			if res.Limit != c.want || res.Failed != (c.want != "") {
				t.Fatalf("結果 = %+v", res)
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("%v 才停掉", d)
			}
			if !groupGone(pg) {
				t.Errorf("群組 %d 還有活的", pg)
			}
			if k := a.kinds(); len(k) != 0 {
				t.Errorf("稽核 = %v", k)
			}
		})
	}
}

// 跑工具的子 process 換到別的群組,照樣量得到、停得掉(macOS 擋不到換群組;這裡不上鎖,兩個平台都測)。
func TestSandboxLimitsLeaderLeftGroup(t *testing.T) {
	r, _ := newTR(t, []string{perl})
	res, _ := runLimits(t, r.(*runner), map[string]any{"leave": true, "hog": 1200.0}, 600, 64)
	if res.Limit != usecase.LimitMemory {
		t.Fatalf("結果 = %+v", res)
	}
}

type meterFunc func() (int, uint64, error)

func (f meterFunc) sample(<-chan struct{}, uint64, int) (used, error) {
	n, mem, err := f()
	return used{procs: n, mem: mem}, err
}

// 結果先到,寬限期內才超過:結果不變,但不再等。
func TestSandboxLimitResultFirst(t *testing.T) {
	old := exitGrace
	exitGrace = 10 * time.Second
	defer func() { exitGrace = old }()
	ru, a := newTR(t, nil)
	r := ru.(*runner)
	var done atomic.Bool
	r.meter = func(int) meter {
		return meterFunc(func() (int, uint64, error) {
			if done.Load() {
				return 1 << 20, 0, nil
			}
			return 1, 0, nil
		})
	}
	start := time.Now()
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: "result_hang", Effects: entity.EffectsNone},
		Ctx: deniedCtx(), MemoryMB: 1, Processes: 1, Done: func() { done.Store(true) }})
	if res.Failed || res.Limit != "" || len(a.kinds()) != 0 {
		t.Fatalf("結果 = %+v,稽核 = %v", res, a.kinds())
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("%v 才返回:超過上限要馬上殺", d)
	}
}

// 結果與超過上限都已經在等的時候,一定用結果,而且不再等子 process 自己結束;
// 沒拿到結果(子 process 出錯)時算超過上限,不算 crash。
func TestFirstOf(t *testing.T) {
	for range 200 { // select 是隨機選的
		for _, bad := range []error{nil, errors.New("x")} {
			sess, over := make(chan outcome, 1), make(chan string, 1)
			sess <- outcome{err: bad}
			over <- usecase.LimitMemory
			if o, limit, wait := firstOf(sess, over, nil); wait || (limit == "") != (bad == nil) || limit == "" && o.err != nil {
				t.Fatalf("err=%v:%+v limit=%q wait=%v", bad, o, limit, wait)
			}
		}
	}
	sess := make(chan outcome, 1)
	sess <- outcome{}
	if _, limit, wait := firstOf(sess, nil, nil); limit != "" || !wait {
		t.Fatalf("只有結果:limit=%q wait=%v", limit, wait)
	}
}

// 超過上限時,正在代辦的請求要取消。
func TestSandboxLimitCancelsRequests(t *testing.T) {
	ru, _ := newTR(t, nil)
	r := ru.(*runner)
	var started atomic.Bool
	r.meter = func(int) meter {
		return meterFunc(func() (int, uint64, error) {
			if started.Load() {
				return 2, 0, nil
			}
			return 1, 0, nil
		})
	}
	tc, got := deniedCtx(), make(chan error, 1)
	tc.FS = func(ctx context.Context, _ string) (string, error) {
		started.Store(true)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		got <- ctx.Err()
		return "", ctx.Err()
	}
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: "cap_panic", Effects: entity.EffectsNone}, Ctx: tc, MemoryMB: 1, Processes: 1})
	if err := <-got; !errors.Is(err, context.Canceled) || res.Limit != usecase.LimitProcesses {
		t.Fatalf("代辦的 ctx = %v,結果 = %+v", err, res)
	}
}

// 一直量不到:停掉,不當成 crash。
func TestSandboxLimitsUnmeasurable(t *testing.T) {
	ru, a := newTR(t, []string{perl})
	r := ru.(*runner)
	r.meter = func(int) meter { return meterFunc(func() (int, uint64, error) { return 0, 0, errors.New("x") }) }
	tc, _ := pidCtx()
	res := r.Run(context.Background(), usecase.ToolRun{Agent: "ag", Def: entity.ToolDef{Name: "limits", Effects: entity.EffectsExec},
		Args: map[string]any{"hog": 1.0}, Ctx: tc, MemoryMB: 1, Processes: 1})
	if res.Limit != usecase.LimitUnmeasurable || !res.Failed || len(a.kinds()) != 0 {
		t.Fatalf("結果 = %+v,稽核 = %v", res, a.kinds())
	}
}

func TestWatch(t *testing.T) {
	type s struct {
		n   int
		mem uint64
		err bool
	}
	bad := s{err: true}
	for name, c := range map[string]struct {
		seq  []s // 用完就停止
		mb   int
		want string
	}{
		"剛好在上限":         {[]s{{4, 10 << 20, false}}, 10, ""},
		"記憶體多 1 byte":   {[]s{{4, 10<<20 + 1, false}}, 10, usecase.LimitMemory},
		"多 1 個 process": {[]s{{4, 0, false}, {5, 0, false}}, 10, usecase.LimitProcesses},
		"連續 5 次量不到":     {[]s{bad, bad, bad, bad, bad}, 10, usecase.LimitUnmeasurable},
		"中間量到就重算":       {[]s{bad, bad, bad, bad, {1, 0, false}, bad, bad, bad, bad}, 10, ""},
		"上限很大不溢位":       {[]s{{1, 1 << 50, false}}, 1<<53 - 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			stop, i := make(chan struct{}), 0
			got := watch(stop, meterFunc(func() (int, uint64, error) {
				x := c.seq[i]
				if i++; i == len(c.seq) {
					close(stop)
				}
				if x.err {
					return 0, 0, errors.New("x")
				}
				return x.n, x.mem, nil
			}), c.mb, 4)
			if got != c.want || i != len(c.seq) {
				t.Fatalf("得到 %q,量了 %d 次", got, i)
			}
		})
	}
}

func TestRest(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		0: watchRest, 2 * time.Millisecond: watchRest, 5 * time.Millisecond: 50 * time.Millisecond, time.Second: watchRestMax,
	} {
		if got := rest(took); got != want {
			t.Errorf("rest(%v) = %v", took, got)
		}
	}
}

// 量到的數字要合理;結束還沒回收(殭屍)不算錯。
func TestMeter(t *testing.T) {
	if err := canMeasure(); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(perl, "-e", `if (!fork()) { `+fmt.Sprintf(perlHold, 200, 15)+` exit } sleep 15`)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	defer func() { _ = syscall.Kill(-pid, syscall.SIGKILL); _ = c.Wait() }()
	for name, max := range map[string]uint64{"沒超過": 1 << 40, "超過": 1} {
		m := newMeter(pid)
		var log strings.Builder
		ok := false
		for i := 0; i < 200 && !ok; i++ {
			u, err := m.sample(nil, max, 2)
			n, mem := u.procs, u.mem
			fmt.Fprintln(&log, n, mem>>20, err)
			ok = err == nil && n == 2 && mem >= 200<<20 && mem < 260<<20
			time.Sleep(20 * time.Millisecond)
		}
		if !ok {
			t.Errorf("%s:量不到 200 MiB、2 個 process:%s", name, log.String())
		}
	}
	// process 數超過上限:馬上回,不量記憶體
	if u, err := newMeter(pid).sample(nil, 1, 1); err != nil || u.procs != 2 || u.mem != 0 {
		t.Errorf("process 超過上限:%+v %v", u, err)
	}
	_ = c.Process.Kill()
	m := newMeter(pid)
	for range 20 {
		if u, err := m.sample(nil, 1, 2); err != nil || u.procs < 1 {
			t.Fatalf("殭屍:%+v %v", u, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 量測只在子 process 回收之前;Run 返回後就不再量。
func TestSandboxSamplesBeforeReap(t *testing.T) {
	ru, _ := newTR(t, nil)
	r := ru.(*runner)
	var n, late atomic.Int32
	r.meter = func(pid int) meter {
		return meterFunc(func() (int, uint64, error) {
			n.Add(1)
			time.Sleep(30 * time.Millisecond) // 比工具久:結束時一定正在量
			if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				late.Add(1)
			}
			return 1, 0, nil
		})
	}
	for range 5 {
		if res, _, _ := runTool(context.Background(), r, "ok", entity.EffectsNone, deniedCtx()); res.Failed {
			t.Fatalf("%+v", res)
		}
	}
	after := n.Load()
	time.Sleep(100 * time.Millisecond)
	if late.Load() != 0 || n.Load() != after || after == 0 {
		t.Fatalf("回收後量了 %d 次,返回後又量了 %d 次", late.Load(), n.Load()-after)
	}
}

// 每個工作開一個短命 worker 讀共用資料的正常工具:加總遠超過上限、實際沒超過,不能被停。
func TestSandboxWorkerJobs(t *testing.T) {
	ru, _ := newTR(t, []string{perl})
	r := ru.(*runner)
	script := `my $x = "x"; $x x= 300 << 20; my ($n, $end) = (0, time + 4);
while (time < $end) {
	while ($n < 8) { if (!fork()) { my $s = 0; for (my $i = 0; $i < length $x; $i += 65536) { $s += ord substr($x, $i, 1) } select(undef, undef, undef, 0.03); exit } $n++ }
	wait(); $n--;
}
1 while wait() > 0`
	res, _ := runLimits(t, r, map[string]any{"perl": script}, 600, 64)
	if res.Limit != "" || res.Failed {
		t.Fatalf("%+v", res)
	}
}

// 上一代邊改資料邊開只讀的長命 worker:真的約 250 MiB,不能重複算。
func TestSandboxStaggeredWorkers(t *testing.T) {
	ru, _ := newTR(t, []string{perl})
	script := `my $x = "x"; $x x= 200 << 20;
for my $k (1..20) {
	if (!fork()) { my $s = 0; for (my $i = 0; $i < length $x; $i += 4096) { $s += ord substr($x, $i, 1) } sleep 3; exit }
	select(undef, undef, undef, 0.1);
	for my $j (0..99) { substr($x, $j * (2 << 20) + $k * 16384, 1) = "y" }
}
1 while wait() > 0`
	if res, _ := runLimits(t, ru.(*runner), map[string]any{"perl": script}, 700, 64); res.Limit != "" || res.Failed {
		t.Fatalf("%+v", res)
	}
}

// 平行跑很多短命小程式,每個都不大、加起來遠超過上限:每次量都是新的一批,也要停得掉。
func TestSandboxManySmallPrograms(t *testing.T) {
	ru, _ := newTR(t, []string{perl})
	for name, child := range map[string]string{
		"execve": `exec $^X, "-e", 'my $x = "x"; $x x= 50 << 20; select(undef, undef, undef, 0.03)'`,
		"只 fork": `my $x = "x"; $x x= 50 << 20; select(undef, undef, undef, 0.03); exit`,
	} {
		t.Run(name, func(t *testing.T) {
			script := `my ($n, $end) = (0, time + 8); while (time < $end) { while ($n < 30) { if (!fork()) { ` + child + ` } $n++ } wait(); $n-- } 1 while wait() > 0`
			start := time.Now()
			res, _ := runLimits(t, ru.(*runner), map[string]any{"perl": script}, 400, 128)
			if res.Limit != usecase.LimitMemory || time.Since(start) > 5*time.Second {
				t.Fatalf("%v 後:%+v", time.Since(start), res)
			}
		})
	}
}

// 每個 worker 在同一個位址載入自己的資料,再各開一個子程式:真的約 1200 MiB,不能當成大家共用一份。
func TestSandboxWorkersWithOwnData(t *testing.T) {
	ru, _ := newTR(t, []string{perl})
	script := `for (1..6) { if (!fork()) { my $x = "x"; $x x= 200 << 20; my $s = 0;
	fork(); for (my $i = 0; $i < length $x; $i += 4096) { $s += ord substr($x, $i, 1) } sleep 8; exit } }
1 while wait() > 0`
	if res, _ := runLimits(t, ru.(*runner), map[string]any{"perl": script}, 700, 64); res.Limit != usecase.LimitMemory {
		t.Fatalf("%+v", res)
	}
}
