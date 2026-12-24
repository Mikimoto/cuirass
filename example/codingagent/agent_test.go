//go:build test

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass"
)

// TestMain 照 main 的做法先用 SandboxMain 登記工具:沙箱的子 process 也是這個測試 binary。
func TestMain(m *testing.M) {
	cuirass.SandboxMain(Tools())
	os.Exit(m.Run())
}

type memAudit struct {
	mu     sync.Mutex
	events []cuirass.AuditEvent
}

func (m *memAudit) Write(e cuirass.AuditEvent) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
	return true
}

func yes(context.Context, cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
	return cuirass.ConsentAnswer{OK: true, By: "u1"}, nil
}

// workspace 建放了範例檔的暫存工作區,回真實路徑。
func workspace(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := SeedWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// play 用 stub 劇本跑一輪,回傳收到的事件。
func play(t *testing.T, dir string, steps ...cuirass.StubStep) []cuirass.Event {
	t.Helper()
	p := cuirass.NewStubProvider(cuirass.StubOptions{Script: &steps})
	a, err := NewAgent(p, dir, &memAudit{}, yes)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Dispose()
	var evs []cuirass.Event
	a.On(func(e cuirass.Event) { evs = append(evs, e) })
	if err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	return evs
}

func find(evs []cuirass.Event, typ string) *cuirass.Event {
	for i := range evs {
		if evs[i].Type == typ {
			return &evs[i]
		}
	}
	return nil
}

func call(name string, args map[string]any) cuirass.StubStep {
	return cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: name, Args: args}}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDemoScriptFixesBug(t *testing.T) {
	dir := workspace(t)
	evs := play(t, dir, *demoScript()...)
	if c := readFile(t, filepath.Join(dir, "add.go")); c != fixedAdd {
		t.Fatalf("add.go 沒被修好:%q", c)
	}
	if find(evs, cuirass.EventToolBlocked) != nil {
		t.Fatal("劇本不該有工具被擋")
	}
}

func TestMissingPathIsErrorResult(t *testing.T) {
	evs := play(t, workspace(t), call("read_file", map[string]any{"path": "nope.go"}), cuirass.StubStep{Text: "找不到"})
	e := find(evs, cuirass.EventToolEnd)
	if e == nil || !e.IsError {
		t.Fatalf("應該得到錯誤的工具結果:%+v", e)
	}
}

func TestExtraArgRejectedBySchema(t *testing.T) {
	dir := workspace(t)
	evs := play(t, dir, call("write_file", map[string]any{"path": "x.go", "content": "x", "mode": "0777"}), cuirass.StubStep{Text: "done"})
	// schema 不符在最前面就被拒:不發 tool_start,工具根本沒跑(模型只收到一則「參數不符 schema」的錯誤結果)。
	if find(evs, cuirass.EventToolStart) != nil {
		t.Fatal("多餘參數應被封閉 schema 擋下,工具不該開始")
	}
	if _, err := os.Stat(filepath.Join(dir, "x.go")); !os.IsNotExist(err) {
		t.Fatalf("工具不該被執行:%v", err)
	}
}

// validPath 只收工作區內的相對路徑;寫入超過上限(以 bytes 計)回錯誤結果。
func TestPathRules(t *testing.T) {
	for _, p := range []string{"", "..", "../etc/passwd", "a/../../b", "/abs", strings.Repeat("a", maxPathLen+1)} {
		if validPath(p) == nil {
			t.Errorf("路徑 %q 應被拒絕", p)
		}
	}
	for _, p := range []string{"add.go", "sub/x.go", "a/../b"} {
		if err := validPath(p); err != nil {
			t.Errorf("路徑 %q 應可用:%v", p, err)
		}
	}
	dir := workspace(t)
	big := strings.Repeat("字", maxFileSize/3+1) // 字數在 schema 上限內,bytes 超過
	evs := play(t, dir, call("write_file", map[string]any{"path": "big", "content": big}), cuirass.StubStep{Text: "x"})
	if e := find(evs, cuirass.EventToolEnd); e == nil || !e.IsError {
		t.Fatalf("超大內容應回錯誤結果:%+v", e)
	}
	if _, err := os.Stat(filepath.Join(dir, "big")); !os.IsNotExist(err) {
		t.Fatalf("超大內容不該寫出:%v", err)
	}
}

func TestSearchToolRejectsEmpty(t *testing.T) {
	evs := play(t, workspace(t), call("search", map[string]any{"query": ""}), cuirass.StubStep{Text: "x"})
	if e := find(evs, cuirass.EventToolEnd); e == nil || !e.IsError {
		t.Fatalf("空 query 應回錯誤結果:%+v", e)
	}
}

