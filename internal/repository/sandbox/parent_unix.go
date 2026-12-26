//go:build linux || darwin

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// exitGrace:收到結果後等子 process 自己結束的上限,讓它寫完覆蓋率等收尾資料(正常只要幾毫秒)。
// 是變數只為了讓測試放大;正式程式不改它。
var exitGrace = 200 * time.Millisecond

const (
	// waitDelay:群組殺掉後 stdout/stderr 還被逃出群組的程式拿著時,Wait 最多再等多久。
	waitDelay = 100 * time.Millisecond
	outHead   = 4 << 10
)

// runner 是沙箱 runner 的父 process 端:每次呼叫開新的子 process,代辦它的 tc 請求。
type runner struct {
	lk       locker
	self     string   // 執行檔真實路徑
	exec     []string // Policy.Exec 原樣:組 PATH
	execReal []string // Policy.Exec 的真實路徑:給 locker
	audit    entity.AuditSink
	meter    func(pid int) meter // 每次呼叫一個;測試會換掉
	// killGroup 殺群組,回有沒有確認清空;測試會換掉
	killGroup func(pg int) bool

	mu   sync.Mutex
	dirs map[string]os.FileInfo // ReadDirs、WriteDirs 每個路徑第一次解析到的目錄身分
}

func newRunnerWith(lk locker, exec []string, audit entity.AuditSink) (*runner, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return nil, err
	}
	real := make([]string, len(exec))
	for i, p := range exec {
		if real[i], err = filepath.EvalSymlinks(p); err != nil {
			return nil, err
		}
	}
	return &runner{lk: lk, self: self, exec: slices.Clone(exec), execReal: real, audit: audit, meter: newMeter, killGroup: killGroup, dirs: map[string]os.FileInfo{}}, nil
}

func (*runner) Sandboxed() bool { return true }

