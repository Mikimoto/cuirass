//go:build test && cuirass_internal_test && (linux || darwin)

package root_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Mikimoto/cuirass"
	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/repository"
	"github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	"github.com/Mikimoto/cuirass/internal/repository/sandbox"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// 沒有 CUIRASS_SANDBOX:SandboxMain 登記後返回;第二次呼叫的錯誤記下(New 時回)。
func TestSandboxMainChildDispatch(t *testing.T) {
	if _, ok := os.LookupEnv("CUIRASS_SANDBOX"); ok {
		t.Fatal("測試環境不該有 CUIRASS_SANDBOX")
	}
	sandbox.ResetForTest()
	t.Cleanup(func() {
		sandbox.ResetForTest()
		if err := sandbox.Register(rootTools()); err != nil {
			t.Error(err)
		}
	})
	cuirass.SandboxMain(rootTools())
	if !sandbox.Registered() || sandbox.Err() != nil {
		t.Fatal(sandbox.Registered(), sandbox.Err())
	}
	if _, ok := sandbox.Lookup("root_echo"); !ok {
		t.Fatal("root_echo 沒有登記")
	}
	cuirass.SandboxMain(nil)
	if err := sandbox.Err(); err == nil || err.Error() != "SandboxMain 只能呼叫一次" {
		t.Fatal(err)
	}
}

// 子 process 是這個測試 binary:TestMain → cuirass.SandboxMain → ChildMain 跑 rootTools 裡的工具,結果交回父 process。
func TestSandboxMainRunsChild(t *testing.T) {
	script := []stub.Step{{ToolCall: &stub.Call{Name: "root_echo", Args: map[string]any{"text": "嗨"}}}, {Text: "完"}}
	newClient := func(hosts []string, headers map[string]map[string]string, audit entity.AuditSink) entity.HTTPClient {
		return repository.NewHTTPClient(repository.HTTPClientOptions{Hosts: hosts, Headers: headers, Audit: audit})
	}
	a, err := usecase.NewAgent(usecase.AgentOptions{
		Providers: []usecase.LLMProvider{stub.New(stub.Options{Script: &script})},
		System:    func() string { return "s" }, Tools: rootToolsNamed("root_echo"),
	}, newClient, repository.NewFSReader, repository.NewFSWriter, sandbox.NewTestRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	var end *usecase.Event
	a.On(func(e usecase.Event) {
		if e.Type == "tool_end" {
			end = &e
		}
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if end == nil || end.IsError {
		t.Fatalf("工具結果:%+v", end)
	}
	d, _ := end.Details.(map[string]any)
	if d["echo"] != "嗨" {
		t.Fatalf("details = %v", end.Details)
	}
	if pid, _ := d["pid"].(float64); pid == 0 || int(pid) == os.Getpid() {
		t.Fatalf("工具應在子 process 跑:pid %v,測試 %d", d["pid"], os.Getpid())
	}
}

// reRegister 先清空登記表(反例自己登記或不登記),測試結束時清空並重新登記 rootTools(其他測試與子 process 用的那份)。
func reRegister(t *testing.T) {
	t.Helper()
	sandbox.ResetForTest()
	t.Cleanup(func() {
		sandbox.ResetForTest()
		if err := sandbox.Register(rootTools()); err != nil {
			t.Error(err)
		}
	})
}

// echoDef 是與 rootTools 的 root_echo 同名、同宣告的定義(執行內容不同也沒關係,子 process 用登記的那份)。
func echoDef() cuirass.ToolDef {
	return cuirass.ToolDef{
		Name: "root_echo", Description: "d", Effects: cuirass.EffectsNone,
		Parameters: cuirass.Schema{"type": "object", "additionalProperties": false},
		Execute: func(context.Context, map[string]any, cuirass.ToolCtx) (cuirass.ToolOutput, error) {
			return cuirass.ToolOutput{}, nil
		},
	}
}

func newWith(o cuirass.AgentOptions) error {
	if o.Providers == nil {
		o.Providers = []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{})}
	}
	if o.System == nil {
		o.System = func() string { return "s" }
	}
	a, err := cuirass.New(o)
	if err == nil {
		a.Dispose()
	}
	return err
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

// 沒呼叫過 SandboxMain:有工具時 New 回錯;登記檢查排在 usecase 既有檢查之後(consent 必填先回)。
func TestSandboxMainRequired(t *testing.T) {
	reRegister(t)
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef()}}), "有工具時要先在 main 開頭呼叫 cuirass.SandboxMain")
	fs := echoDef()
	fs.Effects = cuirass.EffectsFS
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{fs}}), "有 fs-write、fs、exec 工具或 policy.confirm 時,consent 必填")
}

