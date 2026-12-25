//go:build test && cuirass_internal_test && (linux || darwin)

package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// extraTools:各平台測試檔在 init 加的工具。
var extraTools []entity.ToolDef

// 測試 binary 自己當子 process:TestMain 看到標記就登記工具、進 ChildMain(不返回)。
func TestMain(m *testing.M) {
	if os.Getenv("CUIRASS_SANDBOX") != "" {
		_ = Register(append(childTools(), extraTools...))
		ChildMain()
	}
	os.Exit(m.Run())
}

func out(c any) (entity.ToolOutput, error) { return entity.ToolOutput{Content: c}, nil }

func frame(b string) []byte { return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...) }

// rawFD4 直接往 fd 4 寫,模擬壞掉的子 process。
func rawFD4(b []byte) { _, _ = os.NewFile(4, "fd4").Write(b) }

type badJSON struct{}

func (badJSON) MarshalJSON() ([]byte, error) { return nil, errors.New("壞") }

func childTools() []entity.ToolDef {
	tool := func(name string, f func(ctx context.Context, args map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error)) entity.ToolDef {
		return entity.ToolDef{Name: name, Effects: entity.EffectsNone, Execute: f}
	}
	return []entity.ToolDef{
		tool("ok", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: map[string]any{"ok": true, "s": "<&> ", "args": args}, Details: map[string]int{"n": 1}}, nil
		}),
		tool("is_error", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{Content: "壞了", Details: "d", IsError: true}, nil
		}),
		tool("fail", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return entity.ToolOutput{}, errors.New("boom")
		}),
		tool("unserializable", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return out(badJSON{})
		}),
		tool("panic", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			panic("工具爆了")
		}),
		tool("exit", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			os.Exit(0)
			return out(nil)
		}),
		tool("garbage", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(append(binary.BigEndian.AppendUint32(nil, 8), "not json"...))
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("oversize", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(binary.BigEndian.AppendUint32(nil, maxMsg+1))
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("bad_type", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(frame(`{"type":"run","id":1,"body":{}}`)) // 子 process 只能送 http/fs/write/host/result
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("no_content", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(frame(`{"type":"result","id":0,"body":{"isError":true}}`))
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("result_hang", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(frame(`{"type":"result","id":0,"body":{"content":"\"x\""}}`)) // 送出結果後不結束
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("bad_body", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			rawFD4(frame(`{"type":"fs","id":1,"body":{"path":7}}`))
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("cap_panic", func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			_, err := tc.FS(ctx, "/x")
			return out(fmt.Sprint(err))
		}),
		tool("big", func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			s, ferr := tc.FS(ctx, "/big")
			werr := tc.Write(ctx, "/w", strings.Repeat("x", maxMsg))
			s2, ferr2 := tc.FS(ctx, "/small") // 兩次超過上限之後通訊照常
			return out(map[string]any{"fsLen": len(s), "fsErr": fmt.Sprint(ferr), "writeErr": fmt.Sprint(werr), "fs2": s2, "fs2Err": fmt.Sprint(ferr2)})
		}),
		tool("stdout", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			line := bytes.Repeat([]byte("x"), 1<<20)
			for range 10 {
				_, _ = os.Stdout.Write(line)
			}
			return out("done")
		}),
		tool("leftover", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			c := exec.Command("/bin/sh", "-c", "sleep 30")
			if err := c.Start(); err != nil {
				return entity.ToolOutput{}, err
			}
			return out(c.Process.Pid)
		}),
		tool("block", func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			if _, err := tc.Host(ctx, "pid", map[string]any{"pid": os.Getpid()}); err != nil {
				return entity.ToolOutput{}, err
			}
			time.Sleep(time.Hour)
			return out(nil)
		}),
		tool("caps", func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			r, herr := tc.HTTP(ctx, "https://x.test/a", entity.HTTPOptions{Method: "POST", Headers: map[string]string{"K": "v"}, Body: "b\xff\x00<"})
			s, ferr := tc.FS(ctx, "/r/f.txt")
			werr := tc.Write(ctx, "/w/g.txt", "寫入\x01")
			werr2 := tc.Write(ctx, "/w/denied", "x")
			v, hErr := tc.Host(ctx, "add", map[string]any{"a": 1, "b": "<x>"})
			_, hErr2 := tc.Host(ctx, "empty_err", nil)
			return out(map[string]any{
				"status": r.Status, "hdr": r.Headers["X"], "body": []byte(r.Body), "httpErr": fmt.Sprint(herr),
				"fs": s, "fsErr": fmt.Sprint(ferr), "writeErr": fmt.Sprint(werr), "writeErr2": fmt.Sprint(werr2),
				"host": v, "hostType": fmt.Sprintf("%T", v), "hostErr": fmt.Sprint(hErr), "hostErr2": hErr2 != nil,
				"readDirs": tc.ReadDirs, "writeDirs": tc.WriteDirs,
			})
		}),
		tool("env", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			wd, _ := os.Getwd()
			return out(map[string]any{"env": os.Environ(), "wd": wd})
		}),
		// 下面給各平台的上鎖測試:被擋時把錯誤放進結果,不讓子 process 死掉,測試才分得出「擋住」與「沒跑」
		tool("read", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			b, err := os.ReadFile(args["path"].(string))
			return out(map[string]any{"data": string(b), "err": errStr(err)})
		}),
		tool("write", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			err := os.WriteFile(args["path"].(string), []byte("寫入"), 0o600)
			return out(map[string]any{"err": errStr(err)})
		}),
		tool("link", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			err := os.Link(args["from"].(string), args["to"].(string))
			return out(map[string]any{"err": errStr(err)})
		}),
		tool("run", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			var argv []string
			for _, a := range args["argv"].([]any) {
				argv = append(argv, a.(string))
			}
			b, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
			return out(map[string]any{"out": string(b), "err": errStr(err)})
		}),
		// 在工作目錄(沒有 WriteDirs 時是暫存目錄)寫檔再讀回、列目錄
		tool("tmprw", func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			err := os.WriteFile("t.txt", []byte("暫存"), 0o600)
			var b []byte
			if err == nil {
				b, err = os.ReadFile("t.txt")
			}
			if err == nil {
				_, err = os.ReadDir(".")
			}
			return out(map[string]any{"data": string(b), "err": errStr(err)})
		}),
		// 在工作目錄(暫存目錄)建子目錄、放一個檔,再把子目錄 chmod 000:父 process 要照樣刪得掉暫存目錄
		// 有 out 參數時在 d 裡另放一個指向 out 的符號連結 l(第一次 RemoveAll 碰不到,清理會走到它):清理不能改到 out 的權限
		tool("lockdir", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			wd, _ := os.Getwd()
			err := os.Mkdir("d", 0o700)
			if err == nil {
				err = os.WriteFile("d/f", []byte("x"), 0o600)
			}
			if o, ok := args["out"].(string); ok && err == nil {
				err = os.Symlink(o, "d/l")
			}
			if err == nil {
				err = os.Chmod("d", 0)
			}
			return out(map[string]any{"wd": wd, "err": errStr(err)})
		}),
		// 把 src 換成指向 to 的符號連結
		tool("swap", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			src := args["src"].(string)
			err := os.RemoveAll(src)
			if err == nil {
				err = os.Symlink(args["to"].(string), src)
			}
			return out(map[string]any{"err": errStr(err)})
		}),
		tool("unix", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			c, err := net.DialTimeout("unix", args["path"].(string), 2*time.Second)
			if err == nil {
				c.Close()
			}
			return out(map[string]any{"err": errStr(err)})
		}),
		tool("net", func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			c, err := net.DialTimeout("tcp", args["addr"].(string), 2*time.Second)
			if err == nil {
				c.Close()
			}
			u, uerr := net.Dial("udp", args["udp"].(string))
			if uerr == nil {
				_, uerr = u.Write([]byte("x"))
				u.Close()
			}
			// 沒 connect 的 UDP socket 直接 sendto:socket() 開得起來的平台(macOS)要靠送出時擋
			ua, _ := net.ResolveUDPAddr("udp", args["udp"].(string))
			ufd, serr2 := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
			if serr2 == nil {
				serr2 = syscall.Sendto(ufd, []byte("x"), 0, &syscall.SockaddrInet4{Port: ua.Port, Addr: [4]byte(ua.IP.To4())})
				syscall.Close(ufd)
			}
			l, lerr := net.Listen("tcp", "127.0.0.1:0")
			if lerr == nil {
				l.Close()
			}
			fd, serr := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
			if serr == nil {
				syscall.Close(fd)
			}
			return out(map[string]any{"dial": errStr(err), "udp": errStr(uerr), "sendto": errStr(serr2), "listen": errStr(lerr), "socket": errStr(serr)})
		}),
	}
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type recAudit struct {
	mu  sync.Mutex
	evs []entity.AuditEvent
}

