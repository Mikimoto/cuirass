package sandbox

// 這個檔是整個框架唯一用 unsafe 的地方(tests/network_sites_test.go 的 allowedUnsafe):
// landlock、seccomp、prctl、close_range 的系統呼叫。號碼與常數照 golang.org/x/sys/unix
// (Go 原始碼 src/cmd/vendor 裡的複本);syscall 套件在 amd64 缺好幾個(例如 O_PATH、memfd_create)。

import (
	"encoding/binary"
	"math"
	"slices"
	"syscall"
	"unsafe"

	"github.com/Mikimoto/cuirass/internal/entity"
)

const (
	// amd64、arm64 相同
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446
	sysCloseRange            = 436

	landlockCreateRulesetVersion = 0x1
	landlockRulePathBeneath      = 0x1
	landlockScopeSignal          = 0x2

	prSetDumpable     = 0x4
	prCapbsetDrop     = 0x18
	prCapAmbient      = 0x2f
	prCapAmbientClear = 0x4

	linuxCapabilityVersion3 = 0x20080522
	prSetSeccomp            = 0x16
	prSetNoNewPrivs         = 0x26
	seccompModeFilter       = 0x2
	closeRangeCloexec       = 0x4
	oPath                   = 0x200000

	auditArchX86_64       = 0xc000003e
	auditArchAarch64      = 0xc00000b7
	x32SyscallBit         = 0x40000000
	seccompRetKillProcess = 0x80000000
	seccompRetErrno       = 0x50000
	seccompRetAllow       = 0x7fff0000
)

// landlock 的檔案權限位元(ABI 1–3)。
const (
	llExecute = 1 << iota
	llWriteFile
	llReadFile
	llReadDir
	llRemoveDir
	llRemoveFile
	llMakeChar
	llMakeDir
	llMakeReg
	llMakeSock
	llMakeFifo
	llMakeBlock
	llMakeSym
	llRefer    // ABI 2
	llTruncate // ABI 3

	llHandled = llTruncate<<1 - 1 // ABI 3 的全部檔案權限
	// llFileRights:能加在一般檔案(不是資料夾)上的權限;其他位元加在檔案上 landlock 回 EINVAL
	llFileRights = llExecute | llWriteFile | llReadFile | llTruncate
)

// seccompPidScoped 只准對自己(第一個參數 pid 是 0 或子 process 自己)的呼叫:同 UID 不需要權限就能
// 改別的 process 的資源額度(prlimit64)與排程(SCHED_IDLE/BATCH、親和性),Landlock 管不到。
var seccompPidScoped = []string{"prlimit64", "sched_setparam", "sched_setscheduler", "sched_setaffinity", "sched_setattr"}

// seccompWhoScoped 第一個參數 which 必須是「單一 process」、第二個參數 who 是 0 或自己:
// setpriority 的 PRIO_USER、ioprio_set 的 IOPRIO_WHO_USER 會改到同 UID 的所有 process(包括父 process)。
var seccompWhoScoped = []struct {
	name  string
	which uint32
}{{"setpriority", 0 /* PRIO_PROCESS */}, {"ioprio_set", 1 /* IOPRIO_WHO_PROCESS */}}

// seccompBlocked 是 seccomp 擋下(回 EPERM)的系統呼叫,順序就是 filter 比對的順序。
// 中段是 namespace、bpf、perf、userfaultfd、金鑰:常見的核心攻擊面。
// 再來是跨 process 的通道:System V IPC 與 POSIX 訊息佇列沒有路徑,Landlock 管不到,同 UID 就能接上別的 process 的
// 共享記憶體、號誌、佇列;pidfd_getfd 能拿走同 UID process 的檔案描述子。IPC namespace 用不了:建它要 capability
// 或 user namespace,兩者都被擋。
// 最後是監看路徑:landlock 不管 inotify、fanotify,對任何資料夾加 watch 就收得到裡面變動的檔名。
var seccompBlocked = []string{
	"socket", "socketpair", "io_uring_setup", "memfd_create", "ptrace", "process_vm_readv", "process_vm_writev", "setsid", "setpgid",
	"unshare", "setns", "bpf", "perf_event_open", "userfaultfd", "keyctl", "add_key", "request_key",
	"shmget", "shmat", "shmctl", "shmdt", "semget", "semop", "semctl", "semtimedop", "msgget", "msgsnd", "msgrcv", "msgctl",
	"mq_open", "mq_unlink", "mq_timedsend", "mq_timedreceive", "mq_notify", "mq_getsetattr", "pidfd_getfd",
	"inotify_add_watch", "fanotify_init", "fanotify_mark",
}

