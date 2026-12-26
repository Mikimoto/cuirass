//go:build test && cuirass_internal_test && linux

package sandbox

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

const (
	llDenied = "permission denied"       // landlock:EACCES
	scDenied = "operation not permitted" // seccomp、signal 範圍:EPERM
)

// initSocket 是測試 binary 的 init 在第二段開 socket 的結果:init 也要在鎖裡。
var initSocket = "沒跑"

func init() {
	if os.Getenv("CUIRASS_SANDBOX") == "2" {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		if err == nil {
			syscall.Close(fd)
		}
		initSocket = errStr(err)
	}
	tool := func(name string, f func() any) entity.ToolDef {
		return entity.ToolDef{Name: name, Effects: entity.EffectsNone, Execute: func(context.Context, map[string]any, entity.ToolCtx) (entity.ToolOutput, error) {
			return out(f())
		}}
	}
	extraTools = append(extraTools,
		tool("init_socket", func() any { return map[string]any{"err": initSocket} }),
		tool("memfd", func() any {
			// 名稱給 NULL:沒被擋時核心回 EFAULT,不會真的建出 memfd
			_, _, e := syscall.Syscall(uintptr(seccompArches[runtime.GOARCH].nr["memfd_create"]), 0, 0, 0)
			return map[string]any{"err": errStr(errnoErr(e))}
		}),
		entity.ToolDef{Name: "ipc", Effects: entity.EffectsNone, Execute: func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			n := seccompArches[runtime.GOARCH].nr
			// 父 process(測試)建的 System V 共享記憶體:接得上就是跨 process 讀寫
			id, _ := args["shmid"].(float64)
			addr, _, e := syscall.Syscall(uintptr(n["shmat"]), uintptr(id), 0, 010000 /* SHM_RDONLY */)
			if e == 0 {
				syscall.Syscall(uintptr(n["shmdt"]), addr, 0, 0)
			}
			// 名稱給 NULL、fd 給 -1:沒被擋時核心回 EFAULT、EBADF,不會真的動到任何佇列或 process
			_, _, mq := syscall.Syscall(uintptr(n["mq_unlink"]), 0, 0, 0)
			_, _, pg := syscall.Syscall(uintptr(n["pidfd_getfd"]), ^uintptr(0), 0, 0)
			return out(map[string]any{"shmat": errStr(errnoErr(e)), "mq": errStr(errnoErr(mq)), "pidfd": errStr(errnoErr(pg))})
		}},
		entity.ToolDef{Name: "meta", Effects: entity.EffectsNone, Execute: func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			p := args["path"].(string)
			t0 := time.Unix(1e9, 0)
			res := map[string]any{
				"chmod":    errStr(os.Chmod(p, 0)),
				"chtimes":  errStr(os.Chtimes(p, t0, t0)),
				"chown":    errStr(os.Chown(p, os.Getuid(), os.Getgid())),
				"setxattr": errStr(syscall.Setxattr(p, "user.cuirass", []byte("x"), 0)),
			}
			// O_PATH 開檔不受 landlock 限制:fchmodat2 + AT_EMPTY_PATH 經它改權限(核心低於 6.6 回 ENOSYS)
			fd, err := syscall.Open(p, oPath|syscall.O_CLOEXEC, 0)
			if err == nil {
				empty := []byte{0}
				_, _, e := syscall.Syscall6(uintptr(wantNr[runtime.GOARCH]["fchmodat2"]), uintptr(fd), uintptr(unsafe.Pointer(&empty[0])), 0, 0x1000 /* AT_EMPTY_PATH */, 0, 0)
				err = errnoErr(e)
				syscall.Close(fd)
			}
			res["fchmodat2"] = errStr(err)
			// 每個中繼資料呼叫都帶不合法的參數走一次(第一個參數全 1:路徑指標 EFAULT、fd EBADF),不會真的改到任何檔
			sweep := map[string]any{}
			for _, name := range wantMetadata {
				if nr, ok := wantNr[runtime.GOARCH][name]; ok {
					_, _, e := syscall.Syscall6(uintptr(nr), ^uintptr(0), 0, 0, 0, 0, 0)
					sweep[name] = errStr(errnoErr(e))
				}
			}
			res["sweep"] = sweep
			return out(res)
		}},
		entity.ToolDef{Name: "observe", Effects: entity.EffectsNone, Execute: func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			dir, file := args["dir"].(string), args["file"].(string)
			fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
			if err == nil {
				_, err = syscall.InotifyAddWatch(fd, dir, syscall.IN_ALL_EVENTS)
				syscall.Close(fd)
			}
			buf := make([]byte, 256)
			_, gerr := syscall.Getxattr(file, "user.cuirass", buf)
			_, lerr := syscall.Listxattr(file, buf)
			var st syscall.Stat_t
			target, rerr := os.Readlink(args["link"].(string))
			res := map[string]any{"inotify": errStr(err), "getxattr": errStr(gerr), "listxattr": errStr(lerr),
				"stat": errStr(syscall.Stat(file, &st)), "readlink": target, "readlinkErr": errStr(rerr)}
			// 不合法的參數(第一個參數全 1:fd EBADF、路徑指標 EFAULT)走一次;fanotify_init 不跑:沒權限時核心本來就回 EPERM
			sweep := map[string]any{}
			for _, name := range append([]string{"inotify_add_watch", "fanotify_mark"}, wantXattrRead...) {
				_, _, e := syscall.Syscall6(uintptr(wantNr[runtime.GOARCH][name]), ^uintptr(0), 0, 0, 0, 0, 0)
				sweep[name] = errStr(errnoErr(e))
			}
			res["sweep"] = sweep
			return out(res)
		}},
		tool("setpgid", func() any { return map[string]any{"err": errStr(syscall.Setpgid(0, 0))} }),
		tool("capget", func() any {
			c, err := capGet()
			return map[string]any{"caps": fmt.Sprintf("%x/%x/%x", c.eff, c.perm, c.inh), "err": errStr(err)}
		}),
		tool("unshare", func() any { return map[string]any{"err": errStr(syscall.Unshare(syscall.CLONE_NEWUSER))} }),
		tool("kill_parent", func() any { return map[string]any{"err": errStr(syscall.Kill(os.Getppid(), 0))} }),
		tool("sched", func() any {
			// 一律用目標現在的值呼叫:就算沒被擋也不會真的改到父 process
			// 指標轉 uintptr 要寫在 syscall.RawSyscall 的參數裡(unsafe.Pointer 規則 4),不能先轉好再經過 helper:
			// stack 搬家時已轉成整數的位址不會跟著更新
			rr := func(r, _ uintptr, e syscall.Errno) (uintptr, error) { return r, errnoErr(e) }
			n := seccompArches[runtime.GOARCH].nr
			getattr := map[string]uintptr{"amd64": 315, "arm64": 275}[runtime.GOARCH]
			res := map[string]any{}
			for who, pid := range map[string]int{"parent": os.Getppid(), "self": 0} {
				var errs []string
				add := func(name string, err error) {
					if err != nil {
						errs = append(errs, name+":"+err.Error())
					}
				}
				var param [8]byte
				pol, err := rr(syscall.RawSyscall(syscall.SYS_SCHED_GETSCHEDULER, uintptr(pid), 0, 0))
				add("getscheduler", err)
				_, err = rr(syscall.RawSyscall(syscall.SYS_SCHED_GETPARAM, uintptr(pid), uintptr(unsafe.Pointer(&param)), 0))
				add("getparam", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["sched_setscheduler"]), uintptr(pid), pol, uintptr(unsafe.Pointer(&param))))
				add("sched_setscheduler", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["sched_setparam"]), uintptr(pid), uintptr(unsafe.Pointer(&param)), 0))
				add("sched_setparam", err)
				var attr [56]byte
				_, err = rr(syscall.RawSyscall(getattr, uintptr(pid), uintptr(unsafe.Pointer(&attr)), 56))
				add("getattr", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["sched_setattr"]), uintptr(pid), uintptr(unsafe.Pointer(&attr)), 0))
				add("sched_setattr", err)
				var mask [128]byte
				sz, err := rr(syscall.RawSyscall(syscall.SYS_SCHED_GETAFFINITY, uintptr(pid), 128, uintptr(unsafe.Pointer(&mask))))
				add("getaffinity", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["sched_setaffinity"]), uintptr(pid), sz, uintptr(unsafe.Pointer(&mask))))
				add("sched_setaffinity", err)
				prio, err := rr(syscall.RawSyscall(syscall.SYS_GETPRIORITY, 0, uintptr(pid), 0)) // 核心回 20 - nice
				add("getpriority", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["setpriority"]), 0, uintptr(pid), uintptr(20-int(prio))))
				add("setpriority", err)
				io, err := rr(syscall.RawSyscall(syscall.SYS_IOPRIO_GET, 1, uintptr(pid), 0))
				add("ioprio_get", err)
				_, err = rr(syscall.RawSyscall(uintptr(n["ioprio_set"]), 1, uintptr(pid), io))
				add("ioprio_set", err)
				res[who] = strings.Join(errs, ",")
			}
			// 整個使用者(PRIO_USER):指定一個沒有 process 在用的 uid。沒上鎖時核心找不到 process 回 ESRCH、什麼都不改;
			// 上鎖時 which 不是 PRIO_PROCESS,seccomp 先回 EPERM。不能用 who 0(自己的 uid):沒上鎖的對照組會改到所有同 UID 的 process
			_, err := rr(syscall.RawSyscall(uintptr(n["setpriority"]), 2, 0x7ffffffe, 19))
			res["user"] = errStr(err)
			return res
		}),
		tool("prlimit", func() any {
			// 只讀不寫(new = NULL):沒上鎖的對照組也不會真的動到父 process 的額度
			get := func(pid int) error {
				var rl syscall.Rlimit
				_, _, e := syscall.RawSyscall6(syscall.SYS_PRLIMIT64, uintptr(pid), syscall.RLIMIT_NOFILE, 0, uintptr(unsafe.Pointer(&rl)), 0, 0)
				return errnoErr(e)
			}
			var rl syscall.Rlimit
			self := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl)
			if self == nil {
				self = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &rl)
			}
			return map[string]any{"parent": errStr(get(os.Getppid())), "zero": errStr(get(0)), "pid": errStr(get(os.Getpid())), "set": errStr(self)}
		}),
	)
}