func (a *recAudit) Write(e entity.AuditEvent) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, e)
	return true
}

func (a *recAudit) kinds() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var k []string
	for _, e := range a.evs {
		k = append(k, e.Kind+"/"+e.Tool+"/"+e.Agent)
	}
	return k
}

func deniedCtx() entity.ToolCtx {
	no := errors.New("測試沒給這個能力")
	return entity.ToolCtx{
		HTTP: func(context.Context, string, entity.HTTPOptions) (entity.HTTPResponse, error) {
			return entity.HTTPResponse{}, no
		},
		FS:    func(context.Context, string) (string, error) { return "", no },
		Write: func(context.Context, string, string) error { return no },
		Host:  func(context.Context, string, map[string]any) (any, error) { return nil, no },
	}
}

func newTR(t *testing.T, exec []string) (usecase.ToolRunner, *recAudit) {
	t.Helper()
	a := &recAudit{}
	r, err := NewTestRunner(exec, a)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Sandboxed() {
		t.Fatal("Sandboxed 要是 true")
	}
	return r, a
}

// runTool 跑一次,回結果、Done 次數與耗時。
func runTool(ctx context.Context, r usecase.ToolRunner, name string, eff entity.Effects, tc entity.ToolCtx) (usecase.RunResult, int, time.Duration) {
	var done atomic.Int32
	start := time.Now()
	res := r.Run(ctx, usecase.ToolRun{MemoryMB: 4096, Processes: 256,
		Agent: "ag", Turn: 7, Def: entity.ToolDef{Name: name, Effects: eff}, Args: map[string]any{"q": 1.0}, Ctx: tc,
		Done: func() { done.Add(1) },
	})
	return res, int(done.Load()), time.Since(start)
}