// seccompXattrRead 是讀延伸屬性的系統呼叫:所有工具回 EOPNOTSUPP。landlock 不管,否則讀得到任何路徑的 user.* 值。
// 回「不支援」而不是 EPERM:ls -l、cp -p 會順手讀 ACL、SELinux 標籤,看到不支援就當成沒有,照常執行。
var seccompXattrRead = []string{"getxattr", "lgetxattr", "fgetxattr", "listxattr", "llistxattr", "flistxattr", "getxattrat", "listxattrat"}

// seccompMetadata 是改檔案中繼資料(權限、擁有者、時間、延伸屬性含 ACL、inode 屬性)的系統呼叫:exec 以外的工具回 EPERM。
// landlock 不管這些呼叫,seccomp 看不到路徑,沒辦法只准開放範圍內的檔;不擋的話任何工具都能把開放範圍外的檔
// (例如稽核檔)改成不可寫,或把 WriteDirs 裡的唯讀檔改成可寫再用 tc.Write 蓋掉。exec 工具不擋:cp -p、tar x、git 都會用到。
var seccompMetadata = []string{
	"chmod", "fchmod", "fchmodat", "fchmodat2", "chown", "fchown", "lchown", "fchownat",
	"utime", "utimes", "futimesat", "utimensat",
	"setxattr", "lsetxattr", "fsetxattr", "setxattrat", "removexattr", "lremovexattr", "fremovexattr", "removexattrat", "file_setattr",
}

// seccompLegacy 是只有 amd64 有的舊呼叫(aarch64 只有 *at 版本),號碼表沒有時跳過。
var seccompLegacy = []string{"chmod", "chown", "lchown", "utime", "utimes", "futimesat"}

// cloneNewMask:clone 帶任一個建 namespace 的旗標就回 EPERM
// (CLONE_NEWNS|CLONE_NEWCGROUP|CLONE_NEWUTS|CLONE_NEWIPC|CLONE_NEWUSER|CLONE_NEWPID|CLONE_NEWNET)。
const cloneNewMask = 0x20000 | 0x2000000 | 0x4000000 | 0x8000000 | 0x10000000 | 0x20000000 | 0x40000000

// seccompArch 是一個架構的 seccomp 資料:audit 架構碼、要不要擋 x32 入口、系統呼叫號碼
// (seccompBlocked、seccompXattrRead、seccompMetadata、seccompPidScoped、seccompWhoScoped 每一項,加上 clone、clone3;aarch64 沒有 seccompLegacy)。
type seccompArch struct {
	audit uint32
	x32   bool
	nr    map[string]uint32
}

var seccompArches = map[string]seccompArch{
	"amd64": {audit: auditArchX86_64, x32: true, nr: map[string]uint32{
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
	}},
	"arm64": {audit: auditArchAarch64, nr: map[string]uint32{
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
	}},
}

