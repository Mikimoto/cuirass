//go:build test && cuirass_internal_test

package sandbox

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// forkChain:8 條鏈,每個 process 開一個子代就結束,群組裡隨時有正在 fork 的程式。總數固定,4 秒後自己結束。
const forkChain = `my $end = time + 4; for (2..8) { last if fork() == 0 } while (time < $end) { exit if fork() } exit`

func init() {
	extraTools = append(extraTools, entity.ToolDef{Name: "forkchain", Effects: entity.EffectsExec,
		Execute: func(ctx context.Context, args map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			if err := exec.Command(perl, "-e", forkChain).Start(); err != nil {
				return entity.ToolOutput{}, err
			}
			time.Sleep(100 * time.Millisecond) // 讓鏈長起來
			if _, err := tc.Host(ctx, "pid", map[string]any{"pid": syscall.Getpgrp()}); err != nil {
				return entity.ToolOutput{}, err
			}
			switch args["end"] {
			case "error":
				return entity.ToolOutput{}, errors.New("壞了")
			case "ctx":
				time.Sleep(time.Minute)
			}
			return out("ok")
		}})
}

// 正在 fork 的程式,殺一次群組會漏掉。正常、錯誤、逾時或中止,Run 返回時群組裡都不能有活的。
func TestSandboxDarwinKillsForkChain(t *testing.T) {
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUIRASS_SANDBOX_TEST", "") // 真的上鎖
	for _, end := range []string{"ok", "error", "ctx"} {
		t.Run(end, func(t *testing.T) {
			a := &recAudit{}
			r, err := newRunnerWith(lk, []string{perl}, a)
			if err != nil {
				t.Fatal(err)
			}
			call := func() {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				tc, pidc := pidCtx()
				host := tc.Host
				tc.Host = func(c context.Context, name string, args map[string]any) (any, error) {
					v, err := host(c, name, args)
					if end == "ctx" {
						cancel()
					}
					return v, err
				}
				res := r.Run(ctx, usecase.ToolRun{MemoryMB: 4096, Processes: 256, Agent: "ag", Args: map[string]any{"end": end}, Ctx: tc,
					Def: entity.ToolDef{Name: "forkchain", Effects: entity.EffectsExec}})
				if res.Failed != (end != "ok") {
					t.Errorf("結果 = %+v", res)
					return
				}
				var pg int
				select {
				case pg = <-pidc:
				default: // 沒回報 pid 就失敗:不能在這裡等,會卡住
					t.Errorf("工具沒開始:%+v", res)
					return
				}
				time.Sleep(20 * time.Millisecond) // 漏掉的還在 fork:讓它長出來
				if ids, err := groupPids(pg); err != nil || slices.ContainsFunc(ids, func(p int) bool { return !pidDead(p) }) {
					t.Errorf("群組 %d 還有活的:%v %v", pg, ids, err)
				}
			}
			// 同時跑:機器忙的時候,列名單與查狀態之間才會被擠開
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					for range 3 {
						call()
					}
				})
			}
			wg.Wait()
			if len(a.kinds()) != 0 {
				t.Fatalf("稽核 = %v", a.kinds())
			}
		})
	}
}

// 名單含殭屍,分得出死活。
func TestGroupPids(t *testing.T) {
	c := exec.Command("/bin/sleep", "20")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	check := func(when string, ids int, dead bool) {
		t.Helper()
		if got, err := groupPids(pid); err != nil || len(got) != ids || pidDead(pid) != dead {
			t.Fatalf("%s:%v %v dead=%v", when, got, err, pidDead(pid))
		}
	}
	check("活的", 1, false)
	_ = c.Process.Kill()
	for i := 0; i < 200 && !pidDead(pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	check("殭屍", 1, true)
	_ = c.Wait()
	check("回收後", 0, true)
}

func TestGroupEmpty(t *testing.T) {
	for name, c := range map[string]struct {
		lists [][]int // nil = 列不出來
		alive int
		want  bool
	}{
		"沒有成員":        {[][]int{{}, {}}, 0, true},
		"全是殭屍":        {[][]int{{1, 2}, {1, 2}}, 0, true},
		"殭屍途中被回收":     {[][]int{{1, 2}, {1}}, 0, true},
		"有活的":         {[][]int{{1, 2}, {1, 2}}, 2, false},
		"列完才出現子代":     {[][]int{{1, 2}, {1, 3}}, 3, false},
		"子代在第二次列時也死了": {[][]int{{1, 2}, {1, 3}}, 0, false}, // 它可能又生了一個
		"第一次列不出來":     {[][]int{nil, {}}, 0, false},
		"第二次列不出來":     {[][]int{{1}, nil}, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			i := 0
			got := groupEmpty(func() ([]int, error) {
				l := c.lists[i]
				i++
				if l == nil {
					return nil, errors.New("x")
				}
				return l, nil
			}, func(p int) bool { return p != c.alive })
			if got != c.want {
				t.Fatalf("得到 %v", got)
			}
		})
	}
}