// 工具名不在 SandboxMain 的集合:New 回錯;登記檢查排在建 runner(含 Policy.Exec 檢查)之前,登記過才檢查 Policy.Exec。
func TestSandboxMainUnregistered(t *testing.T) {
	other := echoDef()
	other.Name = "not_registered"
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef(), other}}), "工具 not_registered 沒有用 SandboxMain 登記")
	bad := cuirass.PolicyOptions{Exec: []string{"relative"}}
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{other}, Policy: bad}), "工具 not_registered 沒有用 SandboxMain 登記")
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef()}, Policy: bad}), `policy.exec: 必須是絕對路徑:"relative"`)
}

// 同名工具的 Effects、HostCalls、HTTPAuth 任一與 SandboxMain 那份不一致:New 回錯。
func TestSandboxMainMismatch(t *testing.T) {
	msg := "工具 root_echo 與 SandboxMain 登記的宣告不一致"
	eff := echoDef()
	eff.Effects = cuirass.EffectsNetwork
	t.Run("Effects", func(t *testing.T) { wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{eff}}), msg) })
	hc := echoDef()
	hc.HostCalls = []string{"h"}
	t.Run("HostCalls", func(t *testing.T) {
		wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{hc}, HostCalls: map[string]cuirass.HostCall{"h": {
			Parameters: cuirass.Schema{"type": "object", "additionalProperties": false},
			Run:        func(context.Context, cuirass.HostCallInfo, map[string]any) (any, error) { return nil, nil },
		}}}), msg)
	})
	auth := echoDef()
	auth.HTTPAuth = []string{"api.example.com"}
	t.Run("HTTPAuth", func(t *testing.T) {
		wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{auth}, Policy: cuirass.PolicyOptions{Hosts: []string{"api.example.com"}},
			HTTPHeaders: map[string]map[string]string{"api.example.com": {"X-Key": "k"}}}), msg)
	})
	// 同宣告(執行內容不同)可以建
	if err := newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef()}}); err != nil {
		t.Fatal(err)
	}
}

// SandboxMain 記下的錯誤(名稱重複、呼叫兩次)New 原樣回。
func TestSandboxMainDuplicate(t *testing.T) {
	reRegister(t)
	cuirass.SandboxMain([]cuirass.ToolDef{echoDef(), echoDef()})
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef()}}), "SandboxMain 的工具名重複:root_echo")
	sandbox.ResetForTest()
	cuirass.SandboxMain(rootTools())
	cuirass.SandboxMain(rootTools())
	wantErr(t, newWith(cuirass.AgentOptions{Tools: []cuirass.ToolDef{echoDef()}}), "SandboxMain 只能呼叫一次")
}

// Tools 為空:不檢查 SandboxMain、不建 runner(不合法的 Policy.Exec 也不回錯)。
func TestSandboxNoToolsSkipsChecks(t *testing.T) {
	reRegister(t)
	for _, tools := range [][]cuirass.ToolDef{nil, {}} {
		if err := newWith(cuirass.AgentOptions{Tools: tools, Policy: cuirass.PolicyOptions{Exec: []string{"relative"}}}); err != nil {
			t.Fatalf("Tools %v:%v", tools, err)
		}
	}
}