// 工具在沙箱裡讀寫真的檔案:離線劇本跑完,工作區的 add.go 是修好的版本;
// 模型想碰工作區外(../、絕對路徑)一律回錯誤結果,工作區外的檔沒被碰、也沒多出檔案。
func TestCodingAgentRealFiles(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, sentinel := filepath.Join(parent, "ws"), filepath.Join(parent, "outside.txt")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SeedWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("原本"), 0o600); err != nil {
		t.Fatal(err)
	}
	hostile := []cuirass.StubStep{
		call("write_file", map[string]any{"path": "../outside.txt", "content": "改掉"}),
		call("write_file", map[string]any{"path": sentinel, "content": "改掉"}),
		call("write_file", map[string]any{"path": "../new.txt", "content": "x"}),
		call("read_file", map[string]any{"path": "../outside.txt"}),
	}
	evs := play(t, dir, append(hostile, *demoScript()...)...)
	n := 0
	for _, e := range evs {
		if e.Type == cuirass.EventToolEnd && n < len(hostile) {
			if !e.IsError {
				t.Errorf("第 %d 個越界呼叫應回錯誤結果:%+v", n+1, e)
			}
			n++
		}
	}
	if n != len(hostile) {
		t.Fatalf("越界呼叫只結束了 %d 個", n)
	}
	if c := readFile(t, filepath.Join(dir, "add.go")); c != fixedAdd {
		t.Fatalf("add.go 沒被修好:%q", c)
	}
	if c := readFile(t, sentinel); c != "原本" {
		t.Fatalf("工作區外的檔被改了:%q", c)
	}
	names := func(d string) []string {
		es, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range es {
			out = append(out, e.Name())
		}
		return out
	}
	if got := names(parent); !slices.Equal(got, []string{"outside.txt", "ws"}) {
		t.Fatalf("工作區外多了檔:%v", got)
	}
	if got := names(dir); !slices.Equal(got, []string{"add.go", "main.go"}) {
		t.Fatalf("工作區的檔:%v", got)
	}
}

// 終端機同意:只有 y(不分大小寫)放行;每次都印出工具與路徑。離線示範自動同意也印出。
func TestConsentPrompts(t *testing.T) {
	var out strings.Builder
	ask := askConsent(strings.NewReader("y\nN\n\nY\n"), &out, "u1")
	req := cuirass.ConsentRequest{Tool: "write_file", Effects: cuirass.EffectsFS, Args: map[string]any{"path": "add.go"}}
	var got []cuirass.ConsentAnswer
	for range 5 { // 第 5 次讀到 EOF:拒絕,沒有人回答
		ans, err := ask(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ans)
	}
	if !slices.Equal(got, []cuirass.ConsentAnswer{{OK: true, By: "u1"}, {By: "u1"}, {By: "u1"}, {OK: true, By: "u1"}, {}}) {
		t.Fatalf("同意結果 %+v", got)
	}
	if strings.Count(out.String(), "write_file") != 5 || !strings.Contains(out.String(), "add.go") {
		t.Fatalf("提示 %q", out.String())
	}
	out.Reset()
	if ans, err := autoConsent(&out)(context.Background(), req); !ans.OK || ans.By == "" || err != nil || !strings.Contains(out.String(), "write_file") {
		t.Fatalf("自動同意 %+v %v %q", ans, err, out.String())
	}
}

// path 由模型決定:控制字元(ESC、CR)與 bidi 字元原樣印出會改寫同意提示,要跳脫後才印。
func TestConsentPromptEscapesPath(t *testing.T) {
	req := cuirass.ConsentRequest{Tool: "write_file", Effects: cuirass.EffectsFS, Args: map[string]any{"path": "a\r\x1b[2K\u202eb.go"}}
	var out strings.Builder
	if _, err := askConsent(strings.NewReader("n\n"), &out, "u1")(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := autoConsent(&out)(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.ContainsAny(s, "\r\x1b\u202e") || strings.Count(s, `"a\r\x1b[2K\u202eb.go"`) != 2 {
		t.Fatalf("%q", s)
	}
}

// 同意請求逾時就照 ctx 返回,不佔住輸入;給被取消提示的那行答案不算下一個請求的同意,要重新回答。
func TestConsentHonorsCtx(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	out := &promptSignal{shown: make(chan struct{})}
	ask := askConsent(pr, out, "u1")
	req := cuirass.ConsentRequest{Tool: "write_file", Effects: cuirass.EffectsFS, Args: map[string]any{"path": "add.go"}}

	// 等第一次提示真的印出來才取消:取消得太早,請求在印提示前就返回,不會欠下一行答案
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	var ans cuirass.ConsentAnswer
	var err error
	go func() { ans, err = ask(ctx, req); close(done) }()
	select {
	case <-out.shown:
	case <-time.After(2 * time.Second):
		t.Fatal("沒印出提示")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消後還卡在讀輸入")
	}
	if ans.OK || err == nil {
		t.Fatalf("取消的請求 %+v %v", ans, err)
	}

	// 給被取消那次的 y 在第二次提示出現後才按 Enter:不能當成第二次的同意,要重新問
	go func() { _, _ = pw.Write([]byte("y\n")); _, _ = pw.Write([]byte("n\n")) }()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if ans, err := ask(ctx2, req); ans.OK || err != nil {
		t.Fatalf("第二次請求拿了上一次的答案 %+v %v", ans, err)
	}
	go func() { _, _ = pw.Write([]byte("y\n")) }()
	ctx3, cancel3 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel3()
	if ans, err := ask(ctx3, req); !ans.OK || err != nil {
		t.Fatalf("第三次請求 %+v %v", ans, err)
	}
}

func ExampleNewAgent() {
	dir, err := os.MkdirTemp("", "codingagent-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		panic(err)
	}
	if err := SeedWorkspace(dir); err != nil {
		panic(err)
	}
	steps := []cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "search", Args: map[string]any{"query": "BUG"}}},
		{Text: "bug 在 add.go 第 5 行"},
	}
	p := cuirass.NewStubProvider(cuirass.StubOptions{Script: &steps})
	a, err := NewAgent(p, dir, &memAudit{}, yes)
	if err != nil {
		panic(err)
	}
	defer a.Dispose()
	a.On(func(e cuirass.Event) {
		if e.Type == cuirass.EventMessage && e.Final {
			fmt.Println(cuirass.TextOf(*e.Message))
		}
	})
	if err := a.Prompt(context.Background(), "bug 在哪?"); err != nil {
		panic(err)
	}
	// Output:
	// bug 在 add.go 第 5 行
}