// newLinuxTR 用真的 landlock locker;子 process 不帶 nolock,會走兩段、上鎖、做自我檢查。
func newLinuxTR(t *testing.T, exec []string) (*runner, *recAudit) {
	t.Helper()
	lk, err := newLocker()
	if err != nil {
		t.Fatal(err)
	}
	a := &recAudit{}
	r, err := newRunnerWith(lk, exec, a)
	if err != nil {
		t.Fatal(err)
	}
	return r, a
}

func allEffects() []entity.Effects {
	return []entity.Effects{entity.EffectsNone, entity.EffectsFS, entity.EffectsExec}
}

func TestSandboxLinuxNewLocker(t *testing.T) {
	if _, err := newLocker(); err != nil {
		t.Fatalf("測試容器要能用 landlock:%v", err)
	}
	if _, err := newLockerWith(func() (int, error) { return 3, nil }, runtime.GOARCH); err != nil {
		t.Fatalf("ABI 3 要可以:%v", err)
	}
	for _, f := range []func() (int, error){
		func() (int, error) { return 2, nil },
		func() (int, error) { return 0, syscall.ENOSYS },
	} {
		if _, err := newLockerWith(f, runtime.GOARCH); err == nil || err.Error() != "這台機器不能用沙箱:landlock ABI 低於 3" {
			t.Errorf("err = %v", err)
		}
	}
	// seccomp 只有 amd64、arm64 的號碼表:其他架構建立時就回錯,不要建出每次呼叫都失敗的 runner
	if _, err := newLockerWith(func() (int, error) { return 10, nil }, "riscv64"); err == nil || err.Error() != "這台機器不能用沙箱:seccomp 不支援 riscv64" {
		t.Errorf("riscv64 err = %v", err)
	}
}

// rules 是純函式:每種 Effects 只開契約表上的項目,沒有規則涵蓋 / 與 /proc。
func TestSandboxLinuxRules(t *testing.T) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		t.Fatal(err)
	}
	echo, err := filepath.EvalSymlinks("/bin/echo")
	if err != nil {
		t.Fatal(err)
	}
	base := lockPlan{Self: self, Temp: "/T", Read: []string{"/R"}, Write: []string{"/W"}, Exec: []string{echo}}
	for _, eff := range allEffects() {
		for _, cov := range []string{"", "/COV"} {
			p := base
			p.Effects, p.CovDir = eff, cov
			got := map[string]uint64{}
			for _, r := range rules(p) {
				got[r.path] |= r.access
				if r.access&^llHandled != 0 || r.access == 0 {
					t.Errorf("%s:%s 的權限 %#x 不對", eff, r.path, r.access)
				}
				if r.path == "/" || r.path == "/proc" || strings.HasPrefix(r.path, "/proc/") {
					t.Errorf("%s:不該有 %s 的規則", eff, r.path)
				}
				if r.access&(llMakeChar|llMakeBlock|llMakeSock) != 0 {
					t.Errorf("%s:%s 可以建裝置檔或 socket 檔", eff, r.path)
				}
			}
			want := func(path string, access uint64) {
				t.Helper()
				if got[path] != access {
					t.Errorf("%s:%s = %#x,要 %#x", eff, path, got[path], access)
				}
			}
			want(self, llReadExec)
			fsx := eff != entity.EffectsNone
			if fsx {
				want("/R", llRead)
				want("/W", llRead|llWrite)
				want("/T", llRead|llWrite)
			} else {
				want("/R", 0)
				want("/W", 0)
				want("/T", 0)
			}
			if eff == entity.EffectsExec {
				want(echo, llReadExec)
				want("/dev/null", llReadFile|llWriteFile|llTruncate)
				want("/etc", llRead)
			} else {
				want(echo, 0)
				want("/dev/null", 0)
				want("/etc", 0)
			}
			if cov != "" {
				want("/COV", llRead|llWrite)
			} else {
				want("/COV", 0)
			}
			// 動態連結:ld.so 讀＋執行,函式庫只讀
			interps := []string{interp(self)}
			if eff == entity.EffectsExec {
				interps = append(interps, interp(echo))
			}
			dynamic := false
			for _, i := range interps {
				if i != "" {
					dynamic = true
					want(i, llReadExec)
				}
			}
			for _, d := range libPaths {
				if dynamic {
					want(d, llRead)
				} else {
					want(d, 0)
				}
			}
			// 只有執行檔本身、Policy.Exec、ld.so 有執行權
			for path, a := range got {
				if a&llExecute != 0 && path != self && path != echo && !slices.Contains(interps, path) {
					t.Errorf("%s:%s 不該有執行權", eff, path)
				}
			}
		}
	}
	// interp:不是 ELF、不存在都是空字串
	txt := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(txt, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if interp(txt) != "" || interp("/沒有這個檔") != "" {
		t.Error("非 ELF 要回空字串")
	}
	if i := interp(echo); i != "" && !strings.HasPrefix(i, "/") {
		t.Errorf("interp(%s) = %q", echo, i)
	}
	// PT_INTERP 是檔案內容,可能被改:只接受 libDirs 底下的一般檔案。把 echo 複本的 PT_INTERP 改成別的路徑(同長度、補 NUL)
	if ld := interp(echo); ld != "" {
		raw, err := os.ReadFile(echo)
		if err != nil {
			t.Fatal(err)
		}
		f, err := elf.Open(echo)
		if err != nil {
			t.Fatal(err)
		}
		var orig string
		for _, p := range f.Progs {
			if p.Type == elf.PT_INTERP {
				b := make([]byte, p.Filesz)
				_, _ = p.ReadAt(b, 0)
				orig = string(b)
			}
		}
		f.Close()
		dir := t.TempDir()
		for i, bad := range []string{"/", "/etc", "/etc/hostname", "/usr/lib/../../etc/passwd", "/tmp"} {
			if len(bad) >= len(orig) {
				t.Fatalf("%q 比原本的 PT_INTERP %q 長", bad, orig)
			}
			patched := strings.Replace(string(raw), orig, bad+strings.Repeat("\x00", len(orig)-len(bad)), 1)
			fake := filepath.Join(dir, fmt.Sprintf("fake%d", i))
			if err := os.WriteFile(fake, []byte(patched), 0o700); err != nil {
				t.Fatal(err)
			}
			if got := interp(fake); got != "" {
				t.Errorf("PT_INTERP %q 被接受成 %q", bad, got)
			}
			p := lockPlan{Effects: entity.EffectsExec, Self: self, Temp: "/T", Exec: []string{fake}}
			for _, r := range rules(p) {
				if (r.path == bad && r.access&llExecute != 0) || r.path == "/" {
					t.Errorf("PT_INTERP %q 拿到了規則 %v", bad, r)
				}
			}
		}
		if !strings.HasPrefix(ld, "/usr/lib/") && !strings.HasPrefix(ld, "/lib") {
			t.Errorf("interp(echo) = %q,要是解析後的真實路徑", ld)
		}
	}
	if e := stage2Env([]string{"A=1", "CUIRASS_SANDBOX=1", "B=2"}); !slices.Equal(e, []string{"A=1", "B=2", "CUIRASS_SANDBOX=2"}) {
		t.Errorf("stage2Env = %q", e)
	}
}

