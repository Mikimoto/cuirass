package sandbox

import (
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/Mikimoto/cuirass/internal/entity"
)

var errLandlockABI = errors.New("這台機器不能用沙箱:landlock ABI 低於 3")

// llLocker:父 process 用 /proc/self/exe 開第一段,先送 lock 再送 run;第一段鎖住後 execve 進第二段。
type llLocker struct{}

// newLocker 查 seccomp 支不支援這個架構、landlock ABI;不支援或低於 3 就回錯,不退回不上鎖。
func newLocker() (locker, error) { return newLockerWith(landlockABI, runtime.GOARCH) }

func newLockerWith(abi func() (int, error), goarch string) (locker, error) {
	if _, ok := seccompArches[goarch]; !ok {
		return nil, fmt.Errorf("這台機器不能用沙箱:seccomp 不支援 %s", goarch)
	}
	if v, err := abi(); err != nil || v < 3 {
		return nil, errLandlockABI
	}
	return llLocker{}, nil
}

// killGroup 殺掉整個群組。Linux 殺一次就夠:fork 會先檢查待處理的 signal,不會漏掉正在 fork 的程式。
func killGroup(pg int) bool {
	_ = syscall.Kill(-pg, syscall.SIGKILL)
	return true
}

func (llLocker) command(_ string, env []string, plan lockPlan) (*exec.Cmd, *lockPlan, error) {
	// /proc/self/exe:執行中換掉 binary 也還是同一個版本
	cmd := exec.Command("/proc/self/exe")
	cmd.Env = append([]string{"CUIRASS_SANDBOX=1"}, env...)
	return cmd, &plan, nil
}

// landlock 權限組合。寫入不給建裝置檔與 socket 檔;REFER 讓檔案能在開放範圍之間搬動(來源、目的都要有權限)。
const (
	llRead     = llReadFile | llReadDir
	llReadExec = llReadFile | llExecute
	llWrite    = llWriteFile | llRemoveDir | llRemoveFile | llMakeDir | llMakeReg | llMakeFifo | llMakeSym | llRefer | llTruncate
)

// libPaths:動態連結的程式要讀的函式庫與 ld.so 的快取。函式庫由 ld.so 以 mmap 載入,只要讀取權;
// 只有 ld.so 本身(PT_INTERP)要執行權(核心 execve 時以 exec 模式開它)。
var libPaths = append(slices.Clone(libDirs), "/etc/ld.so.cache")

// execSysRead:被執行的程式常用的系統路徑(/etc、/usr/share、locale)。
var execSysRead = []string{"/etc", "/usr/share", "/usr/lib/locale"}

type llRule struct {
	path   string
	access uint64
}

// rules 是這次呼叫的 landlock 規則(契約 sandbox-fs-exec 的表)。plan 的路徑都已 EvalSymlinks;
// 第一段套用時 p.Self 換成 /proc/self/exe(見 lockAndExec)。
// 沒有任何規則涵蓋 / 與 /proc:第二段自我檢查靠 open("/") 回 EACCES。
func rules(p lockPlan) []llRule {
	rs := []llRule{{p.Self, llReadExec}}
	var interps []string
	addInterp := func(path string) {
		if i := interp(path); i != "" && !slices.Contains(interps, i) {
			interps = append(interps, i)
		}
	}
	addInterp(p.Self)
	if p.Effects == entity.EffectsFS || p.Effects == entity.EffectsExec {
		for _, d := range p.Read {
			rs = append(rs, llRule{d, llRead})
		}
		// 暫存目錄也要能讀:HOME、TMPDIR、沒有 WriteDirs 時的工作目錄都是它
		for _, d := range append(slices.Clone(p.Write), p.Temp) {
			rs = append(rs, llRule{d, llRead | llWrite})
		}
	}
	if p.Effects == entity.EffectsExec {
		for _, x := range p.Exec {
			rs = append(rs, llRule{x, llReadExec}) // 讀:直譯器讀腳本
			addInterp(x)
		}
		for _, d := range execSysRead {
			rs = append(rs, llRule{d, llRead})
		}
		// os/exec 把沒接的 stdin、stdout、stderr 接到 /dev/null;shell 的 > /dev/null 會帶 O_TRUNC
		rs = append(rs, llRule{"/dev/null", llReadFile | llWriteFile | llTruncate})
	}
	for _, i := range interps {
		rs = append(rs, llRule{i, llReadExec})
	}
	if len(interps) > 0 {
		for _, d := range libPaths {
			rs = append(rs, llRule{d, llRead})
		}
	}
	if p.CovDir != "" { // 只有 test build 填
		rs = append(rs, llRule{p.CovDir, llRead | llWrite})
	}
	return rs
}

// interp 回 ELF 的 PT_INTERP(動態連結器路徑);靜態連結、不是 ELF 或讀不到都回空字串。
func interp(path string) string {
	f, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type != elf.PT_INTERP || p.Filesz > 4096 {
			continue
		}
		b := make([]byte, p.Filesz)
		if _, err := p.ReadAt(b, 0); err != nil {
			return ""
		}
		return trustedInterp(strings.TrimRight(string(b), "\x00"))
	}
	return ""
}

// libDirs:ld.so 只能在這些資料夾底下(EvalSymlinks 後比對)。
var libDirs = []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64", "/usr/local/lib"}

// trustedInterp 只接受解析後在 libDirs 底下的一般檔案,其他回空字串(不給權限,動態連結的程式就跑不起來,fail closed)。
// PT_INTERP 是檔案內容:Policy.Exec 的檔若在 WriteDirs 裡,工具改得到它;不檢查的話能讓下一次呼叫對任意路徑
// (例如 "/")拿到讀＋執行。
func trustedInterp(p string) string {
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(rp); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	for _, d := range libDirs {
		if rd, err := filepath.EvalSymlinks(d); err == nil && strings.HasPrefix(rp, rd+"/") {
			return rp
		}
	}
	return ""
}