// runWith 帶參數跑一次。
func runWith(r usecase.ToolRunner, name string, eff entity.Effects, args map[string]any, tc entity.ToolCtx) usecase.RunResult {
	return r.Run(context.Background(), usecase.ToolRun{MemoryMB: 4096, Processes: 256, Agent: "ag", Def: entity.ToolDef{Name: name, Effects: eff}, Args: args, Ctx: tc, Done: func() {}})
}

// content 要求工具有回結果(不是 Failed),回解開的 map:擋住的操作要在結果裡看到錯誤,不能只看子 process 失敗。
func content(t *testing.T, res usecase.RunResult) map[string]any {
	t.Helper()
	var m map[string]any
	if res.Failed || res.IsError || json.Unmarshal(res.Content, &m) != nil {
		t.Fatalf("工具沒回結果:%+v %s", res, res.Content)
	}
	return m
}

func TestSandboxResultKinds(t *testing.T) {
	r, _ := newTR(t, nil)
	ctx := context.Background()
	res, _, _ := runTool(ctx, r, "ok", entity.EffectsNone, deniedCtx())
	if res.Failed || res.IsError || string(res.Content) != "{\"args\":{\"q\":1},\"ok\":true,\"s\":\"<&> \"}" {
		t.Fatalf("ok = %+v, content %s", res, res.Content)
	}
	if d, ok := res.Details.(map[string]any); !ok || d["n"] != 1.0 {
		t.Fatalf("Details 要 JSON 正規化:%#v", res.Details)
	}
	if res, _, _ := runTool(ctx, r, "is_error", entity.EffectsNone, deniedCtx()); !res.IsError || res.Details != nil || string(res.Content) != `"壞了"` {
		t.Fatalf("is_error = %+v", res)
	}
	if res, _, _ := runTool(ctx, r, "fail", entity.EffectsNone, deniedCtx()); !res.Failed || res.Msg != "boom" {
		t.Fatalf("fail = %+v", res)
	}
	if res, _, _ := runTool(ctx, r, "unserializable", entity.EffectsNone, deniedCtx()); !res.IsError || string(res.Content) != `{"ok":false,"error":"工具結果無法序列化"}` {
		t.Fatalf("unserializable = %+v, %s", res, res.Content)
	}
}