// Linux 連 socket 都開不了(seccomp):TCP、UDP、沒 connect 的 sendto、listen、AF_UNIX 一律 EPERM,父 process 收不到東西。
func TestSandboxLinuxBlocksNetwork(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	sock := filepath.Join(t.TempDir(), "s")
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ul.Close()
	got := make(chan string, 20)
	accept := func(l net.Listener, k string) {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
			got <- k
		}
	}
	go accept(ln, "tcp")
	go accept(ul, "unix")
	go func() {
		b := make([]byte, 16)
		for {
			if _, _, err := pc.ReadFrom(b); err != nil {
				return
			}
			got <- "udp"
		}
	}()
	args := map[string]any{"addr": ln.Addr().String(), "udp": pc.LocalAddr().String(), "path": sock}
	// 對照:不上鎖時全部成功,證明工具本身會連
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "net", entity.EffectsExec, args, deniedCtx())); c["dial"] != "" || c["udp"] != "" || c["sendto"] != "" || c["listen"] != "" || c["socket"] != "" {
		t.Fatalf("不上鎖時要連得上:%v", c)
	}
	if c := content(t, runWith(open, "unix", entity.EffectsExec, args, deniedCtx())); c["err"] != "" {
		t.Fatalf("不上鎖時要連得上 unix socket:%v", c)
	}
	for range 4 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("對照組沒連進來")
		}
	}
	r, _ := newLinuxTR(t, []string{"/bin/echo"})
	inside := deniedCtx()
	inside.WriteDirs = []string{filepath.Dir(sock)}
	for _, eff := range allEffects() {
		c := content(t, runWith(r, "net", eff, args, deniedCtx()))
		for _, k := range []string{"dial", "udp", "sendto", "listen", "socket"} {
			if !strings.Contains(c[k].(string), scDenied) {
				t.Errorf("%s:%s 沒被擋:%v", eff, k, c)
			}
		}
		if c := content(t, runWith(r, "unix", eff, args, inside)); !strings.Contains(c["err"].(string), scDenied) {
			t.Errorf("%s:unix socket 沒被擋:%v", eff, c)
		}
	}
	select {
	case k := <-got:
		t.Fatalf("上鎖的子 process 連進來了(%s)", k)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSandboxLinuxBlocksFS(t *testing.T) {
	rd, wd := realTemp(t), realTemp(t)
	if err := os.WriteFile(filepath.Join(rd, "f.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, nil)
	tc := deniedCtx()
	tc.ReadDirs, tc.WriteDirs = []string{rd}, []string{wd}
	read := map[string]any{"path": filepath.Join(rd, "f.txt")}

	// none:讀不到 ReadDirs,也寫不進 WriteDirs
	if c := content(t, runWith(r, "read", entity.EffectsNone, read, tc)); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("none 讀到了 ReadDirs:%v", c)
	}
	if c := content(t, runWith(r, "write", entity.EffectsNone, map[string]any{"path": filepath.Join(wd, "n.txt")}, tc)); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("none 寫進了 WriteDirs:%v", c)
	}
	// fs:讀得到、寫得進 WriteDirs,寫不進 ReadDirs
	if c := content(t, runWith(r, "read", entity.EffectsFS, read, tc)); c["err"] != "" || c["data"] != "hi" {
		t.Errorf("fs 讀不到 ReadDirs:%v", c)
	}
	if c := content(t, runWith(r, "write", entity.EffectsFS, map[string]any{"path": filepath.Join(wd, "g.txt")}, tc)); c["err"] != "" {
		t.Errorf("fs 寫不進 WriteDirs:%v", c)
	}
	if b, err := os.ReadFile(filepath.Join(wd, "g.txt")); err != nil || string(b) != "寫入" {
		t.Errorf("WriteDirs 裡沒有寫入的檔:%q %v", b, err)
	}
	if c := content(t, runWith(r, "write", entity.EffectsFS, map[string]any{"path": filepath.Join(rd, "h.txt")}, tc)); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("fs 寫進了 ReadDirs:%v", c)
	}
	if _, err := os.Stat(filepath.Join(rd, "h.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadDirs 多了檔:%v", err)
	}
	// fs 不能把開放範圍外的檔 hardlink 進 WriteDirs 再讀(landlock 的 REFER:跨目錄連結回 EXDEV)
	secret := filepath.Join(realTemp(t), "s.txt")
	if err := os.WriteFile(secret, []byte("秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := content(t, runWith(r, "link", entity.EffectsFS, map[string]any{"from": secret, "to": filepath.Join(wd, "l.txt")}, tc)); !strings.Contains(c["err"].(string), "cross-device link") {
		t.Errorf("fs 把外面的檔連進了 WriteDirs:%v", c)
	}
	if _, err := os.Stat(filepath.Join(wd, "l.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("WriteDirs 多了連結:%v", err)
	}
	// 系統檔、根目錄、父 process 的環境變數(/proc/<pid>/environ):誰都讀不到
	for _, eff := range allEffects() {
		for _, p := range []string{"/etc/hostname", "/", fmt.Sprintf("/proc/%d/environ", os.Getpid())} {
			if p == "/etc/hostname" && eff == entity.EffectsExec {
				continue // exec 能讀 /etc(被執行的程式常用的系統路徑)
			}
			if c := content(t, runWith(r, "read", eff, map[string]any{"path": p}, tc)); !strings.Contains(c["err"].(string), llDenied) {
				t.Errorf("%s 讀到了 %s:%v", eff, p, c)
			}
		}
	}
	// fs 沒給任何資料夾
	if c := content(t, runWith(r, "read", entity.EffectsFS, read, deniedCtx())); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("沒給資料夾的 fs 讀到了:%v", c)
	}
}

// fs、exec 工具能讀寫這次呼叫的暫存目錄(沒有 WriteDirs 時的工作目錄;exec 的 HOME、TMPDIR);none 不能。
func TestSandboxLinuxTempReadable(t *testing.T) {
	r, _ := newLinuxTR(t, nil)
	for _, eff := range []entity.Effects{entity.EffectsFS, entity.EffectsExec} {
		if c := content(t, runWith(r, "tmprw", eff, nil, deniedCtx())); c["err"] != "" || c["data"] != "暫存" {
			t.Errorf("%s 讀寫不了暫存目錄:%v", eff, c)
		}
	}
	if c := content(t, runWith(r, "tmprw", entity.EffectsNone, nil, deniedCtx())); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("none 寫進了暫存目錄:%v", c)
	}
}

func TestSandboxLinuxExec(t *testing.T) {
	echo, err := filepath.EvalSymlinks("/bin/echo") // 容器是 merged /usr:/usr/bin/echo
	if err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, []string{echo})
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv(echo, "hi"), deniedCtx())); c["err"] != "" || c["out"] != "hi\n" {
		t.Errorf("exec 執行清單內的程式失敗:%v", c)
	}
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/ls", "/"), deniedCtx())); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("exec 執行了清單外的 /bin/ls:%v", c)
	}
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsFS} {
		if c := content(t, runWith(r, "run", eff, argv(echo, "hi"), deniedCtx())); !strings.Contains(c["err"].(string), llDenied) {
			t.Errorf("%s 執行了程式:%v", eff, c)
		}
	}
}

// 執行檔在磁碟上被換掉:第一段跑的是 /proc/self/exe(舊 inode),r.self 指向別的檔。
// 規則要授權第一段實際在跑的檔,不然第二段的 execve 被擋,每次呼叫都 sandbox_crash。
func TestSandboxLinuxSelfReplaced(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(realTemp(t), "換過的執行檔")
	if err := os.WriteFile(other, b, 0o700); err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, nil)
	r.self = other
	if c := content(t, runWith(r, "init_socket", entity.EffectsNone, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
		t.Errorf("init 的 socket 沒被擋:%v", c)
	}
}

// landlock 不管 memfd 的執行:memfd_create 要被 seccomp 擋,才不能寫進 memfd 再 execveat 繞過 Policy.Exec。
func TestSandboxLinuxMemfdBlocked(t *testing.T) {
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "memfd", entity.EffectsExec, nil, deniedCtx())); c["err"] != "bad address" {
		t.Fatalf("對照:沒上鎖時要走到核心(EFAULT):%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		if c := content(t, runWith(r, "memfd", eff, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
			t.Errorf("%s:memfd_create 沒被擋:%v", eff, c)
		}
	}
}