// seccompFilter 組出 BPF:架構不對 → KILL_PROCESS;x32 入口(只有 amd64)與擋清單 → ERRNO(EPERM);
// eff 不是 exec 時 seccompMetadata → ERRNO(EPERM);seccompXattrRead → ERRNO(EOPNOTSUPP);
// clone3 → ERRNO(ENOSYS)(參數在指標後面看不到旗標;glibc 遇到 ENOSYS 會退回 clone);
// seccompPidScoped 的 pid(第一個參數)不是 0 也不是 self → ERRNO(EPERM)(同 UID 不需要權限就能改別的 process 的額度與排程,
// 例如把父 process 的 RLIMIT_NOFILE 降成 0、執行緒改成 SCHED_IDLE;Landlock 管不到);
// seccompWhoScoped 的 which(第一個參數)不是單一 process、或 who(第二個參數)不是 0 也不是 self → ERRNO(EPERM);
// clone 的旗標(第一個參數)帶 cloneNewMask 任一位 → ERRNO(EPERM);其餘 ALLOW。
// 讀的是 struct seccomp_data:nr 在 offset 0,arch 在 offset 4,args[0] 在 offset 16、args[1] 在 offset 24(小端序,低 32 位元)。
func seccompFilter(a seccompArch, self uint32, eff entity.Effects) []syscall.SockFilter {
	const (
		ld   = syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS
		jeq  = syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K
		jset = syscall.BPF_JMP | syscall.BPF_JSET | syscall.BPF_K
		ret  = syscall.BPF_RET | syscall.BPF_K
	)
	nr := func(name string) uint32 {
		v, ok := a.nr[name]
		if !ok {
			panic("seccomp 號碼表少了 " + name) // TestSeccompSyscallTable 擋住
		}
		return v
	}
	// denied:直接回 EPERM 的號碼;這個架構沒有的舊呼叫跳過
	var denied []uint32
	deny := func(names []string) {
		for _, name := range names {
			if _, ok := a.nr[name]; ok || !slices.Contains(seccompLegacy, name) {
				denied = append(denied, nr(name))
			}
		}
	}
	deny(seccompBlocked)
	if eff != entity.EffectsExec {
		deny(seccompMetadata)
	}
	n := 3 + len(denied) + len(seccompXattrRead) + 4*len(seccompPidScoped) + 6*len(seccompWhoScoped) + 4 + 5 // 架構三條、擋清單、延伸屬性、pid 檢查、which/who 檢查、clone 四條、五個 RET
	if a.x32 {
		n++
	}
	allow, errno, kill, enosys, enotsup := n-5, n-4, n-3, n-2, n-1
	// 跳躍是相對下一條指令的距離,只有 8 位元
	to := func(at, target int) uint8 {
		if target-at-1 > math.MaxUint8 {
			panic("seccomp filter 的跳躍超過 255 條")
		}
		return uint8(target - at - 1)
	}
	f := []syscall.SockFilter{{Code: ld, K: 4}}
	f = append(f, syscall.SockFilter{Code: jeq, K: a.audit, Jf: to(1, kill)}, syscall.SockFilter{Code: ld, K: 0})
	if a.x32 {
		f = append(f, syscall.SockFilter{Code: jset, K: x32SyscallBit, Jt: to(len(f), errno)})
	}
	for _, v := range denied {
		f = append(f, syscall.SockFilter{Code: jeq, K: v, Jt: to(len(f), errno)})
	}
	for _, name := range seccompXattrRead {
		f = append(f, syscall.SockFilter{Code: jeq, K: nr(name), Jt: to(len(f), enotsup)})
	}
	// 只准對自己:不是這個呼叫就跳過這一組(累加器還是呼叫號碼);是的話看參數,檢查完直接 RET,
	// 不會回到後面還載著參數的位置
	for _, name := range seccompPidScoped {
		f = append(f, syscall.SockFilter{Code: jeq, K: nr(name), Jf: 3})
		f = append(f, syscall.SockFilter{Code: ld, K: 16})
		f = append(f, syscall.SockFilter{Code: jeq, K: 0, Jt: to(len(f), allow)})
		f = append(f, syscall.SockFilter{Code: jeq, K: self, Jt: to(len(f), allow), Jf: to(len(f), errno)})
	}
	for _, w := range seccompWhoScoped {
		f = append(f, syscall.SockFilter{Code: jeq, K: nr(w.name), Jf: 5})
		f = append(f, syscall.SockFilter{Code: ld, K: 16})
		f = append(f, syscall.SockFilter{Code: jeq, K: w.which, Jf: to(len(f), errno)})
		f = append(f, syscall.SockFilter{Code: ld, K: 24})
		f = append(f, syscall.SockFilter{Code: jeq, K: 0, Jt: to(len(f), allow)})
		f = append(f, syscall.SockFilter{Code: jeq, K: self, Jt: to(len(f), allow), Jf: to(len(f), errno)})
	}
	f = append(f, syscall.SockFilter{Code: jeq, K: nr("clone3"), Jt: to(len(f), enosys)})
	f = append(f, syscall.SockFilter{Code: jeq, K: nr("clone"), Jf: to(len(f), allow)})
	f = append(f, syscall.SockFilter{Code: ld, K: 16})
	f = append(f, syscall.SockFilter{Code: jset, K: cloneNewMask, Jt: to(len(f), errno)})
	return append(f,
		syscall.SockFilter{Code: ret, K: seccompRetAllow},
		syscall.SockFilter{Code: ret, K: seccompRetErrno | uint32(syscall.EPERM)},
		syscall.SockFilter{Code: ret, K: seccompRetKillProcess},
		syscall.SockFilter{Code: ret, K: seccompRetErrno | uint32(syscall.ENOSYS)},
		syscall.SockFilter{Code: ret, K: seccompRetErrno | uint32(syscall.EOPNOTSUPP)})
}