func TestSandboxChildMisbehaves(t *testing.T) {
	// cap_panic:父 process 端的代辦函式 panic,不能弄垮主程式
	panicCtx := deniedCtx()
	panicCtx.FS = func(context.Context, string) (string, error) { panic("代辦爆了") }
	for _, name := range []string{"panic", "exit", "garbage", "oversize", "bad_type", "no_content", "bad_body", "cap_panic"} {
		t.Run(name, func(t *testing.T) {
			r, a := newTR(t, nil)
			res, _, d := runTool(context.Background(), r, name, entity.EffectsNone, panicCtx)
			if !res.Failed || res.Msg != "工具執行失敗" {
				t.Fatalf("結果 = %+v", res)
			}
			if d > 5*time.Second {
				t.Fatalf("花了 %v", d)
			}
			crash := slices.Contains(a.kinds(), "sandbox_crash/"+name+"/ag")
			if (name != "panic") != crash {
				t.Fatalf("稽核 = %v", a.kinds())
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			for _, e := range a.evs {
				if e.Turn != 7 {
					t.Errorf("輪次沒記:%+v", e)
				}
			}
		})
	}
}

func TestSandboxStdoutDiscarded(t *testing.T) {
	r, _ := newTR(t, nil)
	res, _, d := runTool(context.Background(), r, "stdout", entity.EffectsNone, deniedCtx())
	if res.Failed || res.IsError || string(res.Content) != `"done"` {
		t.Fatalf("結果 = %+v, %s", res, res.Content)
	}
	if d > 5*time.Second {
		t.Fatalf("花了 %v", d)
	}
}

// gone 等 pid 消失(被殺且被回收),最多 limit。
func gone(pid int, limit time.Duration) bool {
	for end := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

func TestSandboxKillsLeftovers(t *testing.T) {
	r, _ := newTR(t, nil)
	res, _, _ := runTool(context.Background(), r, "leftover", entity.EffectsNone, deniedCtx())
	var pid int
	if _, err := fmt.Sscan(string(res.Content), &pid); err != nil || res.Failed || pid <= 0 {
		t.Fatalf("結果 = %+v, %s", res, res.Content)
	}
	if !gone(pid, 2*time.Second) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("背景程式 %d 還活著", pid)
	}
}

// pidCtx:Host("pid") 記下子 process 的 pid 後通知。
func pidCtx() (entity.ToolCtx, chan int) {
	ch := make(chan int, 1)
	tc := deniedCtx()
	tc.Host = func(_ context.Context, name string, args map[string]any) (any, error) {
		f, _ := args["pid"].(float64)
		ch <- int(f)
		return nil, nil
	}
	return tc, ch
}

func TestSandboxAbortKillsChild(t *testing.T) {
	r, a := newTR(t, nil)
	tc, pidc := pidCtx()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type ret struct {
		res usecase.RunResult
		at  time.Time
	}
	done := make(chan ret, 1)
	go func() {
		res, _, _ := runTool(ctx, r, "block", entity.EffectsNone, tc)
		done <- ret{res, time.Now()}
	}()
	var pid int
	select {
	case pid = <-pidc:
	case <-time.After(5 * time.Second):
		t.Fatal("子 process 沒起來")
	}
	time.Sleep(50 * time.Millisecond) // 讓工具進到阻塞
	canceled := time.Now()
	cancel()
	var got ret
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run 沒返回")
	}
	if d := got.at.Sub(canceled); d > time.Second {
		t.Fatalf("取消後 %v 才返回", d)
	}
	if !got.res.Failed {
		t.Fatalf("結果 = %+v", got.res)
	}
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("子 process %d 還在", pid)
	}
	if k := a.kinds(); len(k) != 0 {
		t.Fatalf("中止不是 crash,不該寫稽核:%v", k)
	}
}

func TestSandboxProxiesCaps(t *testing.T) {
	r, _ := newTR(t, nil)
	var mu sync.Mutex
	got := map[string]any{}
	set := func(k string, v any) { mu.Lock(); got[k] = v; mu.Unlock() }
	tc := entity.ToolCtx{
		HTTP: func(ctx context.Context, url string, o entity.HTTPOptions) (entity.HTTPResponse, error) {
			set("http", fmt.Sprint(url, " ", o.Method, " ", o.Headers, " ", []byte(o.Body), " ", ctx != nil))
			return entity.HTTPResponse{Status: 201, Headers: map[string]string{"X": "y"}, Body: "r\xfe\x00"}, nil
		},
		FS: func(_ context.Context, p string) (string, error) {
			set("fs", p)
			return "內容\x01", nil
		},
		Write: func(_ context.Context, p, c string) error {
			if p == "/w/denied" {
				return errors.New("blocked path")
			}
			set("write", p+"="+c)
			return nil
		},
		Host: func(_ context.Context, name string, args map[string]any) (any, error) {
			if name == "empty_err" {
				return nil, errors.New("")
			}
			set("host", fmt.Sprintf("%s %v %T", name, args, args["a"]))
			return 3.0, nil
		},
	}
	rd, wd := t.TempDir(), t.TempDir()
	tc.ReadDirs, tc.WriteDirs = []string{rd}, []string{wd}
	res, _, _ := runTool(context.Background(), r, "caps", entity.EffectsNone, tc)
	if res.Failed || res.IsError {
		t.Fatalf("結果 = %+v", res)
	}
	want := map[string]any{
		"http":  "https://x.test/a POST map[K:v] [98 255 0 60] true",
		"fs":    "/r/f.txt",
		"write": "/w/g.txt=寫入\x01",
		"host":  "add map[a:1 b:<x>] float64",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("父 process 收到 %q,要 %q", got, want)
	}
	c := string(res.Content)
	for _, s := range []string{
		`"status":201`, `"hdr":"y"`, `"body":"cv4A"`, `"httpErr":"<nil>"`, `"fs":"內容\u0001"`, `"fsErr":"<nil>"`,
		`"writeErr":"<nil>"`, `"writeErr2":"blocked path"`, `"host":3`, `"hostType":"float64"`, `"hostErr":"<nil>"`,
		`"hostErr2":true`, `"readDirs":["` + rd + `"]`, `"writeDirs":["` + wd + `"]`,
	} {
		if !strings.Contains(c, s) {
			t.Errorf("結果少了 %s:%s", s, c)
		}
	}
}