// System V IPC、POSIX 訊息佇列沒有路徑,landlock 管不到;pidfd_getfd 能拿走同 UID process 的 fd:都要被 seccomp 擋。
func TestSandboxLinuxIPCBlocked(t *testing.T) {
	n := seccompArches[runtime.GOARCH].nr
	id, _, e := syscall.Syscall(uintptr(n["shmget"]), 0 /* IPC_PRIVATE */, 4096, 01000|0o600 /* IPC_CREAT */)
	if e != 0 {
		t.Fatalf("shmget:%v", e)
	}
	defer syscall.Syscall(uintptr(n["shmctl"]), id, 0 /* IPC_RMID */, 0)
	args := map[string]any{"shmid": float64(id)}
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "ipc", entity.EffectsNone, args, deniedCtx())); c["shmat"] != "" || c["mq"] != "bad address" || c["pidfd"] != "bad file descriptor" {
		t.Fatalf("對照:沒上鎖時要接得上父 process 的共享記憶體、其餘走到核心:%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		c := content(t, runWith(r, "ipc", eff, args, deniedCtx()))
		for _, k := range []string{"shmat", "mq", "pidfd"} {
			if !strings.Contains(c[k].(string), scDenied) {
				t.Errorf("%s:%s 沒被擋:%v", eff, k, c)
			}
		}
	}
}

// sched_set*、setpriority、ioprio_set 對父 process 與整個使用者被擋,對自己照常可用。
func TestSandboxLinuxSchedParentBlocked(t *testing.T) {
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "sched", entity.EffectsNone, nil, deniedCtx())); c["parent"] != "" || c["self"] != "" || !strings.Contains(c["user"].(string), "no such process") {
		t.Fatalf("對照:沒上鎖時用現值設父 process 要成功:%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		c := content(t, runWith(r, "sched", eff, nil, deniedCtx()))
		parent := c["parent"].(string)
		for _, name := range []string{"sched_setscheduler", "sched_setparam", "sched_setattr", "sched_setaffinity", "setpriority", "ioprio_set"} {
			if !strings.Contains(parent, name+":"+scDenied) {
				t.Errorf("%s:%s 對父 process 沒被擋:%v", eff, name, c)
			}
		}
		if strings.Contains(parent, "get") || c["self"] != "" || !strings.Contains(c["user"].(string), scDenied) {
			t.Errorf("%s:%v", eff, c)
		}
	}
}

// prlimit64 對別的 process(父 process)被擋,對自己(pid 0 或自己的 pid、Go 的 Setrlimit)照常可用。
func TestSandboxLinuxPrlimitParentBlocked(t *testing.T) {
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "prlimit", entity.EffectsNone, nil, deniedCtx())); c["parent"] != "" {
		t.Fatalf("對照:沒上鎖時讀父 process 的額度要成功:%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		c := content(t, runWith(r, "prlimit", eff, nil, deniedCtx()))
		if !strings.Contains(c["parent"].(string), scDenied) || c["zero"] != "" || c["pid"] != "" || c["set"] != "" {
			t.Errorf("%s:%v", eff, c)
		}
	}
}

// setsid、setpgid 被擋:被執行的程式逃不出群組,呼叫結束一起被殺。
func TestSandboxLinuxSetsidBlocked(t *testing.T) {
	var progs []string
	for _, p := range []string{"/bin/sh", "/usr/bin/setsid", "/bin/sleep", "/bin/true"} {
		rp, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		progs = append(progs, rp)
	}
	sh := progs[0]
	open, _ := newTR(t, progs)
	if c := content(t, runWith(open, "run", entity.EffectsExec, argv(sh, "-c", "setsid true"), deniedCtx())); c["err"] != "" {
		t.Fatalf("對照:沒上鎖時 setsid 要成功:%v", c)
	}
	if c := content(t, runWith(open, "setpgid", entity.EffectsNone, nil, deniedCtx())); c["err"] != "" {
		t.Fatalf("對照:沒上鎖時 setpgid 要成功:%v", c)
	}
	r, _ := newLinuxTR(t, progs)
	for _, eff := range allEffects() {
		if c := content(t, runWith(r, "setpgid", eff, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
			t.Errorf("%s:setpgid 沒被擋:%v", eff, c)
		}
	}
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv(sh, "-c", "setsid true"), deniedCtx())); c["err"] == "" || !strings.Contains(strings.ToLower(c["out"].(string)), scDenied) {
		t.Errorf("setsid 沒被擋:%v", c)
	}
	c := content(t, runWith(r, "run", entity.EffectsExec, argv(sh, "-c", "setsid sleep 30 >/dev/null 2>&1 & echo $!"), deniedCtx()))
	pid, err := strconv.Atoi(strings.TrimSpace(c["out"].(string)))
	if err != nil || c["err"] != "" {
		t.Fatalf("結果 = %v", c)
	}
	if !gone(pid, 2*time.Second) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("setsid 的背景程式 %d 還活著", pid)
	}
}

// 第二段整個 process 都在鎖裡,包括測試 binary 的 init。
func TestSandboxLinuxInitLocked(t *testing.T) {
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "init_socket", entity.EffectsNone, nil, deniedCtx())); c["err"] != "" {
		t.Fatalf("對照:沒上鎖時 init 開得了 socket:%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	if c := content(t, runWith(r, "init_socket", entity.EffectsNone, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
		t.Errorf("init 在鎖外:%v", c)
	}
}

// ABI ≥ 6:工具送不了 signal 給沙箱外的 process(包括父 process)。
func TestSandboxLinuxSignalScoped(t *testing.T) {
	if abi, err := landlockABI(); err != nil || abi < 6 {
		t.Skipf("landlock ABI %d 低於 6,沒有 signal 範圍限制(%v)", abi, err)
	}
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "kill_parent", entity.EffectsNone, nil, deniedCtx())); c["err"] != "" {
		t.Fatalf("對照:沒上鎖時送得到父 process:%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		if c := content(t, runWith(r, "kill_parent", eff, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
			t.Errorf("%s:送得到父 process:%v", eff, c)
		}
	}
}

// 被執行的程式拿不到 IPC 的 fd:寫 fd 4、讀 fd 3、經 /proc/<工具 pid>/fd 重開都失敗;
// 父 process 沒收到 x(收到的話通訊壞掉,結果會是 Failed)。
func TestSandboxLinuxIPCCloexec(t *testing.T) {
	sh, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, []string{sh})
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv(sh, "-c", "echo ok"), deniedCtx())); c["err"] != "" || c["out"] != "ok\n" {
		t.Fatalf("對照組 sh 跑不起來:%v", c)
	}
	// 結束碼非 0 之外還要看 sh 的錯誤訊息:fd 不存在是 Bad file descriptor,重開被拒是 Permission denied
	// (別的原因失敗,例如 /proc 沒掛,不算過)
	for script, why := range map[string]string{
		"echo x >&4": "bad file descriptor", "read l <&3": "bad file descriptor",
		"echo x > /proc/$PPID/fd/4": llDenied, "read l < /proc/$PPID/fd/3": llDenied,
	} {
		t.Run(script, func(t *testing.T) {
			// 重開成功的話 read 會卡住等父 process 送資料:限時,卡住就是 Failed(逾時)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res := r.Run(ctx, usecase.ToolRun{MemoryMB: 4096, Processes: 256, Agent: "ag", Def: entity.ToolDef{Name: "run", Effects: entity.EffectsExec}, Args: argv(sh, "-c", script), Ctx: deniedCtx(), Done: func() {}})
			if c := content(t, res); !strings.HasPrefix(c["err"].(string), "exit status ") || !strings.Contains(strings.ToLower(c["out"].(string)), why) {
				t.Errorf("要以非 0 結束、錯誤是 %s:%v", why, c)
			}
		})
	}
}

