//go:build test && cuirass_internal_test && (linux || darwin)

package root_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass"
)

var lifeNoArgs = cuirass.Schema{"type": "object", "additionalProperties": false}

func init() {
	extraTools = append(extraTools,
		// life_escape 把自己搬進父 process 的群組(macOS 擋不到 setpgid,Linux 回 EPERM),回報 pid 後卡住
		cuirass.ToolDef{
			Name: "life_escape", Description: "d", Effects: cuirass.EffectsNone, Parameters: lifeNoArgs, HostCalls: []string{"pid"},
			Execute: func(ctx context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				if pg, err := syscall.Getpgid(syscall.Getppid()); err == nil {
					_ = syscall.Setpgid(0, pg)
				}
				_, _ = tc.Host(ctx, "pid", map[string]any{"pid": syscall.Getpid()})
				time.Sleep(time.Hour)
				return cuirass.ToolOutput{Content: "x"}, nil
			},
		},
		// life_bg 開背景程式:馬上寫 now.txt,1 秒後寫 late.txt;工具 300ms 後就返回
		cuirass.ToolDef{
			Name: "life_bg", Description: "d", Effects: cuirass.EffectsExec, Parameters: lifeNoArgs,
			Execute: func(_ context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				now, late := filepath.Join(tc.WriteDirs[0], "now.txt"), filepath.Join(tc.WriteDirs[0], "late.txt")
				c := exec.Command("/bin/sh", "-c", "echo n > '"+now+"'; sleep 1; echo x > '"+late+"'")
				if err := c.Start(); err != nil {
					return cuirass.ToolOutput{}, err
				}
				time.Sleep(300 * time.Millisecond)
				return cuirass.ToolOutput{Content: "started"}, nil
			},
		},
		// life_host_block 呼叫會一直卡住的主機呼叫 "wait"
		cuirass.ToolDef{
			Name: "life_host_block", Description: "d", Effects: cuirass.EffectsNone, Parameters: lifeNoArgs, HostCalls: []string{"wait"},
			Execute: func(ctx context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				_, err := tc.Host(ctx, "wait", map[string]any{"pid": os.Getpid()})
				return cuirass.ToolOutput{Content: "x"}, err
			},
		},
	)
}

// pidHostCall 是收子 process pid 的主機呼叫:Run 把 pid 送進 ch 後返回。
func pidHostCall(ch chan<- int) map[string]cuirass.HostCall {
	return map[string]cuirass.HostCall{"pid": {
		Parameters: cuirass.Schema{
			"type": "object", "additionalProperties": false, "required": []any{"pid"},
			"properties": map[string]any{"pid": map[string]any{"type": "number"}},
		},
		Run: func(_ context.Context, _ cuirass.HostCallInfo, args map[string]any) (any, error) {
			ch <- int(args["pid"].(float64))
			return nil, nil
		},
	}}
}

// 工具把自己搬出子 process 的群組(macOS 上 setpgid 到父 process 的群組)後卡住:
// 工具逾時與 Abort 都要馬上返回,子 process 本身一定被殺掉(直接殺 pid,不只殺群組)。
func TestSandboxEscapedGroupStillKilled(t *testing.T) {
	for _, mode := range []string{"timeout", "abort"} {
		t.Run(mode, func(t *testing.T) {
			pids := make(chan int, 1)
			script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "life_escape", Args: map[string]any{}}}, {Text: "完"}}
			ms := 60000
			if mode == "timeout" {
				ms = 300
			}
			a, err := cuirass.New(cuirass.AgentOptions{
				Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
				System:    func() string { return "s" }, Tools: rootToolsNamed("life_escape"),
				Policy:    cuirass.PolicyOptions{Limits: cuirass.LimitsOptions{ToolTimeoutMs: &ms}},
				HostCalls: pidHostCall(pids),
			})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- a.Prompt(context.Background(), "一") }()
			var pid int
			select {
			case pid = <-pids:
			case <-time.After(10 * time.Second):
				t.Fatal("工具沒回報 pid")
			}
			// 測試失敗時不留下活一小時的 process,也讓卡住的 Prompt 放得開
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL); <-done; a.Dispose() })
			t0 := time.Now()
			if mode == "abort" {
				time.Sleep(100 * time.Millisecond)
				t0 = time.Now()
				a.Abort()
			}
			select {
			case err := <-done:
				done <- err // 給 Cleanup
				if d := time.Since(t0); d > 3*time.Second {
					t.Errorf("%s 後 %v 才返回", mode, d)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s 後 5 秒 Prompt 沒返回;子 process 還活著=%v", mode, syscall.Kill(pid, 0) == nil)
			}
			if syscall.Kill(pid, 0) == nil {
				t.Errorf("子 process %d 還活著", pid)
			}
		})
	}
}

