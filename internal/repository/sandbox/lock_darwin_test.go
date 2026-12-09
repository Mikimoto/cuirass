//go:build test && cuirass_internal_test && darwin

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// newDarwinTR 用真的 sandbox-exec locker;子 process 不帶 nolock,會上鎖、做自我檢查。
func newDarwinTR(t *testing.T, exec []string) (*runner, *recAudit) {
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

const denied = "operation not permitted"

func TestSandboxDarwinNewLocker(t *testing.T) {
	if _, err := newLocker(); err != nil {
		t.Fatalf("這台 macOS 要能用 sandbox-exec:%v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, err = newLockerAt(filepath.Join(t.TempDir(), "沒有這個檔"), self)
	if err == nil || err.Error() != "這台機器不能用沙箱:sandbox-exec 無法執行" {
		t.Fatalf("err = %v", err)
	}
}

// 建好 locker 之後執行檔被 rename 換掉(部署了別版):command 回錯,runner 記 sandbox_spawn_failed,不啟動別版的 binary。
func TestSandboxDarwinSelfReplaced(t *testing.T) {
	dir := realTemp(t)
	self, other := filepath.Join(dir, "self"), filepath.Join(dir, "other")
	for _, p := range []string{self, other} {
		if err := os.WriteFile(p, []byte(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	lk, err := newLockerAt(sandboxExec, self)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := lk.command(self, nil, lockPlan{Self: self}); err != nil {
		t.Fatalf("還沒換掉就回錯:%v", err)
	}
	if err := os.Rename(other, self); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lk.command(self, nil, lockPlan{Self: self}); err == nil {
		t.Fatal("執行檔換掉了還組出指令")
	}
	a := &recAudit{}
	r, err := newRunnerWith(lk, nil, a)
	if err != nil {
		t.Fatal(err)
	}
	r.self = self
	if res := runWith(r, "ok", entity.EffectsNone, nil, deniedCtx()); !res.Failed {
		t.Fatalf("結果 = %+v", res)
	}
	if k := a.kinds(); !slices.Equal(k, []string{"sandbox_spawn_failed/ok/ag"}) {
		t.Fatalf("稽核 = %v", k)
	}
}

// profile 不能有不帶 filter 的 allow(SBPL 裡那等於全部允許);路徑只以 -D 參數傳入。
func TestSandboxDarwinProfile(t *testing.T) {
	bare := regexp.MustCompile(`\(allow [a-z*-]+\)`)
	odd := `/x/a"b)c (allow default)`
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsFS, entity.EffectsExec} {
		for _, p := range []lockPlan{
			{Effects: eff, Self: "/SELFPATH", Temp: "/TMPPATH"},
			{Effects: eff, Self: "/SELFPATH", Temp: "/TMPPATH", Read: []string{odd}, Write: []string{odd}, Exec: []string{odd}, CovDir: odd},
		} {
			prof, defs := profile(p)
			for _, m := range bare.FindAllString(prof, -1) {
				if m != "(allow sysctl-read)" && m != "(allow process-fork)" {
					t.Errorf("%s:不帶 filter 的 allow %s", eff, m)
				}
			}
			if strings.Contains(prof, odd) || strings.Contains(prof, "PATH") {
				t.Errorf("%s:路徑拼進了 profile:\n%s", eff, prof)
			}
			if !strings.HasPrefix(prof, "(version 1)\n(deny default)\n") || !strings.HasSuffix(prof, "(deny network*)\n(deny file-read* (literal \"/Users\"))") {
				t.Errorf("%s:profile 頭尾不對:\n%s", eff, prof)
			}
			want := []string{"-D", "SELF=/SELFPATH"}
			if eff != entity.EffectsNone {
				want = append(want, "-D", "TMP=/TMPPATH")
			}
			if len(defs) < len(want) || !slices.Equal(defs[:len(want)], want) {
				t.Errorf("%s:參數 = %q", eff, defs)
			}
			if len(p.Read) > 0 && eff != entity.EffectsNone && !slices.Contains(defs, "R0="+odd) {
				t.Errorf("%s:參數 = %q", eff, defs)
			}
		}
	}
}

// macOS 的沙箱不管 socket() 本身(AF_INET 開得起來,見契約),擋的是連線、送封包(含沒 connect 的 sendto)、bind。
func TestSandboxDarwinBlocksNetwork(t *testing.T) {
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
	got := make(chan string, 20)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			got <- "tcp"
		}
	}()
	go func() {
		b := make([]byte, 16)
		for {
			if _, _, err := pc.ReadFrom(b); err != nil {
				return
			}
			got <- "udp"
		}
	}()
	args := map[string]any{"addr": ln.Addr().String(), "udp": pc.LocalAddr().String()}
	// 對照:不上鎖時全部成功,證明工具本身會連
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "net", entity.EffectsExec, args, deniedCtx())); c["dial"] != "" || c["udp"] != "" || c["sendto"] != "" || c["listen"] != "" {
		t.Fatalf("不上鎖時要連得上:%v", c)
	}
	for range 3 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("對照組沒連進來")
		}
	}
	r, _ := newDarwinTR(t, []string{"/bin/echo"})
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsFS, entity.EffectsExec} {
		c := content(t, runWith(r, "net", eff, args, deniedCtx()))
		for _, k := range []string{"dial", "udp", "sendto", "listen"} {
			if !strings.Contains(c[k].(string), denied) {
				t.Errorf("%s:%s 沒被擋:%v", eff, k, c)
			}
		}
	}
	select {
	case k := <-got:
		t.Fatalf("上鎖的子 process 連進來了(%s)", k)
	case <-time.After(200 * time.Millisecond):
	}
}