// 沒被鎖住的第二段:自我檢查沒過,非 0 結束,工具沒跑。判斷規則:兩項都要是預期的錯誤碼才算鎖住。
func TestSandboxLinuxSelfCheck(t *testing.T) {
	a := &recAudit{}
	r, err := newRunnerWith(unlockedLocker{}, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(realTemp(t), "ran")
	res := runWith(r, "write", entity.EffectsNone, map[string]any{"path": marker}, deniedCtx())
	if !res.Failed || res.Msg != "工具執行失敗" {
		t.Fatalf("結果 = %+v, %s", res, res.Content)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("工具跑了:%v", err)
	}
	if k := a.kinds(); !slices.Equal(k, []string{"sandbox_crash/write/ag"}) {
		t.Fatalf("稽核 = %v", k)
	}
	pathErr := &fs.PathError{Op: "open", Path: "/", Err: syscall.EACCES}
	for _, c := range []struct {
		sock, open error
		ok         bool
	}{
		{syscall.EPERM, pathErr, true},
		{nil, pathErr, false},                                // 只有 landlock:socket 開得了
		{syscall.EPERM, nil, false},                          // 只有 seccomp:根目錄讀得到
		{syscall.EACCES, pathErr, false},                     // socket 被別的機制擋,證明不了 seccomp
		{syscall.EPERM, syscall.ENOENT, false},               // 別的錯誤證明不了 landlock
		{syscall.EAFNOSUPPORT, syscall.EPERM, false},         // 兩個都錯
		{fmt.Errorf("包一層:%w", syscall.EPERM), pathErr, true}, // 包起來的錯誤照樣認
	} {
		if err := checkLocked(c.sock, c.open); (err == nil) != c.ok {
			t.Errorf("checkLocked(%v, %v) = %v", c.sock, c.open, err)
		}
	}
	// capability:三組都要是 0,capget 失敗也不算過
	for _, c := range []struct {
		caps capSets
		err  error
		ok   bool
	}{
		{capSets{}, nil, true},
		{capSets{eff: 1 << 19}, nil, false}, // CAP_SYS_PTRACE
		{capSets{perm: 1}, nil, false},
		{capSets{inh: 1 << 40}, nil, false}, // 高位那個 u32
		{capSets{}, syscall.EINVAL, false},
	} {
		if err := checkCaps(c.caps, c.err); (err == nil) != c.ok {
			t.Errorf("checkCaps(%+v, %v) = %v", c.caps, c.err, err)
		}
	}
}

// bpf 跑 seccomp filter(只認 filter 用到的指令),回 RET 的值。
func bpf(t *testing.T, f []syscall.SockFilter, nr, arch uint32, args ...uint32) uint32 {
	t.Helper()
	var acc uint32
	for pc := 0; pc < len(f); pc++ {
		in := f[pc]
		switch in.Code {
		case syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS:
			switch in.K {
			case 0:
				acc = nr
			case 4:
				acc = arch
			case 16, 24:
				acc = 0
				if i := int(in.K-16) / 8; i < len(args) {
					acc = args[i]
				}
			default:
				t.Fatalf("讀了 seccomp_data 的 offset %d", in.K)
			}
		case syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K:
			if acc == in.K {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		case syscall.BPF_JMP | syscall.BPF_JSET | syscall.BPF_K:
			if acc&in.K != 0 {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		case syscall.BPF_RET | syscall.BPF_K:
			return in.K
		default:
			t.Fatalf("不認得的指令 %#x", in.Code)
		}
	}
	t.Fatal("filter 沒有 RET")
	return 0
}

// wantMetadata:exec 以外的工具要被擋的中繼資料呼叫。
var wantMetadata = []string{"chmod", "fchmod", "fchmodat", "fchmodat2", "chown", "fchown", "lchown", "fchownat", "utime", "utimes", "futimesat", "utimensat",
	"setxattr", "lsetxattr", "fsetxattr", "setxattrat", "removexattr", "lremovexattr", "fremovexattr", "removexattrat", "file_setattr"}

// wantXattrRead:所有工具都回 EOPNOTSUPP 的讀延伸屬性呼叫。
var wantXattrRead = []string{"getxattr", "lgetxattr", "fgetxattr", "listxattr", "llistxattr", "flistxattr", "getxattrat", "listxattrat"}

// wantNr:兩張號碼表的預期值,對照核心 unistd(取自 golang.org/x/sys/unix 的 zsysnum_linux_*.go)。
// aarch64 沒有 chmod、chown、lchown、utime、utimes、futimesat 這些舊呼叫。
var wantNr = map[string]map[string]uint32{
	"amd64": {
		"socket": 41, "socketpair": 53, "io_uring_setup": 425, "memfd_create": 319, "ptrace": 101,
		"process_vm_readv": 310, "process_vm_writev": 311, "setsid": 112, "setpgid": 109,
		"unshare": 272, "setns": 308, "bpf": 321, "perf_event_open": 298, "userfaultfd": 323,
		"keyctl": 250, "add_key": 248, "request_key": 249, "clone": 56, "clone3": 435, "prlimit64": 302,
		"sched_setparam": 142, "sched_setscheduler": 144, "sched_setaffinity": 203, "sched_setattr": 314, "setpriority": 141, "ioprio_set": 251,
		"shmget": 29, "shmat": 30, "shmctl": 31, "shmdt": 67, "semget": 64, "semop": 65, "semctl": 66, "semtimedop": 220,
		"msgget": 68, "msgsnd": 69, "msgrcv": 70, "msgctl": 71, "mq_open": 240, "mq_unlink": 241, "mq_timedsend": 242,
		"mq_timedreceive": 243, "mq_notify": 244, "mq_getsetattr": 245, "pidfd_getfd": 438,
		"chmod": 90, "fchmod": 91, "fchmodat": 268, "fchmodat2": 452, "chown": 92, "fchown": 93, "lchown": 94, "fchownat": 260,
		"utime": 132, "utimes": 235, "futimesat": 261, "utimensat": 280, "setxattr": 188, "lsetxattr": 189, "fsetxattr": 190, "setxattrat": 463,
		"removexattr": 197, "lremovexattr": 198, "fremovexattr": 199, "removexattrat": 466, "file_setattr": 469,
		"inotify_add_watch": 254, "fanotify_init": 300, "fanotify_mark": 301, "getxattr": 191, "lgetxattr": 192, "fgetxattr": 193,
		"listxattr": 194, "llistxattr": 195, "flistxattr": 196, "getxattrat": 464, "listxattrat": 465,
	},
	"arm64": {
		"socket": 198, "socketpair": 199, "io_uring_setup": 425, "memfd_create": 279, "ptrace": 117,
		"process_vm_readv": 270, "process_vm_writev": 271, "setsid": 157, "setpgid": 154,
		"unshare": 97, "setns": 268, "bpf": 280, "perf_event_open": 241, "userfaultfd": 282,
		"keyctl": 219, "add_key": 217, "request_key": 218, "clone": 220, "clone3": 435, "prlimit64": 261,
		"sched_setparam": 118, "sched_setscheduler": 119, "sched_setaffinity": 122, "sched_setattr": 274, "setpriority": 140, "ioprio_set": 30,
		"shmget": 194, "shmat": 196, "shmctl": 195, "shmdt": 197, "semget": 190, "semop": 193, "semctl": 191, "semtimedop": 192,
		"msgget": 186, "msgsnd": 189, "msgrcv": 188, "msgctl": 187, "mq_open": 180, "mq_unlink": 181, "mq_timedsend": 182,
		"mq_timedreceive": 183, "mq_notify": 184, "mq_getsetattr": 185, "pidfd_getfd": 438,
		"fchmod": 52, "fchmodat": 53, "fchmodat2": 452, "fchown": 55, "fchownat": 54, "utimensat": 88,
		"setxattr": 5, "lsetxattr": 6, "fsetxattr": 7, "setxattrat": 463, "removexattr": 14, "lremovexattr": 15, "fremovexattr": 16, "removexattrat": 466, "file_setattr": 469,
		"inotify_add_watch": 27, "fanotify_init": 262, "fanotify_mark": 263, "getxattr": 8, "lgetxattr": 9, "fgetxattr": 10,
		"listxattr": 11, "llistxattr": 12, "flistxattr": 13, "getxattrat": 464, "listxattrat": 465,
	},
}

// 不需要 Linux 核心的純單元測試:兩張號碼表對照核心 unistd 的值(取自 golang.org/x/sys/unix 的
// zsysnum_linux_*.go),再用 BPF 直譯器跑兩個架構的 filter。amd64 沒辦法在本機實跑,只靠這個測試。
func TestSeccompSyscallTable(t *testing.T) {
	if len(seccompBlocked) != 39 || len(seccompArches) != 2 || !slices.Equal(seccompMetadata, wantMetadata) || !slices.Equal(seccompXattrRead, wantXattrRead) {
		t.Fatalf("擋清單 %v、架構 %d 個", seccompBlocked, len(seccompArches))
	}
	// Go 原始碼裡有 x/sys 的複本就逐一對照(容器、本機都有);沒有就只比上面的表
	vendored := map[string]map[string]uint32{}
	if root, err := exec.Command("go", "env", "GOROOT").Output(); err == nil {
		for arch := range wantNr {
			b, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(root)), "src/cmd/vendor/golang.org/x/sys/unix/zsysnum_linux_"+arch+".go"))
			if err != nil {
				continue
			}
			vendored[arch] = map[string]uint32{}
			for _, m := range regexp.MustCompile(`(?m)^\s+SYS_([A-Z0-9_]+)\s+=\s+(\d+)`).FindAllStringSubmatch(string(b), -1) {
				n, _ := strconv.Atoi(m[2])
				vendored[arch][strings.ToLower(m[1])] = uint32(n)
			}
		}
	}
	if len(vendored) != 2 {
		t.Log("找不到 Go 原始碼裡的 x/sys 號碼表,只比對寫死的值")
	}
	for arch, a := range seccompArches {
		if len(a.nr) != len(wantNr[arch]) {
			t.Errorf("%s:號碼表 %d 項,要 %d", arch, len(a.nr), len(wantNr[arch]))
		}
		// aarch64 只有 *at 版本:舊呼叫不在號碼表(filter 跳過),amd64 全部都要有
		for _, name := range seccompLegacy {
			if _, ok := a.nr[name]; ok != (arch == "amd64") {
				t.Errorf("%s:舊呼叫 %s 在號碼表裡 = %v", arch, name, ok)
			}
		}
		scoped := slices.Clone(seccompPidScoped)
		for _, w := range seccompWhoScoped {
			scoped = append(scoped, w.name)
		}
		for _, name := range append(append(append(append(slices.Clone(seccompBlocked), seccompMetadata...), seccompXattrRead...), "clone", "clone3"), scoped...) {
			if arch == "arm64" && slices.Contains(seccompLegacy, name) {
				continue
			}
			nr, ok := a.nr[name]
			if !ok || nr != wantNr[arch][name] {
				t.Errorf("%s:%s = %d,要 %d", arch, name, nr, wantNr[arch][name])
			}
			if v, ok := vendored[arch][name]; vendored[arch] != nil && (!ok || v != nr) {
				t.Errorf("%s:%s = %d,x/sys 是 %d", arch, name, nr, v)
			}
		}
	}
	// 本機架構另外對照 syscall 套件(兩個架構都有的名稱)
	native := seccompArches[runtime.GOARCH].nr
	for name, v := range map[string]uint32{
		"socket": syscall.SYS_SOCKET, "socketpair": syscall.SYS_SOCKETPAIR, "ptrace": syscall.SYS_PTRACE, "setsid": syscall.SYS_SETSID, "setpgid": syscall.SYS_SETPGID,
		"unshare": syscall.SYS_UNSHARE, "clone": syscall.SYS_CLONE, "prlimit64": syscall.SYS_PRLIMIT64, "sched_setparam": syscall.SYS_SCHED_SETPARAM, "sched_setscheduler": syscall.SYS_SCHED_SETSCHEDULER, "sched_setaffinity": syscall.SYS_SCHED_SETAFFINITY, "setpriority": syscall.SYS_SETPRIORITY, "ioprio_set": syscall.SYS_IOPRIO_SET, "keyctl": syscall.SYS_KEYCTL, "add_key": syscall.SYS_ADD_KEY, "request_key": syscall.SYS_REQUEST_KEY,
	} {
		if native[name] != v {
			t.Errorf("%s:%s = %d,syscall 套件是 %d", runtime.GOARCH, name, native[name], v)
		}
	}
	if auditArchX86_64 != 0xc000003e || auditArchAarch64 != 0xc00000b7 {
		t.Error("AUDIT_ARCH 常數不對")
	}

	eperm := uint32(seccompRetErrno | uint32(syscall.EPERM))
	for arch, a := range seccompArches {
		f := seccompFilter(a, 4242, entity.EffectsNone)
		other := uint32(auditArchAarch64)
		if arch == "arm64" {
			other = auditArchX86_64
		}
		for _, name := range seccompBlocked {
			if got := bpf(t, f, a.nr[name], a.audit, 0); got != eperm {
				t.Errorf("%s:%s → %#x,要 ERRNO(EPERM)", arch, name, got)
			}
		}
		// 讀延伸屬性:所有 Effects 都回 EOPNOTSUPP
		enotsup := uint32(seccompRetErrno | uint32(syscall.EOPNOTSUPP))
		for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsExec} {
			for _, name := range seccompXattrRead {
				if got := bpf(t, seccompFilter(a, 4242, eff), a.nr[name], a.audit, 0); got != enotsup {
					t.Errorf("%s:%s:%s → %#x,要 ERRNO(EOPNOTSUPP)", arch, eff, name, got)
				}
			}
		}
		// 中繼資料:exec 放行,其他 Effects 一律 EPERM
		for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsNetwork, entity.EffectsFSRead, entity.EffectsFSWrite, entity.EffectsFS, entity.EffectsExec} {
			want := eperm
			if eff == entity.EffectsExec {
				want = seccompRetAllow
			}
			fe := seccompFilter(a, 4242, eff)
			for _, name := range seccompMetadata {
				if nr, ok := a.nr[name]; ok {
					if got := bpf(t, fe, nr, a.audit, 0); got != want {
						t.Errorf("%s:%s:%s → %#x,要 %#x", arch, eff, name, got, want)
					}
				}
			}
		}
		// clone3 → ENOSYS(glibc 退回 clone);clone 不帶 namespace 旗標放行(Go runtime、fork 都用它),帶任一個 → EPERM;
		// 其他呼叫的參數不影響結果
		enosys := uint32(seccompRetErrno | uint32(syscall.ENOSYS))
		if got := bpf(t, f, a.nr["clone3"], a.audit, 0); got != enosys {
			t.Errorf("%s:clone3 → %#x,要 ERRNO(ENOSYS)", arch, got)
		}
		// prlimit64、sched_set*:pid(第一個參數)是 0 或自己 → ALLOW,其他 pid → EPERM
		for _, name := range seccompPidScoped {
			for pid, want := range map[uint32]uint32{0: seccompRetAllow, 4242: seccompRetAllow, 1: eperm, 4241: eperm} {
				if got := bpf(t, seccompFilter(a, 4242, entity.EffectsNone), a.nr[name], a.audit, pid); got != want {
					t.Errorf("%s:%s(%d) → %#x,要 %#x", arch, name, pid, got, want)
				}
			}
		}
		// setpriority(which=PRIO_PROCESS 0)、ioprio_set(which=IOPRIO_WHO_PROCESS 1):which 對、who(第二個參數)是 0 或自己 → ALLOW;
		// 其他 which(群組、整個使用者)一律 EPERM
		for _, w := range seccompWhoScoped {
			for args, want := range map[[2]uint32]uint32{
				{w.which, 0}: seccompRetAllow, {w.which, 4242}: seccompRetAllow, {w.which, 1}: eperm,
				{w.which + 1, 0}: eperm, {w.which + 2, 0}: eperm, {w.which + 1, 4242}: eperm,
			} {
				if got := bpf(t, seccompFilter(a, 4242, entity.EffectsNone), a.nr[w.name], a.audit, args[0], args[1]); got != want {
					t.Errorf("%s:%s(%d, %d) → %#x,要 %#x", arch, w.name, args[0], args[1], got, want)
				}
			}
		}
		threadFlags := uint32(syscall.CLONE_VM | syscall.CLONE_FS | syscall.CLONE_FILES | syscall.CLONE_SIGHAND | syscall.CLONE_THREAD | syscall.CLONE_SYSVSEM)
		for _, fl := range []uint32{0, threadFlags, uint32(syscall.SIGCHLD)} {
			if got := bpf(t, f, a.nr["clone"], a.audit, fl); got != seccompRetAllow {
				t.Errorf("%s:clone(%#x) → %#x,要 ALLOW", arch, fl, got)
			}
		}
		for _, fl := range []uint32{syscall.CLONE_NEWNS, 0x2000000, syscall.CLONE_NEWUTS, syscall.CLONE_NEWIPC, syscall.CLONE_NEWUSER, syscall.CLONE_NEWPID, syscall.CLONE_NEWNET} {
			if got := bpf(t, f, a.nr["clone"], a.audit, fl|uint32(syscall.SIGCHLD)); got != eperm {
				t.Errorf("%s:clone(%#x) → %#x,要 ERRNO(EPERM)", arch, fl, got)
			}
			if got := bpf(t, f, 0, a.audit, fl); got != seccompRetAllow {
				t.Errorf("%s:別的呼叫帶 %#x 參數 → %#x,要 ALLOW", arch, fl, got)
			}
		}
		// 不在清單的呼叫放行(read、write、execve 等;0..500 裡扣掉擋清單與 clone3)
		blocked := map[uint32]bool{a.nr["clone3"]: true}
		for _, name := range seccompPidScoped {
			blocked[a.nr[name]] = true
		}
		for _, w := range seccompWhoScoped {
			blocked[a.nr[w.name]] = true
		}
		for _, name := range append(slices.Clone(seccompBlocked), seccompXattrRead...) {
			blocked[a.nr[name]] = true
		}
		// exec 的 filter 只多放行中繼資料;其他呼叫兩種 filter 一樣
		fx := seccompFilter(a, 4242, entity.EffectsExec)
		meta := map[uint32]bool{}
		for _, name := range seccompMetadata {
			if nr, ok := a.nr[name]; ok {
				meta[nr] = true
			}
		}
		for nr := uint32(0); nr < 500; nr++ {
			if !blocked[nr] && !meta[nr] {
				if got := bpf(t, f, nr, a.audit, 0); got != seccompRetAllow {
					t.Fatalf("%s:%d → %#x,要 ALLOW", arch, nr, got)
				}
			}
			if !blocked[nr] {
				if got := bpf(t, fx, nr, a.audit, 0); got != seccompRetAllow {
					t.Fatalf("%s:exec:%d → %#x,要 ALLOW", arch, nr, got)
				}
			}
		}
		// 架構不對(含 32 位元入口)→ 殺掉
		for _, wrong := range []uint32{other, 0x40000003 /* i386 */, 0x40000028 /* arm */, 0} {
			if got := bpf(t, f, a.nr["socket"], wrong, 0); got != seccompRetKillProcess {
				t.Errorf("%s:架構 %#x → %#x,要 KILL_PROCESS", arch, wrong, got)
			}
		}
		// x32 位元檢查只在 amd64
		hasJset := slices.ContainsFunc(f, func(in syscall.SockFilter) bool {
			return in.Code == syscall.BPF_JMP|syscall.BPF_JSET|syscall.BPF_K && in.K == x32SyscallBit
		})
		x32 := bpf(t, f, x32SyscallBit|0 /* x32 read */, a.audit, 0)
		switch arch {
		case "amd64":
			if !hasJset || x32 != eperm || bpf(t, f, x32SyscallBit|41, a.audit, 0) != eperm {
				t.Errorf("amd64:x32 入口要回 EPERM(jset %v, %#x)", hasJset, x32)
			}
		case "arm64":
			if hasJset || x32 != seccompRetAllow {
				t.Errorf("arm64 不該有 x32 檢查(jset %v, %#x)", hasJset, x32)
			}
		}
	}
}