// Run 開子 process 跑工具。收到結果、ctx 結束或子 process 結束(fd 4 讀到 EOF)就呼叫 Done 並停止代辦;
// 之後一律 SIGKILL 整個群組與子 process 本身、回收、刪暫存目錄。
func (r *runner) Run(ctx context.Context, tr usecase.ToolRun) usecase.RunResult {
	done := func() {}
	if tr.Done != nil {
		done = sync.OnceFunc(tr.Done)
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return usecase.RunResult{Failed: true, Msg: err.Error()}
	}
	fail := func(kind string) usecase.RunResult {
		r.record(kind, tr)
		return usecase.RunResult{Failed: true, Msg: failMsg}
	}
	// 不管 Effects 都先解析:每個路徑第一次的目錄身分都要記下
	read, ok1 := r.realPaths(tr.Ctx.ReadDirs)
	write, ok2 := r.realPaths(tr.Ctx.WriteDirs)
	if !ok1 || !ok2 {
		return fail("sandbox_spawn_failed")
	}
	tmp, err := os.MkdirTemp("", "cuirass-tool-") // 0700
	if err != nil {
		return fail("sandbox_spawn_failed")
	}
	root, err := openTemp(tmp)
	if err != nil {
		_ = os.Remove(tmp) // 只解除這個路徑,不跟符號連結
		return fail("sandbox_spawn_failed")
	}
	dirty := false
	defer func() { // 回收、刪暫存目錄都做完才寫:稽核卡住也不留下東西
		if dirty {
			r.record("sandbox_cleanup_failed", tr)
		}
	}()
	defer r.removeTemp(root, tmp, tr) // defer 在子 process 回收(下面的 Wait)之後才跑
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return fail("sandbox_spawn_failed")
	}
	// run 請求先轉好:超過上限就不開子 process(起不來,不是 crash)
	req, err := json.Marshal(runReq{Tool: tr.Def.Name, Args: tr.Args, ReadDirs: tr.Ctx.ReadDirs, WriteDirs: tr.Ctx.WriteDirs})
	var run []byte
	if err == nil {
		run, err = encodeMsg(msg{Type: "run", Body: req})
	}
	if err != nil {
		return fail("sandbox_spawn_failed")
	}
	cov := ""
	if testHooks != nil {
		cov = testHooks.covDir()
	}
	cmd, pre, err := r.lk.command(r.self, r.env(tr.Def.Effects, tmp, cov), lockPlan{
		Effects: tr.Def.Effects, Read: read, Write: write,
		Exec: slices.Clone(r.execReal), Temp: tmp, Self: r.self, CovDir: cov,
	})
	if err != nil {
		return fail("sandbox_spawn_failed")
	}
	p2cR, p2cW, err1 := os.Pipe()
	c2pR, c2pW, err2 := os.Pipe()
	for _, f := range []*os.File{p2cW, c2pR} {
		if f != nil {
			defer f.Close() // 在殺群組、Wait 之後才關:也讓還卡在讀的代辦 goroutine 返回
		}
	}
	if err1 != nil || err2 != nil {
		for _, f := range []*os.File{p2cR, c2pW} {
			if f != nil {
				f.Close()
			}
		}
		return fail("sandbox_spawn_failed")
	}
	cmd.ExtraFiles = []*os.File{p2cR, c2pW} // fd 3、fd 4
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Dir = tmp
	if len(tr.Ctx.WriteDirs) > 0 {
		cmd.Dir = tr.Ctx.WriteDirs[0]
	}
	head := &headBuf{} // 同一個值:os/exec 只開一條 pipe、一個 goroutine
	cmd.Stdout, cmd.Stderr = head, head
	cmd.WaitDelay = waitDelay
	err = cmd.Start()
	p2cR.Close() // 子 process 那端;不關的話子 process 結束時讀不到 EOF
	c2pW.Close()
	if err != nil {
		return fail("sandbox_spawn_failed")
	}

	stop, watched := make(chan struct{}), make(chan struct{})
	over := make(chan string, 1)
	go func() {
		defer close(watched)
		if why := watch(stop, r.meter(cmd.Process.Pid), tr.MemoryMB, tr.Processes); why != "" {
			over <- why
		}
	}()

	sctx, cancel := context.WithCancel(ctx) // 代辦用的:超過上限時 ctx 還沒結束,要另外取消
	defer cancel()
	sess := make(chan outcome, 1)
	exited := make(chan struct{}) // fd 4 讀到 EOF:只有子 process 拿著 fd 4(被執行的程式拿不到),所以它已結束
	go func() {
		defer close(exited)
		res, err := r.serve(sctx, p2cW, c2pR, pre, run, tr.Ctx)
		sess <- outcome{res, err}
		if err == nil {
			_, _ = io.Copy(io.Discard, c2pR) // 結果之後的東西不處理,只等 EOF
		}
	}()
	o, limit, wait := firstOf(sess, over, ctx.Done())
	done()
	cancel()
	if wait {
		// 先等它自己結束再殺,不用 Wait 等:回收後才殺群組,群組號碼可能已不屬於這次呼叫
		select {
		case <-exited:
		case <-time.After(exitGrace):
		case <-over: // 結果不變,只是不再等
		case <-ctx.Done(): // 中止不等
		}
	}
	close(stop)
	// 子 process 自己 setpgid 換了群組(macOS 擋不到)時殺群組殺不到它,Wait 會永遠等;直接殺 pid。
	// 先殺它再殺群組:它換到別的群組還活著的話,能一直往原本的群組塞新的程式。
	// 還沒回收,pid 與群組號碼一定還是這次的。stdout 被逃出的程式拿著時 Wait 最多再等 waitDelay。
	_ = cmd.Process.Kill()
	dirty = !r.killGroup(cmd.Process.Pid)
	<-watched // 回收之前要停止量測:回收後 pid 與群組號碼可能已經給了別人。先殺再等,量得慢也不拖住中止
	_ = cmd.Wait()
	switch {
	case ctx.Err() != nil: // 中止或逾時:殺掉造成的 EOF 不算 crash
		return usecase.RunResult{Failed: true, Msg: ctx.Err().Error()}
	case limit != "":
		return usecase.RunResult{Failed: true, Msg: failMsg, Limit: limit} // 稽核由 ExecuteToolCall 寫
	case o.err != nil:
		return fail("sandbox_crash")
	}
	return o.res
}

type outcome struct {
	res usecase.RunResult
	err error
}

// firstOf 等結果、超過上限或中止。select 有好幾個能選時是隨機的,所以選完再看另一邊:
// 已經有結果就用結果;沒拿到結果(子 process 出錯)又超過上限,算超過上限。
// wait 是要不要等子 process 自己結束:有結果而且沒超過上限才等。
func firstOf(sess <-chan outcome, over <-chan string, done <-chan struct{}) (o outcome, limit string, wait bool) {
	got := false
	select {
	case o = <-sess:
		got = true
	case limit = <-over:
	case <-done:
		return o, "", false
	}
	select {
	case o = <-sess:
		got = true
	case limit = <-over:
	default:
	}
	if got && o.err == nil {
		return o, "", limit == ""
	}
	return o, limit, false
}