// AF_UNIX 的 connect 也要被擋:本機 daemon 的 socket(例如 docker.sock)是最實際的逃逸路徑。
// socket 檔放在開放範圍外,也放在 WriteDirs 裡:後者證明擋法來自 network*,不是檔案權限。
func TestSandboxDarwinBlocksUnixSocket(t *testing.T) {
	d, err := os.MkdirTemp("/tmp", "cs") // sockaddr_un 路徑上限 104 bytes:t.TempDir() 太長
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	if d, err = filepath.EvalSymlinks(d); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(d, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan struct{}, 20)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			got <- struct{}{}
		}
	}()
	args := map[string]any{"path": sock}
	open, _ := newTR(t, nil)
	if c := content(t, runWith(open, "unix", entity.EffectsNone, args, deniedCtx())); c["err"] != "" {
		t.Fatalf("不上鎖時要連得上:%v", c)
	}
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("對照組沒連進來")
	}
	r, _ := newDarwinTR(t, nil)
	inside := deniedCtx()
	inside.WriteDirs = []string{d}
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsFS, entity.EffectsExec} {
		for name, tc := range map[string]entity.ToolCtx{"範圍外": deniedCtx(), "WriteDirs 裡": inside} {
			if c := content(t, runWith(r, "unix", eff, args, tc)); !strings.Contains(c["err"].(string), denied) {
				t.Errorf("%s/%s:unix socket 沒被擋:%v", eff, name, c)
			}
		}
	}
	select {
	case <-got:
		t.Fatal("上鎖的子 process 連進來了")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSandboxDarwinBlocksFS(t *testing.T) {
	rd, wd := realTemp(t), realTemp(t)
	if err := os.WriteFile(filepath.Join(rd, "f.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := newDarwinTR(t, nil)
	tc := deniedCtx()
	tc.ReadDirs, tc.WriteDirs = []string{rd}, []string{wd}
	read := map[string]any{"path": filepath.Join(rd, "f.txt")}

	// none:讀不到 ReadDirs,也寫不進 WriteDirs
	if c := content(t, runWith(r, "read", entity.EffectsNone, read, tc)); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("none 讀到了 ReadDirs:%v", c)
	}
	if c := content(t, runWith(r, "write", entity.EffectsNone, map[string]any{"path": filepath.Join(wd, "n.txt")}, tc)); !strings.Contains(c["err"].(string), denied) {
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
	if c := content(t, runWith(r, "write", entity.EffectsFS, map[string]any{"path": filepath.Join(rd, "h.txt")}, tc)); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("fs 寫進了 ReadDirs:%v", c)
	}
	if _, err := os.Stat(filepath.Join(rd, "h.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadDirs 多了檔:%v", err)
	}
	// fs 不能把開放範圍外的檔 hardlink 進 WriteDirs 再讀
	secret := filepath.Join(realTemp(t), "s.txt")
	if err := os.WriteFile(secret, []byte("秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := content(t, runWith(r, "link", entity.EffectsFS, map[string]any{"from": secret, "to": filepath.Join(wd, "l.txt")}, tc)); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("fs 把外面的檔連進了 WriteDirs:%v", c)
	}
	// fs 沒給任何資料夾:沒有 filter 的規則不能變成全部允許
	if c := content(t, runWith(r, "read", entity.EffectsFS, read, deniedCtx())); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("沒給資料夾的 fs 讀到了:%v", c)
	}
}

func TestSandboxDarwinExec(t *testing.T) {
	r, _ := newDarwinTR(t, []string{"/bin/echo"})
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/echo", "hi"), deniedCtx())); c["err"] != "" || c["out"] != "hi\n" {
		t.Errorf("exec 執行清單內的程式失敗:%v", c)
	}
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/ls", "/"), deniedCtx())); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("exec 執行了清單外的 /bin/ls:%v", c)
	}
	for _, eff := range []entity.Effects{entity.EffectsNone, entity.EffectsFS} {
		if c := content(t, runWith(r, "run", eff, argv("/bin/echo", "hi"), deniedCtx())); !strings.Contains(c["err"].(string), denied) {
			t.Errorf("%s 執行了程式:%v", eff, c)
		}
	}
	// 被執行的程式再開的程式也檢查:/bin/sh 要 exec 真正的 shell,沒列就失敗
	r, _ = newDarwinTR(t, []string{"/bin/sh"})
	// sh 轉接程式 exec 真正的 shell 被拒:結束碼非 0,錯誤訊息印在輸出
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/sh", "-c", "echo hi"), deniedCtx())); c["err"] == "" || !strings.Contains(strings.ToLower(c["out"].(string)), denied) {
		t.Errorf("沒列真正的 shell 也跑起來了:%v", c)
	}
}