// 以下都只在上鎖的那條執行緒(runtime.LockOSThread)上呼叫。

func errnoErr(e syscall.Errno) error {
	if e != 0 {
		return e
	}
	return nil
}

// landlockABI 回核心支援的 landlock ABI 版本。
func landlockABI() (int, error) {
	r, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, 0, 0, landlockCreateRulesetVersion)
	if e != 0 {
		return 0, e
	}
	return int(r), nil
}

// landlockCreate 建 ruleset。結構照 ABI 6 的大小送;舊核心只要多出的欄位是 0 就接受。
func landlockCreate(handled, scoped uint64) (int, error) {
	attr := struct{ fs, net, scoped uint64 }{fs: handled, scoped: scoped}
	r, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return -1, e
	}
	return int(r), nil
}

// landlockAddPath 加一條 path_beneath 規則。結構是 packed 的 12 bytes(u64 權限 + s32 fd)。
func landlockAddPath(ruleset, fd int, access uint64) error {
	var b [12]byte
	binary.NativeEndian.PutUint64(b[:8], access)
	binary.NativeEndian.PutUint32(b[8:], uint32(int32(fd)))
	_, _, e := syscall.RawSyscall6(sysLandlockAddRule, uintptr(ruleset), landlockRulePathBeneath, uintptr(unsafe.Pointer(&b[0])), 0, 0, 0)
	return errnoErr(e)
}

func landlockRestrictSelf(ruleset int) error {
	_, _, e := syscall.RawSyscall(sysLandlockRestrictSelf, uintptr(ruleset), 0, 0)
	return errnoErr(e)
}

func prctl(option, arg uintptr) error {
	_, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, option, arg, 0, 0, 0, 0)
	return errnoErr(e)
}

// seccompApply 只套在這條執行緒(不帶 TSYNC);execve 之後整個 process 都在裡面。
func seccompApply(f []syscall.SockFilter) error {
	prog := syscall.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	_, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetSeccomp, seccompModeFilter, uintptr(unsafe.Pointer(&prog)))
	return errnoErr(e)
}

// capSets 是 capability 的 effective、permitted、inheritable(64 位元,兩個 u32 拼起來)。
type capSets struct{ eff, perm, inh uint64 }

// capData 是 capget/capset 的 struct __user_cap_data_struct;version 3 要兩個。
type capData struct{ eff, perm, inh uint32 }

func capHeader() *struct {
	version uint32
	pid     int32
} {
	return &struct {
		version uint32
		pid     int32
	}{version: linuxCapabilityVersion3}
}

// capGet 讀這個執行緒的 capability。
func capGet() (capSets, error) {
	var d [2]capData
	_, _, e := syscall.RawSyscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(capHeader())), uintptr(unsafe.Pointer(&d[0])), 0)
	if e != 0 {
		return capSets{}, e
	}
	join := func(lo, hi uint32) uint64 { return uint64(hi)<<32 | uint64(lo) }
	return capSets{join(d[0].eff, d[1].eff), join(d[0].perm, d[1].perm), join(d[0].inh, d[1].inh)}, nil
}

// capDropAll 丟掉這個執行緒所有的 capability:bounding set(要有 CAP_SETPCAP 才丟得掉,沒有就略過)、
// ambient、effective／permitted／inheritable。丟掉 capability 不需要權限;有 NO_NEW_PRIVS 時,
// execve 之後的 permitted 是新舊的交集,root 的第二段也拿不回來。
func capDropAll() error {
	for c := uintptr(0); c < 64; c++ {
		if err := prctl(prCapbsetDrop, c); err != nil {
			break // EINVAL:超過核心最後一個 capability;EPERM:沒有 CAP_SETPCAP
		}
	}
	if err := prctl(prCapAmbient, prCapAmbientClear); err != nil {
		return err
	}
	var d [2]capData
	_, _, e := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(capHeader())), uintptr(unsafe.Pointer(&d[0])), 0)
	return errnoErr(e)
}

// cloexecFrom 把 first 以上的 fd 都設成 close-on-exec(不關,免得關到 Go runtime 自己的 fd)。
func cloexecFrom(first int) error {
	_, _, e := syscall.RawSyscall(sysCloseRange, uintptr(first), math.MaxUint32, closeRangeCloexec)
	return errnoErr(e)
}