func envOf(t *testing.T, res usecase.RunResult) (map[string]string, string) {
	t.Helper()
	var v struct {
		Env []string
		Wd  string
	}
	if err := json.Unmarshal(res.Content, &v); err != nil || res.Failed {
		t.Fatalf("結果 = %+v, %s", res, res.Content)
	}
	env := map[string]string{}
	for _, kv := range v.Env {
		k, val, _ := strings.Cut(kv, "=")
		env[k] = val
	}
	return env, v.Wd
}

func TestSandboxEnvMinimal(t *testing.T) {
	t.Setenv("SECRET", "x")
	base := map[string]bool{"CUIRASS_SANDBOX": true, "LANG": true, "CUIRASS_SANDBOX_TEST": true, "GOCOVERDIR": true, "GORACE": true}
	check := func(env map[string]string, allowed map[string]bool) {
		t.Helper()
		for k := range env {
			if !allowed[k] {
				t.Errorf("多了環境變數 %s", k)
			}
		}
		if env["LANG"] != "C.UTF-8" || env["CUIRASS_SANDBOX"] != "2" || env["CUIRASS_SANDBOX_TEST"] != "nolock" || env["GORACE"] != "atexit_sleep_ms=0" {
			t.Errorf("環境 = %v", env)
		}
	}

	r, _ := newTR(t, nil)
	res, _, _ := runTool(context.Background(), r, "env", entity.EffectsNone, deniedCtx())
	env, wd := envOf(t, res)
	check(env, base)
	if wd == "" {
		t.Fatal("拿不到工作目錄")
	}
	if _, err := os.Stat(wd); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("暫存目錄 %s 結束後要刪掉:%v", wd, err)
	}

	// exec:另加 PATH(去重、保持順序)、HOME、TMPDIR(= 暫存目錄 = 工作目錄)
	r, _ = newTR(t, []string{"/usr/bin/env", "/bin/sh", "/usr/bin/true"})
	res, _, _ = runTool(context.Background(), r, "env", entity.EffectsExec, deniedCtx())
	env, wd = envOf(t, res)
	check(env, map[string]bool{"CUIRASS_SANDBOX": true, "LANG": true, "CUIRASS_SANDBOX_TEST": true, "GOCOVERDIR": true, "GORACE": true, "PATH": true, "HOME": true, "TMPDIR": true})
	if env["PATH"] != "/usr/bin:/bin" || env["HOME"] == "" || env["HOME"] != env["TMPDIR"] || wd != env["HOME"] {
		t.Errorf("exec 環境 = %v, wd = %s", env, wd)
	}
	if fi, err := os.Stat(wd); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("暫存目錄 %s 結束後要刪掉:%v %v", wd, fi, err)
	}

	// 有 WriteDirs:工作目錄是第一個
	dir := t.TempDir()
	tc := deniedCtx()
	tc.WriteDirs = []string{dir, t.TempDir()}
	res, _, _ = runTool(context.Background(), r, "env", entity.EffectsNone, tc)
	_, wd = envOf(t, res)
	if real, _ := filepath.EvalSymlinks(dir); wd != real {
		t.Errorf("工作目錄 = %s,要 %s", wd, real)
	}
}

func TestSandboxDoneCalledOnce(t *testing.T) {
	r, _ := newTR(t, nil)
	for _, name := range []string{"ok", "panic"} {
		if _, n, _ := runTool(context.Background(), r, name, entity.EffectsNone, deniedCtx()); n != 1 {
			t.Errorf("%s:Done 呼叫 %d 次", name, n)
		}
	}
	tc, pidc := pidCtx()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-pidc; cancel() }()
	if _, n, _ := runTool(ctx, r, "block", entity.EffectsNone, tc); n != 1 {
		t.Errorf("被殺:Done 呼叫 %d 次", n)
	}
	cancel()
}