// 規則真的加得進核心(只建 ruleset,不 restrict_self,不影響測試 process):packed 結構、檔案只留檔案權限、
// 不存在的路徑跳過、ABI ≥ 6 帶 signal 範圍。
func TestLandlockRuleset(t *testing.T) {
	abi, err := landlockABI()
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	echo, _ := filepath.EvalSymlinks("/bin/echo")
	d := realTemp(t)
	p := lockPlan{Effects: entity.EffectsExec, Self: self, Temp: d, Read: []string{d}, Write: []string{d, "/沒有這個資料夾"}, Exec: []string{echo}, CovDir: d}
	for _, v := range []int{3, abi} {
		fd, err := landlockRuleset(rules(p), v)
		if err != nil {
			t.Fatalf("ABI %d:%v", v, err)
		}
		syscall.Close(fd)
	}
	// 檔案帶資料夾才有的權限,核心回 EINVAL:landlockAddFile 要先遮掉
	fd, err := landlockRuleset(nil, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	pf, err := syscall.Open(echo, oPath|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pf)
	if err := landlockAddPath(fd, pf, llRead); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("檔案加 READ_DIR = %v,要 EINVAL", err)
	}
	if err := landlockAddFile(fd, llRule{echo, llRead}); err != nil {
		t.Errorf("landlockAddFile 要遮掉資料夾權限:%v", err)
	}
	if err := landlockAddFile(fd, llRule{echo, llReadDir}); err != nil {
		t.Errorf("遮完是 0 要跳過:%v", err)
	}
	// 權限超出 handled → 錯誤往上回
	if _, err := landlockRuleset([]llRule{{d, llTruncate << 1}}, 3); err == nil {
		t.Error("超出 handled 的權限要回錯")
	}
}