// serve 送出 lock(若有)與 run(已轉好的整則訊息),之後依序代辦子 process 的請求,直到收到結果。
// 准不准全交給 tc(runTool 已依宣告套好閘門),不看子 process 送來的任何能力欄位。
func (r *runner) serve(ctx context.Context, w io.Writer, rd io.Reader, pre *lockPlan, run []byte, tc entity.ToolCtx) (res usecase.RunResult, err error) {
	defer func() {
		// 代辦的函式 panic:不能讓它在這個 goroutine 弄垮主程式;不讀 panic 值
		if recover() != nil {
			res, err = usecase.RunResult{}, errors.New("代辦時 panic")
		}
	}()
	if pre != nil {
		b, err := json.Marshal(pre)
		if err == nil {
			err = writeMsg(w, msg{Type: "lock", Body: b})
		}
		if err != nil {
			return res, err
		}
	}
	// 子 process 起來的途中 ctx 已結束:不送 run,工具就不會開始(上鎖完的子 process 只等這則訊息)
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if _, err := w.Write(run); err != nil {
		return res, err
	}
	for {
		m, err := readMsg(rd)
		if err != nil {
			return res, err
		}
		if m.Type == "result" {
			return decodeResult(m.Body)
		}
		// 已經停止代辦(中止、逾時、超過上限):排在 pipe 裡的請求不執行
		if err := ctx.Err(); err != nil {
			return res, err
		}
		v, terr, err := handle(ctx, tc, m)
		if err != nil {
			return res, err
		}
		// 寫不出去不算錯:子 process 可能已送出結果並結束,下一次讀會知道
		if err := writeMsg(w, reply(m.ID, v, terr)); errors.Is(err, errTooLarge) {
			_ = writeMsg(w, reply(m.ID, nil, errors.New("回覆超過 IPC 上限 8 MiB")))
		}
	}
}

// handle 代辦一個請求:v、terr 回給工具;err 表示訊息壞掉(當 crash)。
func handle(ctx context.Context, tc entity.ToolCtx, m msg) (v any, terr, err error) {
	switch m.Type {
	case "http":
		var q httpReq
		if err = json.Unmarshal(m.Body, &q); err == nil {
			var resp entity.HTTPResponse
			resp, terr = tc.HTTP(ctx, q.URL, entity.HTTPOptions{Method: q.Method, Headers: q.Headers, Body: string(q.Body)})
			v = httpResp{Status: resp.Status, Headers: resp.Headers, Body: []byte(resp.Body)}
		}
	case "fs":
		var q fsReq
		if err = json.Unmarshal(m.Body, &q); err == nil {
			var s string
			s, terr = tc.FS(ctx, q.Path)
			v = []byte(s)
		}
	case "write":
		var q writeReq
		if err = json.Unmarshal(m.Body, &q); err == nil {
			terr = tc.Write(ctx, q.Path, string(q.Content))
		}
	case "host":
		var q hostReq
		if err = json.Unmarshal(m.Body, &q); err == nil {
			v, terr = tc.Host(ctx, q.Name, q.Args)
		}
	default:
		err = fmt.Errorf("子 process 送來不認得的訊息 %q", m.Type)
	}
	return v, terr, err
}

func reply(id int, v any, terr error) msg {
	var rb replyBody
	if terr == nil {
		var err error
		if rb.Value, err = json.Marshal(v); err != nil {
			terr = errors.New(failMsg)
		}
	}
	if terr != nil {
		s := terr.Error()
		rb.Value, rb.Error = nil, &s
		switch {
		case errors.Is(terr, context.DeadlineExceeded):
			rb.Code = codeDeadline
		case errors.Is(terr, context.Canceled):
			rb.Code = codeCanceled
		}
	}
	b, _ := json.Marshal(rb) // RawMessage 是 json.Marshal 自己的輸出,一定轉得出去
	return msg{Type: "reply", ID: id, Body: b}
}

// decodeResult 檢查子 process 的結果:沒有 content 就是壞掉;failed 只留 Msg;isError 不帶 Details。
func decodeResult(b []byte) (usecase.RunResult, error) {
	var rb resultBody
	if err := json.Unmarshal(b, &rb); err != nil {
		return usecase.RunResult{}, err
	}
	switch {
	case rb.Failed:
		return usecase.RunResult{Failed: true, Msg: rb.Msg}, nil
	case len(rb.Content) == 0:
		return usecase.RunResult{}, errors.New("結果沒有 content")
	case rb.IsError:
		return usecase.RunResult{Content: rb.Content, IsError: true}, nil
	}
	return usecase.RunResult{Content: rb.Content, Details: rb.Details}, nil
}