// ReadDirs、WriteDirs 經過符號連結(/tmp、自己建的連結)也照真實路徑開放;名稱含 " 與 ) 也不會拼壞 profile。
func TestSandboxDarwinSymlinkDirs(t *testing.T) {
	// 不用 t.TempDir():設了 GOTMPDIR 就不一定經過系統連結。macOS 的 /tmp 本身是符號連結
	base, err := os.MkdirTemp("/tmp", "cuirass-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	if real, err := filepath.EvalSymlinks(base); err != nil || real == base {
		t.Fatalf("%s 沒有經過系統連結(%s, %v),測不到", base, real, err)
	}
	rreal, wreal := filepath.Join(base, `r"a)b`), filepath.Join(base, `w"(allow default)`)
	for _, d := range []string{rreal, wreal} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rreal, "f.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	rlink, wlink := filepath.Join(base, "rlink"), filepath.Join(base, "wlink")
	if err := os.Symlink(rreal, rlink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(wreal, wlink); err != nil {
		t.Fatal(err)
	}
	r, _ := newDarwinTR(t, nil)
	tc := deniedCtx()
	tc.ReadDirs, tc.WriteDirs = []string{rlink}, []string{wlink}
	// 工具用沒解析的 /tmp/... 路徑(經過系統的 /tmp 連結)也打得開;經過自己建的連結的路徑見契約的限制
	if c := content(t, runWith(r, "read", entity.EffectsFS, map[string]any{"path": filepath.Join(rreal, "f.txt")}, tc)); c["err"] != "" || c["data"] != "hi" {
		t.Errorf("讀不到連結指向的 ReadDirs:%v", c)
	}
	if c := content(t, runWith(r, "write", entity.EffectsFS, map[string]any{"path": filepath.Join(wreal, "g.txt")}, tc)); c["err"] != "" {
		t.Errorf("寫不進連結指向的 WriteDirs:%v", c)
	}
	if _, err := os.Stat(filepath.Join(wreal, "g.txt")); err != nil {
		t.Errorf("WriteDirs 裡沒有寫入的檔:%v", err)
	}
	// 拼字串的話 `(allow default)` 會變成規則:base 底下別的檔要讀不到
	other := filepath.Join(base, "other.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := content(t, runWith(r, "read", entity.EffectsFS, map[string]any{"path": other}, tc)); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("讀到了沒開放的檔:%v", c)
	}
}

// darwinShell:macOS 的 /bin/sh 只是轉接,照 /private/var/select/sh 再 exec 真正的 shell,兩個都要列進 Policy.Exec。
func darwinShell(t *testing.T) []string {
	t.Helper()
	sh, err := filepath.EvalSymlinks("/private/var/select/sh")
	if err != nil {
		t.Fatal(err)
	}
	return []string{"/bin/sh", sh}
}

func TestSandboxDarwinKillsLeftovers(t *testing.T) {
	r, _ := newDarwinTR(t, append(darwinShell(t), "/bin/sleep"))
	res := runWith(r, "leftover", entity.EffectsExec, nil, deniedCtx())
	var pid int
	if _, err := fmt.Sscan(string(res.Content), &pid); err != nil || res.Failed || pid <= 0 {
		t.Fatalf("結果 = %+v, %s", res, res.Content)
	}
	if !gone(pid, 2*time.Second) {
		t.Fatalf("背景程式 %d 還活著", pid)
	}
}

// 被執行的程式拿不到 IPC 的 fd:寫 fd 4、讀 fd 3 都失敗;父 process 沒收到 x(收到的話通訊壞掉,結果會是 Failed)。
func TestSandboxDarwinIPCCloexec(t *testing.T) {
	r, _ := newDarwinTR(t, darwinShell(t))
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/sh", "-c", "echo ok"), deniedCtx())); c["err"] != "" || c["out"] != "ok\n" {
		t.Fatalf("對照組 sh 跑不起來:%v", c)
	}
	for _, script := range []string{"echo x >&4", "read l <&3"} {
		if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/sh", "-c", script), deniedCtx())); !strings.HasPrefix(c["err"].(string), "exit status ") {
			t.Errorf("%s 要以非 0 結束:%v", script, c)
		}
	}
}

