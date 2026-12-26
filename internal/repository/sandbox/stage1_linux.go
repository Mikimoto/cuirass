package sandbox

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
)

// lockAndExec 是 Linux 第一段:在這條執行緒套 NO_NEW_PRIVS、landlock、seccomp,把 IPC 與 stdio 以外的 fd
// 設 close-on-exec,再 execve 自己進第二段。成功不返回;landlock 與 seccomp 跟著 execve 傳下去,
// 第二段整個 process(含所有 init 與執行緒)都在鎖裡。
func lockAndExec(p lockPlan) error {
	// 機器沒記憶體時核心先殺工具,不先殺 agent;之後開的程式都繼承。鎖住後打不開 /proc,改不回來。寫不進去不算錯
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	runtime.LockOSThread() // 不解開:這條執行緒的鎖要帶進 execve
	abi, err := landlockABI()
	if err != nil || abi < 3 {
		return errLandlockABI
	}
	if err := prctl(prSetNoNewPrivs, 1); err != nil {
		return fmt.Errorf("PR_SET_NO_NEW_PRIVS:%w", err)
	}
	// root(或有 capability 的使用者)跑的工具:CAP_SYS_PTRACE 能經 /proc/<pid>/fd 重開 IPC、
	// CAP_SYS_MODULE 能載入模組、CAP_KILL 能殺任何 process,全部丟掉
	if err := capDropAll(); err != nil {
		return fmt.Errorf("丟掉 capability:%w", err)
	}
	// 執行檔本身的規則與 PT_INTERP 都以 /proc/self/exe 為準:它是第一段實際在跑、下面要 execve 的檔。
	// 父 process 啟動後磁碟上的檔被換掉時,p.Self 指的是新檔,授權它的話 execve 舊檔會被擋。
	// O_PATH 開 /proc/self/exe 會跟到真正的 inode(一般檔案)。
	p.Self = "/proc/self/exe"
	if err := landlockApply(rules(p), abi); err != nil {
		return fmt.Errorf("landlock:%w", err)
	}
	a, ok := seccompArches[runtime.GOARCH]
	if !ok {
		return errors.New("seccomp:不支援的架構 " + runtime.GOARCH)
	}
	// 自己的 pid 在 execve 後不變,工具改自己的額度、排程、親和性、I/O 優先權照常可用
	if err := seccompApply(seccompFilter(a, uint32(os.Getpid()), p.Effects)); err != nil {
		return fmt.Errorf("seccomp:%w", err)
	}
	if err := cloexecFrom(fdOut + 1); err != nil {
		return fmt.Errorf("close_range:%w", err)
	}
	return syscall.Exec("/proc/self/exe", os.Args, stage2Env(os.Environ()))
}

// stage2Env 把 CUIRASS_SANDBOX 改成 2,其他照舊。
func stage2Env(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "CUIRASS_SANDBOX=") {
			out = append(out, kv)
		}
	}
	return append(out, "CUIRASS_SANDBOX=2")
}

// landlockApply 建 ruleset、加規則、restrict_self。
func landlockApply(rs []llRule, abi int) error {
	ruleset, err := landlockRuleset(rs, abi)
	if err != nil {
		return err
	}
	defer syscall.Close(ruleset)
	return landlockRestrictSelf(ruleset)
}

// landlockRuleset 建 ruleset 並加好規則,還沒套用(建 ruleset 不影響呼叫者,測試可以在同一個 process 跑)。
// ABI ≥ 6 另外限制送 signal 的範圍。不存在的路徑跳過(少給不多給);一般檔案只留檔案能用的權限。
func landlockRuleset(rs []llRule, abi int) (int, error) {
	var scoped uint64
	if abi >= 6 {
		scoped = landlockScopeSignal
	}
	ruleset, err := landlockCreate(llHandled, scoped)
	if err != nil {
		return -1, err
	}
	for _, r := range rs {
		if err := landlockAddFile(ruleset, r); err != nil {
			syscall.Close(ruleset)
			return -1, fmt.Errorf("%s:%w", r.path, err)
		}
	}
	return ruleset, nil
}

func landlockAddFile(ruleset int, r llRule) error {
	fd, err := syscall.Open(r.path, oPath|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	// 帶執行權的規則只能指向一般檔案:資料夾規則的執行權是遞迴的,Policy.Exec 的檔被換成資料夾時,
	// 寫進去的檔就能直接執行。
	if r.access&llExecute != 0 && st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return errors.New("執行權的規則只能指向一般檔案")
	}
	access := r.access
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		access &= llFileRights
	}
	if access == 0 {
		return nil
	}
	return landlockAddPath(ruleset, fd, access)
}

// lockStage2 在第二段一開始、執行工具之前呼叫:設成不可 dump。被執行的程式跟工具在同一個 landlock domain,
// 否則能經 /proc/<工具 pid>/fd/3、4 重開 IPC pipe(landlock 管不到 pipe);不可 dump 的 process,
// 它的 /proc/<pid>/fd 只有自己與有 CAP_SYS_PTRACE 的 process 打得開。execve 會重設這個旗標,所以第一段設了沒用。
func lockStage2() error {
	if err := prctl(prSetDumpable, 0); err != nil {
		return fmt.Errorf("PR_SET_DUMPABLE:%w", err)
	}
	return nil
}

// selfCheck 是第二段的自我檢查:確認真的被鎖住才執行工具。不用 prctl 查詢:容器本來就有 seccomp 與
// no_new_privs,查詢會誤判,也驗不到 landlock。
func selfCheck() error {
	fd, serr := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if serr == nil {
		syscall.Close(fd)
	}
	f, oerr := os.Open("/")
	if oerr == nil {
		f.Close()
	}
	if err := checkLocked(serr, oerr); err != nil {
		return err
	}
	c, cerr := capGet()
	return checkCaps(c, cerr)
}

// checkCaps:effective、permitted、inheritable 都要是 0(ambient 是 permitted 與 inheritable 的子集,一起是 0)。
func checkCaps(c capSets, err error) error {
	if err != nil {
		return fmt.Errorf("自我檢查沒過:capget:%w", err)
	}
	if c != (capSets{}) {
		return fmt.Errorf("自我檢查沒過:還有 capability %x/%x/%x", c.eff, c.perm, c.inh)
	}
	return nil
}

// checkLocked:socket 必須被 seccomp 以 EPERM 拒絕、開根目錄必須被 landlock 以 EACCES 拒絕。
// 成功或別的錯誤都不能證明鎖住了。
func checkLocked(sockErr, openErr error) error {
	if !errors.Is(sockErr, syscall.EPERM) {
		return fmt.Errorf("自我檢查沒過:socket 要回 EPERM,結果是 %v", sockErr)
	}
	if !errors.Is(openErr, syscall.EACCES) {
		return fmt.Errorf("自我檢查沒過:開根目錄要回 EACCES,結果是 %v", openErr)
	}
	return nil
}