// shExec 是跑 sh -c '… sleep …' 要列的檔:/bin/sh 與它實際 exec 的 shell(macOS 看 /private/var/select/sh)、sleep。
func shExec() []string {
	var out []string
	for _, p := range []string{"/bin/sh", "/bin/bash", "/bin/dash", "/bin/zsh", "/bin/sleep", "/usr/bin/sleep"} {
		if rp, err := filepath.EvalSymlinks(p); err == nil {
			if st, err := os.Stat(rp); err == nil && st.Mode().IsRegular() {
				out = append(out, p)
			}
		}
	}
	return out
}

// 工具留下的背景程式活不過這次呼叫:呼叫期間寫的 now.txt 在(證明它真的跑起來),呼叫結束後該寫的 late.txt 不在。
func TestSandboxBackgroundCannotWriteAfterCall(t *testing.T) {
	wd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "life_bg", Args: map[string]any{}}}, {Text: "完"}}
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
		System:    func() string { return "s" }, Tools: rootToolsNamed("life_bg"),
		Policy: cuirass.PolicyOptions{WriteDirs: []string{wd}, Exec: shExec()},
		Audit:  auditFunc(func(cuirass.AuditEvent) bool { return true }),
		Consent: func(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
			return cuirass.ConsentAnswer{OK: true, By: "u1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wd, "now.txt")); err != nil {
		t.Fatalf("背景程式沒跑起來(測試無效):%v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(wd, "late.txt")); err == nil {
		t.Error("背景程式在呼叫結束後寫進 WriteDirs")
	}
}

// 真沙箱:子 process 卡在主機呼叫時 Abort,Prompt 馬上返回(不等不理 ctx 的 Run)、子 process 已死,下一輪照常。
func TestSandboxAbortDuringHostCall(t *testing.T) {
	pids := make(chan int, 1)
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "life_host_block", Args: map[string]any{}}}, {Text: "不該到"}}
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
		System:    func() string { return "s" }, Tools: rootToolsNamed("life_host_block"),
		HostCalls: map[string]cuirass.HostCall{"wait": {
			Parameters: cuirass.Schema{"type": "object", "additionalProperties": false, "required": []any{"pid"},
				"properties": map[string]any{"pid": map[string]any{"type": "number"}}},
			Run: func(ctx context.Context, _ cuirass.HostCallInfo, args map[string]any) (any, error) {
				pids <- int(args["pid"].(float64))
				<-ctx.Done()
				time.Sleep(3 * time.Second) // 框架不該等
				return nil, nil
			}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	done := make(chan error, 1)
	go func() { done <- a.Prompt(context.Background(), "一") }()
	var pid int
	select {
	case pid = <-pids:
	case <-time.After(10 * time.Second):
		t.Fatal("主機呼叫沒被呼叫")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	t0 := time.Now()
	a.Abort()
	select {
	case <-done:
		if d := time.Since(t0); d > time.Second {
			t.Errorf("Abort 後 %v 才返回", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Abort 後 2 秒 Prompt 沒返回")
	}
	if syscall.Kill(pid, 0) == nil {
		t.Errorf("子 process %d 還活著", pid)
	}
	script = []cuirass.StubStep{{Text: "第二輪完"}}
	if err := a.Prompt(context.Background(), "二"); err != nil {
		t.Fatal(err)
	}
	if ms := a.Messages(); cuirass.TextOf(ms[len(ms)-1]) != "第二輪完" {
		t.Fatal(cuirass.TextOf(ms[len(ms)-1]))
	}
}