func TestLockPreambleNotSwallowed(t *testing.T) {
	a := &recAudit{}
	r, err := newRunnerWith(testLocker{preamble: true}, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	res, _, _ := runTool(context.Background(), r, "ok", entity.EffectsNone, deniedCtx())
	if res.Failed || !strings.Contains(string(res.Content), `"ok":true`) {
		t.Fatalf("讀完 lock 後要讀得到完整的 run:%+v,稽核 %v", res, a.kinds())
	}
}

func TestSandboxChildUnknownTool(t *testing.T) {
	r, a := newTR(t, nil)
	res, _, d := runTool(context.Background(), r, "nope", entity.EffectsNone, deniedCtx())
	if !res.Failed || res.Msg != "工具執行失敗" || d > 5*time.Second {
		t.Fatalf("結果 = %+v(%v)", res, d)
	}
	if !slices.Contains(a.kinds(), "sandbox_crash/nope/ag") {
		t.Fatalf("稽核 = %v", a.kinds())
	}
}

func TestSandboxSpawnFailed(t *testing.T) {
	a := &recAudit{}
	r, err := newRunnerWith(testLocker{}, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	r.self = filepath.Join(t.TempDir(), "沒有這個檔")
	res, n, _ := runTool(context.Background(), r, "ok", entity.EffectsNone, deniedCtx())
	if !res.Failed || res.Msg != "工具執行失敗" || n != 1 {
		t.Fatalf("結果 = %+v, Done %d 次", res, n)
	}
	if k := a.kinds(); !slices.Equal(k, []string{"sandbox_spawn_failed/ok/ag"}) {
		t.Fatalf("稽核 = %v", k)
	}
}

func TestSandboxOversizeCapCalls(t *testing.T) {
	r, a := newTR(t, nil)
	tc := deniedCtx()
	tc.FS = func(_ context.Context, p string) (string, error) {
		if p == "/big" {
			return strings.Repeat("\x01", 7<<20), nil // base64 後超過 8 MiB
		}
		return "ok", nil
	}
	tc.Write = func(context.Context, string, string) error {
		t.Error("超過上限的寫入不該送到父 process")
		return nil
	}
	res, _, _ := runTool(context.Background(), r, "big", entity.EffectsNone, tc)
	c := string(res.Content)
	for _, s := range []string{`"fsLen":0`, `"fsErr":"回覆超過 IPC 上限 8 MiB"`, `"writeErr":"IPC 訊息超過 8 MiB"`, `"fs2":"ok"`, `"fs2Err":"<nil>"`} {
		if !strings.Contains(c, s) {
			t.Errorf("結果少了 %s:%+v %s", s, res, c)
		}
	}
	if k := a.kinds(); len(k) != 0 {
		t.Fatalf("不是 crash:%v", k)
	}
}

// 收到結果後的寬限期內被中止:不等寬限期,馬上殺群組返回(契約 sandbox-lifetime:中止不等)。
func TestSandboxGraceHonorsAbort(t *testing.T) {
	old := exitGrace
	exitGrace = 5 * time.Second // 放大,-race 下也分得出有沒有等
	defer func() { exitGrace = old }()
	r, _ := newTR(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var canceled time.Time
	res := r.Run(ctx, usecase.ToolRun{MemoryMB: 4096, Processes: 256,
		Agent: "ag", Def: entity.ToolDef{Name: "result_hang", Effects: entity.EffectsNone}, Ctx: deniedCtx(),
		Done: func() { canceled = time.Now(); cancel() }, // Done 在收到結果後、寬限期之前呼叫
	})
	if d := time.Since(canceled); d > 2*time.Second {
		t.Fatalf("中止後 %v 才返回", d)
	}
	if !res.Failed || res.Msg != context.Canceled.Error() {
		t.Fatalf("結果 = %+v", res)
	}
}

type auditFunc func(entity.AuditEvent) bool

func (f auditFunc) Write(e entity.AuditEvent) bool { return f(e) }

// 不能確認群組清空:結果不變,寫一筆稽核;寫的時候子 process 已回收、暫存目錄已刪(稽核卡住也不留下東西)。
func TestSandboxCleanupAuditLast(t *testing.T) {
	tmp := realTemp(t)
	t.Setenv("TMPDIR", tmp)
	pid := 0
	var kinds []string
	ru, err := NewTestRunner(nil, auditFunc(func(e entity.AuditEvent) bool {
		kinds = append(kinds, e.Kind)
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("子 process 還沒回收:%v", err)
		}
		if ents, err := os.ReadDir(tmp); err != nil || len(ents) != 0 {
			t.Errorf("暫存目錄還在:%v %v", ents, err)
		}
		return true
	}))
	if err != nil {
		t.Fatal(err)
	}
	ru.(*runner).killGroup = func(pg int) bool { pid = pg; killGroup(pg); return false }
	res, _, _ := runTool(context.Background(), ru, "ok", entity.EffectsNone, deniedCtx())
	if res.Failed || pid == 0 || !slices.Equal(kinds, []string{"sandbox_cleanup_failed"}) {
		t.Fatalf("結果 = %+v,稽核 = %v", res, kinds)
	}
}

// run 請求本身超過 8 MiB:還沒開子 process 就失敗,記 sandbox_spawn_failed,不是 crash。
func TestSandboxRunTooLarge(t *testing.T) {
	r, a := newTR(t, nil)
	var done atomic.Int32
	res := r.Run(context.Background(), usecase.ToolRun{MemoryMB: 4096, Processes: 256,
		Agent: "ag", Def: entity.ToolDef{Name: "ok", Effects: entity.EffectsNone}, Ctx: deniedCtx(),
		Args: map[string]any{"s": strings.Repeat("x", maxMsg)}, Done: func() { done.Add(1) },
	})
	if !res.Failed || res.Msg != "工具執行失敗" || done.Load() != 1 {
		t.Fatalf("結果 = %+v, Done %d 次", res, done.Load())
	}
	if k := a.kinds(); !slices.Equal(k, []string{"sandbox_spawn_failed/ok/ag"}) {
		t.Fatalf("稽核 = %v", k)
	}
}

// Done 是 nil 也不 panic。
func TestSandboxNilDone(t *testing.T) {
	r, _ := newTR(t, nil)
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("panic:%v", p)
		}
	}()
	res := r.Run(context.Background(), usecase.ToolRun{MemoryMB: 4096, Processes: 256, Agent: "ag", Def: entity.ToolDef{Name: "ok", Effects: entity.EffectsNone}, Ctx: deniedCtx()})
	if res.Failed {
		t.Fatalf("結果 = %+v", res)
	}
}