// exec 工具能讀被執行程式常用的系統路徑:date 要讀時區資料。
func TestSandboxDarwinExecSystemReads(t *testing.T) {
	r, _ := newDarwinTR(t, append(darwinShell(t), "/bin/date"))
	// 時區要跟沒上鎖時一樣:讀不到 /etc/localtime 與時區資料時 date 會默默用 UTC
	// 沙箱裡的 date 拿不到 TZ:基準也拿掉,兩邊都照系統時區
	base := exec.Command("/bin/date", "+%Z")
	base.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TZ=") })
	want, err := base.Output()
	if err != nil {
		t.Fatal(err)
	}
	if c := content(t, runWith(r, "run", entity.EffectsExec, argv("/bin/sh", "-c", "date +%Z"), deniedCtx())); c["err"] != "" || c["out"] != string(want) {
		t.Errorf("date 失敗:%v,要 %q", c, want)
	}
}

// 沒被鎖住的第二段:自我檢查沒過,非 0 結束,工具沒跑(記號檔不存在)。
func TestSandboxDarwinSelfCheck(t *testing.T) {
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
}

// fs、exec 工具能讀寫這次呼叫的暫存目錄(沒有 WriteDirs 時的工作目錄;exec 的 HOME、TMPDIR);none 不能。
func TestSandboxDarwinTempReadable(t *testing.T) {
	r, _ := newDarwinTR(t, nil)
	for _, eff := range []entity.Effects{entity.EffectsFS, entity.EffectsExec} {
		if c := content(t, runWith(r, "tmprw", eff, nil, deniedCtx())); c["err"] != "" || c["data"] != "暫存" {
			t.Errorf("%s 讀寫不了暫存目錄:%v", eff, c)
		}
	}
	if c := content(t, runWith(r, "tmprw", entity.EffectsNone, nil, deniedCtx())); !strings.Contains(c["err"].(string), denied) {
		t.Errorf("none 寫進了暫存目錄:%v", c)
	}
}

