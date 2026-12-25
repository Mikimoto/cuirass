package sandbox

import (
	"slices"
	"syscall"
	"time"
	"unsafe"
)

// proc_info 系統呼叫(libproc 底下那一層,不用 cgo):bsd/sys/proc_info.h。
const (
	sysProcInfo    = 336
	procListPids   = 1 // callnum
	procPidInfo    = 2 // callnum
	procPgrpOnly   = 2 // procListPids 的 type
	procPidTBSD    = 3 // procPidInfo 的 flavor:struct proc_bsdinfo,136 bytes,第二個 uint32 是狀態
	procStatusZomb = 5 // SZOMB
)

// groupScan 回 process 群組的成員(含殭屍)與其中有沒有活的。成員超過緩衝時只回前面那些。
func groupScan(pg int) (ids []int, alive bool, err error) {
	var buf [4096]int32
	n, _, e := syscall.Syscall6(sysProcInfo, procListPids, procPgrpOnly, uintptr(pg), 0, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf))
	if e != 0 {
		return nil, false, e
	}
	for _, pid := range buf[:n/unsafe.Sizeof(buf[0])] {
		if pid <= 0 {
			continue
		}
		ids = append(ids, int(pid))
		// arg 是 1:殭屍也要查得到。查不到(ESRCH)就是剛被回收
		var info [34]uint32
		_, _, e := syscall.Syscall6(sysProcInfo, procPidInfo, uintptr(pid), procPidTBSD, 1, uintptr(unsafe.Pointer(&info[0])), unsafe.Sizeof(info))
		if e == 0 && info[1] != procStatusZomb || e != 0 && e != syscall.ESRCH {
			alive = true
		}
	}
	return ids, alive, nil
}

// killRounds 是最多殺幾次;每次隔 1ms。
const killRounds = 200

// killGroup 殺掉整個群組,回有沒有清空。要在回收子 process 之前呼叫:之後群組號碼可能已經給了別人。
// macOS 殺一次會漏掉正在 fork 的程式,所以殺到清空為止。
func killGroup(pg int) bool {
	return killLoop(func() { _ = syscall.Kill(-pg, syscall.SIGKILL) }, func() ([]int, bool, error) { return groupScan(pg) })
}

// killLoop:列出來的全是殭屍、而且沒有上一次沒看過的 pid,才算清空。只看「沒有活的」不夠:
// 列完之後才 fork 的子代不在名單上,而它的上一代可能在檢查狀態時已經變成殭屍。
func killLoop(kill func(), scan func() ([]int, bool, error)) bool {
	var seen []int
	for range killRounds {
		kill()
		ids, alive, err := scan()
		if err == nil && !alive && !slices.ContainsFunc(ids, func(p int) bool { return !slices.Contains(seen, p) }) {
			return true
		}
		seen = ids
		time.Sleep(time.Millisecond)
	}
	return false
}