// ld.so 要有執行權(核心以 exec 模式開 PT_INTERP,landlock 檢查 EXECUTE;拿掉的話動態連結的 binary 連第二段都進不去),
// 所以 `ld.so <讀得到的 ELF>` 擋不住:這個測試釘住實際行為。照 ld.so 跑起來的程式仍在同一個 landlock 與 seccomp 裡,
// 能做的事工具本身(任意 Go 程式碼,也能 mmap PROT_EXEC)本來就能做;讀不到的 ELF 也跑不了。
func TestSandboxLinuxLdsoRunsReadableELF(t *testing.T) {
	echo, err := filepath.EvalSymlinks("/bin/echo")
	if err != nil {
		t.Fatal(err)
	}
	ld := interp(echo)
	if ld == "" {
		t.Skip("/bin/echo 是靜態連結,沒有 ld.so")
	}
	wd := realTemp(t)
	for _, name := range []string{"echo", "cat"} {
		b, err := os.ReadFile("/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wd, name), b, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(realTemp(t), "s.txt")
	if err := os.WriteFile(secret, []byte("秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, []string{echo})
	tc := deniedCtx()
	tc.WriteDirs = []string{wd}
	run := func(a ...string) map[string]any {
		t.Helper()
		return content(t, runWith(r, "run", entity.EffectsExec, argv(a...), tc))
	}
	// 直接執行 WriteDirs 裡的 ELF:沒有執行權
	if c := run(filepath.Join(wd, "echo"), "hi"); !strings.Contains(c["err"].(string), llDenied) {
		t.Errorf("直接執行了 WriteDirs 裡的程式:%v", c)
	}
	// 經 ld.so 跑得起來(已知限制,契約寫明)
	if c := run(ld, filepath.Join(wd, "echo"), "hi"); c["err"] != "" || c["out"] != "hi\n" {
		t.Errorf("經 ld.so 的行為變了,契約要跟著改:%v", c)
	}
	// 跑起來的程式仍在鎖裡:讀不到開放範圍外的檔
	if c := run(ld, filepath.Join(wd, "cat"), secret); c["err"] == "" || !strings.Contains(strings.ToLower(c["out"].(string)), llDenied) {
		t.Errorf("經 ld.so 跑的程式出了鎖:%v", c)
	}
	// 讀不到的 ELF(/bin/ls 不在讀取範圍)經 ld.so 也跑不了
	if c := run(ld, "/bin/ls", "/"); c["err"] == "" || !strings.Contains(strings.ToLower(c["out"].(string)), llDenied) {
		t.Errorf("經 ld.so 跑了讀不到的 /bin/ls:%v", c)
	}
}

// 第一段丟掉所有 capability:root(甚至有 CAP_SYS_PTRACE)跑的工具,第二段也是 0。
// 非 root 時對照組本來就是 0,只驗上鎖後是 0;mise run test:linux-root 以 root 加 SYS_PTRACE 跑才驗得到差別。
func TestSandboxLinuxDropsCaps(t *testing.T) {
	if os.Geteuid() == 0 {
		open, _ := newTR(t, nil)
		if c := content(t, runWith(open, "capget", entity.EffectsNone, nil, deniedCtx())); c["err"] != "" || c["caps"] == "0/0/0" {
			t.Fatalf("對照:root 沒上鎖時要有 capability:%v", c)
		}
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		if c := content(t, runWith(r, "capget", eff, nil, deniedCtx())); c["err"] != "" || c["caps"] != "0/0/0" {
			t.Errorf("%s:上鎖後還有 capability:%v", eff, c)
		}
	}
}

// 建 namespace 被 seccomp 擋:多執行緒的 Go process 開 user namespace,沒上鎖時核心回 EINVAL,上鎖後 seccomp 先回 EPERM。
func TestSandboxLinuxNamespacesBlocked(t *testing.T) {
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "unshare", entity.EffectsNone, nil, deniedCtx())); c["err"] != "invalid argument" {
		t.Fatalf("對照:沒上鎖時要走到核心(EINVAL):%v", c)
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range allEffects() {
		if c := content(t, runWith(r, "unshare", eff, nil, deniedCtx())); !strings.Contains(c["err"].(string), scDenied) {
			t.Errorf("%s:unshare 沒被擋:%v", eff, c)
		}
	}
}

// capDropAll 在測試 process 裡實跑:capability 是每條執行緒各自的,在鎖住、不解鎖的執行緒上丟掉,
// goroutine 結束時 runtime 會丟掉那條執行緒,不影響其他測試(root 跑 test:linux-root 時也一樣)。
func TestCapDropAll(t *testing.T) {
	type result struct {
		caps capSets
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread() // 不解鎖:這條執行緒的 capability 已丟掉
		err := capDropAll()
		c, cerr := capGet()
		ch <- result{c, errors.Join(err, cerr)}
	}()
	r := <-ch
	if err := checkCaps(r.caps, r.err); err != nil {
		t.Fatal(err)
	}
}

// 帶執行權的規則只能指向一般檔案:Policy.Exec 的檔在 WriteDirs 裡時,工具能刪掉它、換成資料夾,
// 下次呼叫資料夾規則會帶遞迴的執行權,寫進去的檔就能直接執行。要 fail closed。
func TestLandlockExecRuleNeedsRegularFile(t *testing.T) {
	fd, err := landlockRuleset(nil, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	d := realTemp(t)
	if err := landlockAddFile(fd, llRule{d, llReadExec}); err == nil {
		t.Error("資料夾帶執行權的規則要回錯")
	}
	if err := landlockAddFile(fd, llRule{d, llRead}); err != nil {
		t.Errorf("資料夾不帶執行權照常:%v", err)
	}
	echo, _ := filepath.EvalSymlinks("/bin/echo")
	if err := landlockAddFile(fd, llRule{echo, llReadExec}); err != nil {
		t.Errorf("一般檔案帶執行權照常:%v", err)
	}
}

// 中繼資料:landlock 不管 chmod、chown、utimensat、setxattr,seccomp 看不到路徑,所以 exec 以外的工具整組擋。
// 情境:工具把開放範圍外的稽核檔 chmod 0,之後每一筆稽核都寫不進去。exec 工具照常可用(契約的已知限制)。
func TestSandboxLinuxMetadataBlocked(t *testing.T) {
	p := filepath.Join(realTemp(t), "audit.log")
	t0 := time.Unix(1.5e9, 0)
	reset := func() {
		t.Helper()
		_ = os.Chmod(p, 0o600) // 上一輪可能被改成 0
		err := os.WriteFile(p, []byte("x"), 0o600)
		if err == nil {
			err = os.Chtimes(p, t0, t0)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	unchanged := func() bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().Perm() == 0o600 && fi.ModTime().Equal(t0)
	}
	args := map[string]any{"path": p}
	sweepNotDenied := func(eff entity.Effects, c map[string]any) {
		t.Helper()
		for name, v := range c["sweep"].(map[string]any) {
			if strings.Contains(v.(string), scDenied) || v == "" {
				t.Errorf("%s:%s 應走到核心(不合法的參數):%q", eff, name, v)
			}
		}
	}
	// 對照:沒上鎖時真的改得到
	reset()
	open, _ := newTR(t, nil)
	c := content(t, runWith(open, "meta", entity.EffectsNone, args, deniedCtx()))
	if c["chmod"] != "" || c["chtimes"] != "" || c["chown"] != "" || unchanged() {
		t.Fatalf("對照:沒上鎖時要改得到:%v", c)
	}
	sweepNotDenied("對照", c)
	r, _ := newLinuxTR(t, nil)
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsNetwork, entity.EffectsFSRead, entity.EffectsFSWrite, entity.EffectsFS, entity.EffectsExec} {
		reset()
		c := content(t, runWith(r, "meta", eff, args, deniedCtx()))
		if eff == entity.EffectsExec {
			if c["chmod"] != "" || c["chtimes"] != "" || unchanged() {
				t.Errorf("exec:中繼資料呼叫要照常可用:%v", c)
			}
			sweepNotDenied(eff, c)
			continue
		}
		for _, k := range []string{"chmod", "chtimes", "chown", "setxattr", "fchmodat2"} {
			if !strings.Contains(c[k].(string), scDenied) {
				t.Errorf("%s:%s 沒被擋:%v", eff, k, c[k])
			}
		}
		sweep := c["sweep"].(map[string]any)
		for _, name := range wantMetadata {
			if _, ok := wantNr[runtime.GOARCH][name]; ok && !strings.Contains(fmt.Sprint(sweep[name]), scDenied) {
				t.Errorf("%s:%s 沒被擋:%v", eff, name, sweep[name])
			}
		}
		if !unchanged() {
			t.Errorf("%s:檔案的權限或時間被改了", eff)
		}
	}
}

// exec 工具執行的常見程式在新的 seccomp 規則下照常可用:cp -p、tar -x 會改權限與時間,ls -l 會讀延伸屬性(ACL、SELinux),
// git init 會建檔、改權限。結束狀態 0 而且沒有錯誤訊息。(git commit 寫物件要讀 /dev/urandom,exec 工具讀不到,
// 跟這裡的規則無關。)
func TestSandboxLinuxExecCommonTools(t *testing.T) {
	var progs []string
	for _, n := range []string{"/bin/ls", "/bin/cp", "/bin/tar", "/usr/bin/git"} {
		p, err := filepath.EvalSymlinks(n)
		if err != nil {
			if n == "/usr/bin/git" {
				t.Log("沒有 git,跳過")
				continue
			}
			t.Fatal(err)
		}
		progs = append(progs, p)
	}
	wd := realTemp(t)
	src := filepath.Join(wd, "src")
	t0 := time.Unix(1e9, 0)
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("內容"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "a.txt"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(src, "a.txt"), t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wd, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	r, _ := newLinuxTR(t, progs)
	tc := deniedCtx()
	tc.WriteDirs = []string{wd} // 工作目錄
	run := func(a ...string) string {
		t.Helper()
		c := content(t, runWith(r, "run", entity.EffectsExec, argv(a...), tc))
		if c["err"] != "" {
			t.Errorf("%v:%v %q", a, c["err"], c["out"])
		}
		return c["out"].(string)
	}
	if out := run(progs[0], "-l", "src"); !strings.Contains(out, "a.txt") || strings.Contains(out, "ls:") {
		t.Errorf("ls -l:%q", out)
	}
	if out := run(progs[1], "-p", "src/a.txt", "b.txt"); out != "" {
		t.Errorf("cp -p:%q", out)
	}
	if out := run(progs[2], "-cf", "a.tar", "src"); out != "" {
		t.Errorf("tar -c:%q", out)
	}
	if out := run(progs[2], "-xpf", "a.tar", "-C", "x"); out != "" {
		t.Errorf("tar -x:%q", out)
	}
	for _, f := range []string{"b.txt", "x/src/a.txt"} {
		fi, err := os.Stat(filepath.Join(wd, f))
		if err != nil || fi.Mode().Perm() != 0o640 || !fi.ModTime().Equal(t0) {
			t.Errorf("%s 沒保留權限與時間:%v %v", f, fi, err)
		}
	}
	if len(progs) == 4 {
		if out := run(progs[3], "init", "-q", "repo"); out != "" {
			t.Errorf("git init:%q", out)
		}
		if out := run(progs[3], "-C", "repo", "status", "--porcelain"); out != "" {
			t.Errorf("git status:%q", out)
		}
	}
}

// 觀察開放範圍外的路徑:inotify 收得到檔名、getxattr 讀得到 user.* 的值,所有工具(包括 exec)都擋;
// 讀延伸屬性回 EOPNOTSUPP(程式當成不支援)。stat、readlink 擋不了(契約的已知限制),這裡釘住實際行為。
func TestSandboxLinuxObserveBlocked(t *testing.T) {
	dir := realTemp(t) // 開放範圍外,例如 ~/.ssh
	file, link := filepath.Join(dir, "id_ed25519"), filepath.Join(dir, "l")
	if err := os.WriteFile(file, []byte("秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("目標", link); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"dir": dir, "file": file, "link": link}
	const notSup = "operation not supported"
	open, _ := newTR(t, nil)
	c := content(t, runWith(open, "observe", entity.EffectsNone, args, deniedCtx()))
	if c["inotify"] != "" {
		t.Fatalf("對照:沒上鎖時 inotify 要加得上:%v", c)
	}
	for name, v := range c["sweep"].(map[string]any) {
		if v == "" || strings.Contains(v.(string), scDenied) || v == notSup {
			t.Fatalf("對照:%s 要走到核心:%q", name, v)
		}
	}
	r, _ := newLinuxTR(t, nil)
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsNetwork, entity.EffectsFSRead, entity.EffectsFSWrite, entity.EffectsFS, entity.EffectsExec} {
		c := content(t, runWith(r, "observe", eff, args, deniedCtx()))
		if !strings.Contains(c["inotify"].(string), scDenied) {
			t.Errorf("%s:inotify_add_watch 沒被擋:%v", eff, c["inotify"])
		}
		if c["getxattr"] != notSup || c["listxattr"] != notSup {
			t.Errorf("%s:讀延伸屬性要回 EOPNOTSUPP:%v %v", eff, c["getxattr"], c["listxattr"])
		}
		for name, v := range c["sweep"].(map[string]any) {
			want := scDenied
			if slices.Contains(wantXattrRead, name) {
				want = notSup
			}
			if v != want {
				t.Errorf("%s:%s = %q,要 %q", eff, name, v, want)
			}
		}
		if c["stat"] != "" || c["readlink"] != "目標" {
			t.Errorf("%s:stat、readlink 不擋(已知限制),行為變了:%v", eff, c)
		}
	}
}