// procargsMarker:TestSandboxDarwinParentProcargsReadable 放進測試 process 啟動環境的記號。
const procargsMarker = "CUIRASS_PROCARGS_MARKER"

func init() {
	extraTools = append(extraTools, entity.ToolDef{Name: "procargs", Effects: entity.EffectsNone,
		Execute: func(_ context.Context, args map[string]any, _ entity.ToolCtx) (entity.ToolOutput, error) {
			pid, _ := args["pid"].(float64)
			v, _ := args["value"].(string)
			want := procargsMarker + "=" + v
			b, err := procargs(int(pid))
			return out(map[string]any{"err": errStr(err), "seen": bytes.Contains(b, []byte(want)), "own": slices.Contains(os.Environ(), want)})
		}})
}

// procargs 用 sysctl(CTL_KERN, KERN_PROCARGS2, pid) 讀 pid 啟動時的 argv 與環境變數區塊。
// go.mod 沒有 golang.org/x/sys,直接走 syscall:先問長度,再讀。
func procargs(pid int) ([]byte, error) {
	const ctlKern, kernProcargs2 = 1, 49
	mib := [3]int32{ctlKern, kernProcargs2, int32(pid)}
	n := uintptr(0)
	if _, _, e := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)), 0, uintptr(unsafe.Pointer(&n)), 0, 0); e != 0 {
		return nil, e
	}
	b := make([]byte, n)
	if _, _, e := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)), uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)), 0, 0); e != 0 {
		return nil, e
	}
	return b[:n], nil
}

// 已知限制(契約 tool-sandbox):macOS 上任何工具(連 none)都能用 sysctl KERN_PROCARGS2 讀父 process
// (以及同使用者的其他非系統 process)啟動時的環境變數與 argv;sandbox-exec 的 profile 擋不到(拿掉 sysctl-read 也一樣)。
// 這個測試釘住現況:哪天 macOS 擋住了,它會失敗,到時要改契約、README 與範例的說明。
// 記號要在 process 啟動時就在環境裡(t.Setenv 改的不會出現在 KERN_PROCARGS2),所以重新執行測試 binary 帶上記號。
func TestSandboxDarwinParentProcargsReadable(t *testing.T) {
	if v := os.Getenv(procargsMarker); v != "" {
		r, _ := newDarwinTR(t, nil)
		c := content(t, runWith(r, "procargs", entity.EffectsNone, map[string]any{"pid": float64(os.Getpid()), "value": v}, deniedCtx()))
		if c["err"] != "" {
			t.Fatalf("沙箱裡的 sysctl KERN_PROCARGS2 失敗了(%v):macOS 可能已經擋住,請更新契約 tool-sandbox、tool-http-auth 與 README 的說明", c["err"])
		}
		if c["own"] != false {
			t.Fatalf("沙箱的子 process 不該繼承父 process 的環境變數:%v", c)
		}
		if c["seen"] != true {
			t.Fatalf("讀得到父 process 的啟動資訊,卻沒看到記號:%v", c)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSandboxDarwinParentProcargsReadable$", "-test.count=1", "-test.v")
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "CUIRASS_SANDBOX") })
	cmd.Env = append(env, procargsMarker+"=marker-"+strconv.Itoa(os.Getpid()))
	b, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(b), "--- PASS: TestSandboxDarwinParentProcargsReadable") {
		t.Fatalf("%v\n%s", err, b)
	}
}
