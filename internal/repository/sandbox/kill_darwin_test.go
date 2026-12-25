//go:build test && cuirass_internal_test

package sandbox

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

const perl = "/usr/bin/perl"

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
			for range 4 {
				ctx, cancel := context.WithCancel(context.Background())
				tc, pidc := pidCtx()
				host := tc.Host
				tc.Host = func(c context.Context, name string, args map[string]any) (any, error) {
					v, err := host(c, name, args)
					if end == "ctx" {
						cancel()
					}
					return v, err
				}
				res := r.Run(ctx, usecase.ToolRun{Agent: "ag", Args: map[string]any{"end": end}, Ctx: tc,
					Def: entity.ToolDef{Name: "forkchain", Effects: entity.EffectsExec}})
				cancel()
				if res.Failed != (end != "ok") {
					t.Fatalf("結果 = %+v", res)
				}
				pg := <-pidc
				if ids, alive, err := groupScan(pg); err != nil || alive {
					t.Fatalf("群組 %d 還有活的:%v %v", pg, ids, err)
				}
			}
			if len(a.kinds()) != 0 {
				t.Fatalf("稽核 = %v", a.kinds())
			}
		})
	}
}

// groupScan 看得到活的與殭屍,分得出來。
func TestGroupScan(t *testing.T) {
	c := exec.Command("/bin/sleep", "20")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	if ids, alive, err := groupScan(pid); err != nil || !alive || len(ids) != 1 || ids[0] != pid {
		t.Fatalf("活的:%v %v %v", ids, alive, err)
	}
	_ = c.Process.Kill()
	time.Sleep(200 * time.Millisecond)
	if ids, alive, err := groupScan(pid); err != nil || alive || len(ids) != 1 {
		t.Fatalf("殭屍:%v %v %v", ids, alive, err)
	}
	_ = c.Wait()
	if ids, alive, err := groupScan(pid); err != nil || alive || len(ids) != 0 {
		t.Fatalf("回收後:%v %v %v", ids, alive, err)
	}
}

func TestKillLoop(t *testing.T) {
	type scan struct {
		ids   []int
		alive bool
		err   error
	}
	for name, c := range map[string]struct {
		scans []scan // 用完就重複最後一個
		kills int
		ok    bool
	}{
		"一次就清空":        {[]scan{{ids: []int{1}}}, 2, true},
		"還有活的就再殺":      {[]scan{{ids: []int{1, 2}, alive: true}, {ids: []int{1, 2}}}, 2, true},
		"檢查途中又生出新的":    {[]scan{{ids: []int{1, 2}}, {ids: []int{1, 3}}, {ids: []int{1}}}, 3, true},
		"一直有活的,次數用完":   {[]scan{{ids: []int{1}, alive: true}}, killRounds, false},
		"列不出來,不能當成清空了": {[]scan{{err: errors.New("x")}}, killRounds, false},
	} {
		t.Run(name, func(t *testing.T) {
			kills, i := 0, 0
			ok := killLoop(func() { kills++ }, func() ([]int, bool, error) {
				s := c.scans[min(i, len(c.scans)-1)]
				i++
				return s.ids, s.alive, s.err
			})
			if ok != c.ok || kills != c.kills {
				t.Fatalf("ok=%v kills=%d,應為 %v %d", ok, kills, c.ok, c.kills)
			}
		})
	}
}