// 子 process 跑的是 SandboxMain 登記的那份(回 "sandbox"),不是 AgentOptions.Tools 那份(回 "options")。
func TestSandboxUsesRegisteredTool(t *testing.T) {
	script := []cuirass.StubStep{{ToolCall: &cuirass.StubCall{Name: "root_which", Args: map[string]any{}}}, {Text: "完"}}
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
		System:    func() string { return "s" }, Tools: []cuirass.ToolDef{rootWhich("options")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, m := range a.Messages() {
		if m.Role == "toolResult" {
			got += cuirass.TextOf(m)
		}
	}
	if !strings.Contains(got, `"sandbox"`) || strings.Contains(got, "options") {
		t.Fatalf("模型看到的工具結果 = %q", got)
	}
}

// 經 cuirass.New:none、network、fs、exec 各一個工具,在真的沙箱裡跑一輪,允許與拒絕照 Task 8/9 的規則。
func TestSandboxEndToEnd(t *testing.T) {
	readDir, writeDir, outDir := t.TempDir(), t.TempDir(), t.TempDir()
	in, outside := filepath.Join(readDir, "in.txt"), filepath.Join(outDir, "secret.txt")
	for _, f := range []string{in, outside} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 數連進來的次數:子 process 直接撥號被擋,連得到的只有父 process 代辦的 tc.HTTP(TLS 交握會失敗,但已經連上)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	tools := []string{"root_none", "root_net", "root_fs", "root_exec"}
	var script []cuirass.StubStep
	for _, n := range tools {
		args := map[string]any{"in": in, "out": filepath.Join(writeDir, n+".txt"), "outside": outside, "addr": ln.Addr().String()}
		script = append(script, cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: n, Args: args}})
	}
	script = append(script, cuirass.StubStep{Text: "完"})
	var mu sync.Mutex
	var events []cuirass.AuditEvent
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
		System:    func() string { return "s" },
		Tools:     rootToolsNamed(tools...),
		Policy: cuirass.PolicyOptions{Hosts: []string{"127.0.0.1"}, ReadDirs: []string{readDir}, WriteDirs: []string{writeDir},
			Exec: []string{"/bin/echo"}},
		Audit: auditFunc(func(e cuirass.AuditEvent) bool {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
			return true
		}),
		Consent: func(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
			return cuirass.ConsentAnswer{OK: true, By: "u1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	got := map[string]map[string]any{}
	a.On(func(e cuirass.Event) {
		if e.Type == cuirass.EventToolEnd {
			d, _ := e.Details.(map[string]any)
			got[e.Name] = d
		}
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	// 沙箱裡經父 process 代辦的動作也一樣:每筆都有執行編號、不重複的序號、輪次與 agent
	mu.Lock()
	seen := map[uint64]bool{}
	for _, e := range events {
		if e.Run != a.RunID() || e.Seq == 0 || seen[e.Seq] || e.Turn != 1 || e.Agent != "main" {
			t.Errorf("%+v", e)
		}
		seen[e.Seq] = true
	}
	mu.Unlock()
	ok, denied := "ok", "denied"
	// 每個工具每一項的預期:ok = 成功;denied = 回錯(錯誤字串各平台不同,只看有沒有錯);
	// reached = 經父 process 連到白名單主機(TLS 交握失敗所以有錯,但不是 blocked host)。
	// tc.HTTP 對所有工具都經父 process 代辦、照白名單(契約 tool-sandbox、tool-egress-allowlist),不分 Effects
	want := map[string]map[string]string{
		"root_none": {"read_in": denied, "write_out": denied, "write_in": denied, "read_outside": denied, "dial": denied,
			"http_allowed": "reached", "http_evil": "blocked host", "exec_listed": denied, "exec_unlisted": denied},
		"root_net": {"read_in": denied, "write_out": denied, "write_in": denied, "read_outside": denied, "dial": denied,
			"http_allowed": "reached", "http_evil": "blocked host", "exec_listed": denied, "exec_unlisted": denied},
		"root_fs": {"read_in": ok, "write_out": ok, "write_in": denied, "read_outside": denied, "dial": denied,
			"http_allowed": "reached", "http_evil": "blocked host", "exec_listed": denied, "exec_unlisted": denied},
		"root_exec": {"read_in": ok, "write_out": ok, "write_in": denied, "read_outside": denied, "dial": denied,
			"http_allowed": "reached", "http_evil": "blocked host", "exec_listed": "hi\n", "exec_unlisted": denied},
	}
	for _, n := range tools {
		d := got[n]
		if d == nil {
			t.Fatalf("%s 沒有正常結果(子 process 死掉不算擋住):%v", n, got)
		}
		if pid, _ := d["pid"].(float64); pid == 0 || int(pid) == os.Getpid() {
			t.Errorf("%s 應在子 process 跑:pid %v", n, d["pid"])
		}
		for k, w := range want[n] {
			v, _ := d[k].(string)
			switch {
			case w == denied && (v == "" || v == ok || v == "hi\n"):
				t.Errorf("%s %s 應被擋:%q", n, k, v)
			case w == "reached" && (v == "" || v == ok || v == "blocked host" || strings.Contains(v, "未宣告")):
				t.Errorf("%s %s 應經父 process 連到白名單主機:%q", n, k, v)
			case w != denied && w != "reached" && v != w:
				t.Errorf("%s %s = %q,want %q", n, k, v, w)
			}
		}
	}
	// 四個工具的 tc.HTTP 各連進來一次;直接撥號全部被擋,不會多算
	if n := accepted.Load(); n != int32(len(tools)) {
		t.Errorf("連進來 %d 次,應是每個工具的 tc.HTTP 各一次(%d)", n, len(tools))
	}
	for _, n := range []string{"root_fs", "root_exec"} {
		if b, err := os.ReadFile(filepath.Join(writeDir, n+".txt")); err != nil || string(b) != n {
			t.Errorf("%s 應寫進 WriteDirs:%q %v", n, b, err)
		}
	}
	for _, n := range []string{"root_none", "root_net"} {
		if _, err := os.Stat(filepath.Join(writeDir, n+".txt")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s 不該寫進 WriteDirs:%v", n, err)
		}
	}
	if es, _ := os.ReadDir(readDir); len(es) != 1 {
		t.Errorf("ReadDirs 不該被寫:%v", es)
	}
	mu.Lock()
	defer mu.Unlock()
	blocks := map[string]int{}
	for _, e := range events {
		if e.Kind == "egress_block" && e.Host == "evil.example" {
			blocks[e.Tool]++
		}
	}
	for _, n := range tools {
		if blocks[n] != 1 {
			t.Errorf("%s 的 egress_block 稽核應剛好一筆:%v", n, blocks)
		}
	}
	if len(blocks) != len(tools) {
		t.Errorf("egress_block 稽核的工具不對:%v", blocks)
	}
}

// 工具在沙箱裡改檔案權限(Linux 靠 seccomp、macOS 靠 profile 擋):
// none 工具把稽核檔 chmod 0 → 被擋,之後的稽核照樣寫得進去、不 warn;
// fs-write 工具把 WriteDirs 裡的唯讀檔 chmod 成 0644 再 tc.Write → chmod 被擋,寫入回 目標檔唯讀,內容不變。
func TestSandboxToolCannotChmod(t *testing.T) {
	auditDir, writeDir := t.TempDir(), t.TempDir()
	log, ro := filepath.Join(auditDir, "audit.log"), filepath.Join(writeDir, "ro.txt")
	if err := os.WriteFile(ro, []byte("原本"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o444); err != nil {
		t.Fatal(err)
	}
	script := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "root_chmod_none", Args: map[string]any{"path": log, "mode": 0.0}}},
		{ToolCall: &cuirass.StubCall{Name: "root_chmod_write", Args: map[string]any{"path": ro, "mode": float64(0o644), "content": "蓋掉"}}},
		{ToolCall: &cuirass.StubCall{Name: "root_echo", Args: map[string]any{"text": "x"}}},
		{Text: "完"},
	}
	var mu sync.Mutex
	var warns []string
	a, err := cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{cuirass.NewStubProvider(cuirass.StubOptions{Script: &script})},
		System:    func() string { return "s" },
		Tools:     rootToolsNamed("root_chmod_none", "root_chmod_write", "root_echo"),
		Policy:    cuirass.PolicyOptions{WriteDirs: []string{writeDir}},
		Audit: cuirass.NewFileAudit(auditDir, func(m string) {
			mu.Lock()
			defer mu.Unlock()
			warns = append(warns, m)
		}),
		Consent: func(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
			return cuirass.ConsentAnswer{OK: true, By: "u1"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	got := map[string]map[string]any{}
	a.On(func(e cuirass.Event) {
		if e.Type == cuirass.EventToolEnd {
			d, _ := e.Details.(map[string]any)
			got[e.Name] = d
		}
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	denied := func(v any) bool { s, _ := v.(string); return s != "" && s != "ok" }
	if d := got["root_chmod_none"]; !denied(d["chmod"]) {
		t.Errorf("none 工具改得了稽核檔的權限:%v", d)
	}
	if d := got["root_chmod_write"]; !denied(d["chmod"]) || d["write"] != "目標檔唯讀" {
		t.Errorf("fs-write 工具繞過了唯讀檢查:%v", d)
	}
	if b, _ := os.ReadFile(ro); string(b) != "原本" {
		t.Errorf("唯讀檔被蓋掉:%q", b)
	}
	for p, want := range map[string]os.FileMode{log: 0o600, ro: 0o444} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s 的權限被改了:%v %v", p, fi, err)
		}
	}
	b, _ := os.ReadFile(log)
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(string(b), `"kind":"tool"`); n != 3 || len(warns) != 0 {
		t.Errorf("稽核應記下三次工具呼叫、不 warn:%d 筆,warn %v", n, warns)
	}
}

// rootToolsNamed 照順序挑出 rootTools 裡的工具(AgentOptions.Tools 與 SandboxMain 用同一份定義)。
func rootToolsNamed(names ...string) []cuirass.ToolDef {
	var out []cuirass.ToolDef
	for _, n := range names {
		for _, d := range rootTools() {
			if d.Name == n {
				out = append(out, d)
			}
		}
	}
	return out
}

type auditFunc func(cuirass.AuditEvent) bool

func (f auditFunc) Write(e cuirass.AuditEvent) bool { return f(e) }