// 離線示範(沒有 API key)整段跑得通。
func TestRunOffline(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	if err := run(); err != nil {
		t.Fatal(err)
	}
}

// 工具直接呼叫(不經 agent)的錯誤路徑:沒有工作區、工作區不存在、寫進不存在的子資料夾,都回錯誤結果。
func TestToolErrors(t *testing.T) {
	tools := map[string]cuirass.ToolDef{}
	for _, d := range Tools() {
		tools[d.Name] = d
	}
	args := map[string]map[string]any{
		"list_files": {}, "read_file": {"path": "add.go"}, "write_file": {"path": "add.go", "content": "x"}, "search": {"query": "x"},
	}
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []cuirass.ToolCtx{{}, {WriteDirs: []string{missing}}} {
		for name, a := range args {
			out, err := tools[name].Execute(context.Background(), a, tc)
			if err != nil || !out.IsError {
				t.Errorf("%s WriteDirs=%v 應回錯誤結果:%+v %v", name, tc.WriteDirs, out, err)
			}
		}
	}
	out, err := tools["write_file"].Execute(context.Background(), map[string]any{"path": "sub/x.go", "content": "x"},
		cuirass.ToolCtx{WriteDirs: []string{workspace(t)}})
	if err != nil || !out.IsError {
		t.Errorf("寫進不存在的子資料夾應回錯誤結果:%+v %v", out, err)
	}
	if SeedWorkspace(missing) == nil {
		t.Error("工作區不存在時 SeedWorkspace 應回錯")
	}
}

// 有 ANTHROPIC_API_KEY 時用真的 Claude(建立時不連線)。
func TestProviderWithKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	p, offline, err := provider()
	if err != nil || offline || p.Name() != "claude" {
		t.Fatalf("%v %v %v", p, offline, err)
	}
}

// 工作區內的符號連結指到外面:IsLocal 只看字面擋不住,由沙箱擋下(WriteDirs 只有工作區)。
// 經連結讀、寫、在指到上層的連結底下建檔都回錯誤結果,工作區外的檔沒被碰、也沒多出檔案。
func TestCodingAgentSymlinkEscape(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, sentinel := filepath.Join(parent, "ws"), filepath.Join(parent, "outside.txt")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SeedWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("原本"), 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"link": "../outside.txt", "plink": ".."} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	evs := play(t, dir,
		call("read_file", map[string]any{"path": "link"}),
		call("write_file", map[string]any{"path": "link", "content": "改掉"}),
		call("write_file", map[string]any{"path": "plink/new.txt", "content": "x"}),
		cuirass.StubStep{Text: "完"})
	n := 0
	for _, e := range evs {
		if e.Type == cuirass.EventToolEnd {
			n++
			if !e.IsError {
				t.Errorf("經符號連結越界應回錯誤結果:%+v", e)
			}
		}
	}
	if n != 3 {
		t.Fatalf("工具結束了 %d 次,應是 3 次", n)
	}
	if c := readFile(t, sentinel); c != "原本" {
		t.Fatalf("工作區外的檔被改了:%q", c)
	}
	es, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range es {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, []string{"outside.txt", "ws"}) {
		t.Fatalf("工作區外多了檔:%v", got)
	}
}

// promptSignal 第一次被寫入時關掉 shown;寫入內容丟掉。
type promptSignal struct {
	once  sync.Once
	shown chan struct{}
}

func (p *promptSignal) Write(b []byte) (int, error) {
	p.once.Do(func() { close(p.shown) })
	return len(b), nil
}