// realTemp 是 t.TempDir() 的真實路徑(/var → /private/var)。
func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func argv(a ...string) map[string]any {
	l := make([]any, len(a))
	for i, s := range a {
		l[i] = s
	}
	return map[string]any{"argv": l}
}

// unlockedLocker 直接以 CUIRASS_SANDBOX=2 啟動,不經 sandbox-exec、也不帶 nolock。
type unlockedLocker struct{}

func (unlockedLocker) command(self string, env []string, _ lockPlan) (*exec.Cmd, *lockPlan, error) {
	cmd := exec.Command(self)
	cmd.Env = append([]string{"CUIRASS_SANDBOX=2"}, env...)
	return cmd, nil, nil
}

// exec 工具(Linux 上只有它改得了權限)把暫存目錄裡的子目錄 chmod 000:呼叫結束後暫存目錄照樣刪掉,不寫 sandbox_cleanup_failed。
// 暫存目錄裡指向外面目錄的符號連結不被跟著改權限。要以非 root 跑才測得到(root 本來就刪得掉)。
func TestSandboxCleanupLockedDir(t *testing.T) {
	outside := filepath.Join(realTemp(t), "outside")
	if err := os.Mkdir(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	a := &recAudit{}
	r, err := newRunnerWith(lk, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	c := content(t, runWith(r, "lockdir", entity.EffectsExec, map[string]any{"out": outside}, deniedCtx()))
	if c["err"] != "" {
		t.Fatalf("工具沒做成:%v", c)
	}
	wd := c["wd"].(string)
	if _, err := os.Lstat(wd); !errors.Is(err, os.ErrNotExist) {
		_ = filepath.WalkDir(wd, func(p string, d os.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
		_ = os.RemoveAll(wd)
		t.Fatalf("暫存目錄 %s 還在:%v", wd, err)
	}
	if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o750 {
		t.Fatalf("外面目錄的權限被改了:%v %v", fi.Mode(), err)
	}
	if k := a.kinds(); len(k) != 0 {
		t.Fatalf("稽核 = %v", k)
	}
}

// 工具在兩次呼叫之間把 ReadDirs 換成指向別處的符號連結:第二次呼叫不啟動子 process,記 sandbox_spawn_failed。
func TestSandboxDirIdentityPinned(t *testing.T) {
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	a := &recAudit{}
	r, err := newRunnerWith(lk, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	w := realTemp(t)
	src, secret := filepath.Join(w, "src"), filepath.Join(realTemp(t), "secret")
	for _, d := range []string{src, secret} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secret, "s.txt"), []byte("機密"), 0o600); err != nil {
		t.Fatal(err)
	}
	tc := deniedCtx()
	tc.ReadDirs, tc.WriteDirs = []string{src}, []string{w}
	if c := content(t, runWith(r, "swap", entity.EffectsFS, map[string]any{"src": src, "to": secret}, tc)); c["err"] != "" {
		t.Fatalf("工具沒換成:%v", c)
	}
	if fi, err := os.Lstat(src); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("src 沒變成連結:%v", err)
	}
	res := runWith(r, "read", entity.EffectsFS, map[string]any{"path": filepath.Join(src, "s.txt")}, tc)
	if !res.Failed || res.Msg != "工具執行失敗" {
		t.Fatalf("換掉目錄後還是跑了:%+v %s", res, res.Content)
	}
	if k := a.kinds(); !slices.Equal(k, []string{"sandbox_spawn_failed/read/ag"}) {
		t.Fatalf("稽核 = %v", k)
	}
}

// 暫存目錄在清理前被換成指向外面的符號連結(暫存目錄的上層在 WriteDirs 裡、還有活著的程式):
// 清理只動建立時打開的那個目錄,外面的權限與內容都不變,原本的暫存目錄照樣清乾淨。
func TestSandboxCleanupTmpSwapped(t *testing.T) {
	parent := realTemp(t)
	outside := filepath.Join(realTemp(t), "outside")
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(parent, "cuirass-tool-x")
	if err := os.MkdirAll(filepath.Join(tmp, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "d", "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(tmp, "d"), 0); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(tmp, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, tmp); err != nil {
		t.Fatal(err)
	}
	a := &recAudit{}
	r := &runner{audit: a}
	r.removeTemp(root, tmp, usecase.ToolRun{Def: entity.ToolDef{Name: "x"}})
	for _, p := range []string{outside, filepath.Join(outside, "sub")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o750 {
			t.Fatalf("%s 被動到:%v %v", p, fi.Mode().Perm(), err)
		}
	}
	if ents, err := os.ReadDir(moved); err != nil || len(ents) != 0 {
		t.Fatalf("原本的暫存目錄沒清乾淨:%v %v", ents, err)
	}
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Fatalf("符號連結還在:%v", err)
	}
}

// MkdirTemp 之後、打開之前暫存目錄被換成指向外面的符號連結:openTemp 拒絕,外面的檔不動。
func TestSandboxOpenTempRejectsSwap(t *testing.T) {
	outside := realTemp(t)
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(realTemp(t), "cuirass-tool-x")
	if err := os.Symlink(outside, tmp); err != nil {
		t.Fatal(err)
	}
	if root, err := openTemp(tmp); err == nil {
		root.Close()
		t.Fatal("換成符號連結的暫存目錄被接受了")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal(err)
	}
}

// 暫存路徑被換成沒有寫入端的 FIFO:openTemp 要立刻拒絕,不能卡在開檔上(之後的 ctx 取消也救不回來)。
func TestSandboxOpenTempRejectsFIFO(t *testing.T) {
	tmp := filepath.Join(realTemp(t), "cuirass-tool-fifo")
	if err := syscall.Mkfifo(tmp, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		root, err := openTemp(tmp)
		if err == nil {
			root.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO 被當成暫存目錄接受了")
		}
	case <-time.After(5 * time.Second):
		// 解開卡住的 open,讓測試程序能結束
		if f, err := os.OpenFile(tmp, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		t.Fatal("openTemp 卡在 FIFO 上")
	}
}

// 代辦到一半 ctx 結束:已經排在 pipe 裡的下一個請求不執行。
func TestSandboxServeCanceledSkipsQueued(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	tc := deniedCtx()
	tc.FS = func(context.Context, string) (string, error) { n++; cancel(); return "", nil }
	q := frame(`{"type":"fs","id":1,"body":{"path":"/x"}}`)
	r := &runner{audit: &recAudit{}}
	if _, err := r.serve(ctx, io.Discard, bytes.NewReader(slices.Concat(q, q)), nil, nil, tc); !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatalf("err = %v,執行了 %d 次", err, n)
	}
}

// ctx 在子 process 開始後才取消:還沒送出的 run 不送,子 process 就不會執行工具。
func TestSandboxServeCanceledSkipsRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var w bytes.Buffer
	r := &runner{audit: &recAudit{}}
	if _, err := r.serve(ctx, &w, bytes.NewReader(nil), nil, []byte("RUN"), entity.ToolCtx{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if w.Len() != 0 {
		t.Fatalf("取消後還送出了 %q", w.String())
	}
}