// env 是子 process 的最小環境(不含 CUIRASS_SANDBOX,由 locker 加),不繼承父 process。
func (r *runner) env(eff entity.Effects, tmp, cov string) []string {
	env := []string{"LANG=C.UTF-8"}
	if eff == entity.EffectsExec {
		var dirs []string
		for _, p := range r.exec {
			if d := filepath.Dir(p); !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
		env = append(env, "PATH="+strings.Join(dirs, ":"), "HOME="+tmp, "TMPDIR="+tmp)
	}
	if cov != "" {
		env = append(env, "GOCOVERDIR="+cov)
	}
	if testHooks != nil {
		env = append(env, testHooks.childEnv...)
	}
	return env
}

// realPaths 回 EvalSymlinks 後的路徑;解析不了(不存在)的丟掉:少給不多給。
// fs 代理在建立時就釘住目錄,沙箱也要授權同一個目錄:每個路徑第一次解析到的目錄身分記下來,
// 之後解析到別的目錄(工具把它刪掉換成符號連結等)回 false,不開子 process。第一次之前就被換掉的偵測不到。
func (r *runner) realPaths(ps []string) ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, p := range ps {
		rp, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		st, err := os.Stat(rp)
		if err != nil {
			continue
		}
		if old, ok := r.dirs[p]; !ok {
			r.dirs[p] = st
		} else if !os.SameFile(old, st) {
			return nil, false
		}
		out = append(out, rp)
	}
	return out, true
}

// removeTemp 刪暫存目錄,一律經子 process 開始前打開的 root:暫存目錄的上層可能在 WriteDirs 裡,
// macOS 上逃出群組的程式或別的 agent 的工具可能還活著,會把路徑換成符號連結;照路徑操作就會動到外面。
// 工具可以把裡面的子目錄 chmod 掉(中繼資料呼叫擋不到),非 root 的父 process 就列不出、刪不掉:
// 刪不掉時把底下的目錄(含 root 本身)改回 0700 再刪一次;還是刪不掉就寫 sandbox_cleanup_failed。
// 最後 os.Remove(tmp) 刪的是路徑本身:沒被換掉就是空的暫存目錄,被換掉就只刪那個符號連結。
func (r *runner) removeTemp(root *os.Root, tmp string, tr usecase.ToolRun) {
	defer root.Close()
	if clearRoot(root) != nil {
		_ = root.Chmod(".", 0o700)
		_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				_ = root.Chmod(p, 0o700) // 先改再列:WalkDir 進目錄前先呼叫這裡
			}
			return nil
		})
		if clearRoot(root) != nil {
			r.record("sandbox_cleanup_failed", tr)
			return
		}
	}
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		r.record("sandbox_cleanup_failed", tr)
	}
}

// openTemp 在子 process 開始前打開暫存目錄,之後的清理只經這個 root。路徑可能在 MkdirTemp 之後被換掉
// (別的工具的 WriteDirs 含暫存目錄的上層):先用 O_DIRECTORY|O_NOFOLLOW 開,換成符號連結或 FIFO 都直接失敗,
// 不會跟著連結走,也不會卡在 FIFO 上(os.OpenRoot 不帶這兩個旗標);root 再從這個 fd 開,確認是同一個目錄。
func openTemp(tmp string) (*os.Root, error) {
	f, err := os.OpenFile(tmp, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fdDir := "/dev/fd/"
	if runtime.GOOS == "linux" {
		fdDir = "/proc/self/fd/"
	}
	root, err := os.OpenRoot(fdDir + strconv.Itoa(int(f.Fd())))
	if err != nil {
		return nil, err
	}
	fi, err1 := f.Stat()
	li, err2 := os.Lstat(tmp)
	ri, err3 := root.Stat(".")
	if err1 != nil || err2 != nil || err3 != nil || !li.IsDir() || !os.SameFile(fi, ri) || !os.SameFile(li, ri) {
		_ = root.Close()
		return nil, errors.New("暫存目錄被換掉了")
	}
	return root, nil
}

// clearRoot 刪掉 root 底下的所有東西(root 本身留著)。
func clearRoot(root *os.Root) error {
	ents, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := root.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// record 寫一筆稽核;寫不進去(含 panic)不影響結果。
func (r *runner) record(kind string, tr usecase.ToolRun) {
	defer func() { _ = recover() }()
	r.audit.Write(entity.AuditEvent{Kind: kind, Tool: tr.Def.Name, Agent: tr.Agent, Turn: tr.Turn})
}

// headBuf 只留 stdout、stderr 的前 outHead bytes(不進結果)。
// Write 永遠回 len(p), nil:回錯的話 os/exec 不再讀 pipe,工具寫 stdout 會卡住或被 SIGPIPE 殺掉。
type headBuf struct{ b []byte }

func (h *headBuf) Write(p []byte) (int, error) {
	if n := outHead - len(h.b); n > 0 {
		h.b = append(h.b, p[:min(n, len(p))]...)
	}
	return len(p), nil
}
