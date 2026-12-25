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
	procPidRusage  = 9 // callnum;flavor 0:struct rusage_info_v0,96 bytes,第 10 個 uint64 是 phys_footprint
	procPgrpOnly   = 2 // procListPids 的 type
	procPidRegion  = 7 // procPidInfo 的 flavor:struct proc_regioninfo,96 bytes
	procPidTBSD    = 3 // procPidInfo 的 flavor:struct proc_bsdinfo,136 bytes,第二個 uint32 是狀態
	procStatusZomb = 5 // SZOMB
)

// groupPids 回 process 群組的成員,含殭屍。填滿緩衝代表名單可能不完整,加倍再列。
func groupPids(pg int) ([]int, error) {
	for size := 1024; ; size *= 2 {
		buf := make([]int32, size)
		n, _, e := syscall.Syscall6(sysProcInfo, procListPids, procPgrpOnly, uintptr(pg), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(4*size))
		if e != 0 {
			return nil, e
		}
		if int(n) >= 4*size {
			continue
		}
		var ids []int
		for _, pid := range buf[:n/4] {
			if pid > 0 {
				ids = append(ids, int(pid))
			}
		}
		return ids, nil
	}
}

// footprint 是 pid 的 phys_footprint(活動監視器顯示的記憶體),單位 byte。
func footprint(pid int) (uint64, error) {
	var ru [12]uint64
	_, _, e := syscall.Syscall6(sysProcInfo, procPidRusage, uintptr(pid), 0, 0, uintptr(unsafe.Pointer(&ru[0])), 0)
	if e != 0 {
		return 0, e
	}
	return ru[9], nil
}

// pidDead:是殭屍,或已經被回收。其他查不到的情況當成還活著。
func pidDead(pid int) bool {
	var info [34]uint32
	// arg 是 1:殭屍也要查得到
	_, _, e := syscall.Syscall6(sysProcInfo, procPidInfo, uintptr(pid), procPidTBSD, 1, uintptr(unsafe.Pointer(&info[0])), unsafe.Sizeof(info))
	return e == syscall.ESRCH || e == 0 && info[1] == procStatusZomb
}

// maxRegions:一般程式幾十到幾千個區,走一個約 20µs。
const maxRegions = 20_000

// regionInfo 是 struct proc_regioninfo。
type regionInfo struct {
	_               [4]uint32 // protection、max_protection、inheritance、flags
	_               uint64    // offset
	_               [4]uint32 // behavior、user_wired_count、user_tag、pages_resident
	_               uint32    // pages_sharednow_private
	swapped         uint32
	_               uint32 // pages_dirtied
	refs            uint32
	_               [2]uint32 // shadow_depth、share_mode
	private, shared uint32    // 頁數
	_               [2]uint32 // obj_id、depth
	addr, size      uint64
}

// splitFootprint 走過 pid 的每個記憶體區,共用的頁除以共用數。fork 出來的程式讀過上一代的資料時,
// phys_footprint 會把同一份各算一次。算出來不超過 footprint(檔案對應等不算在內的頁會讓它偏大);讀不到、或途中結束回 false。
// 共用數最多算 procs(這次呼叫的 process 數):程式自己把同一份對應很多次,也不能把數字除小。
// 區太多(maxRegions)或 stop 關閉時不走完,直接回 footprint:只會多算。
func splitFootprint(stop <-chan struct{}, pid, procs int, footprint uint64) (uint64, bool) {
	page, sum := uint64(syscall.Getpagesize()), uint64(0)
	for at, n := uint64(0), 0; ; n++ {
		if n >= maxRegions || stopped(stop) {
			return footprint, true
		}
		var r regionInfo
		got, _, e := syscall.Syscall6(sysProcInfo, procPidInfo, uintptr(pid), procPidRegion, uintptr(at), uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r))
		if e != 0 || got < unsafe.Sizeof(r) || r.addr+r.size <= at {
			if n == 0 || pidDead(pid) {
				return footprint, false
			}
			return min(sum, footprint), true
		}
		sum += (uint64(r.private) + (uint64(r.shared)+uint64(r.swapped))/uint64(min(max(int(r.refs), 1), procs))) * page
		at = r.addr + r.size
	}
}

// killLimit 是最多殺多久。通常幾毫秒;機器很忙時實測到 0.8 秒。
const killLimit = 2 * time.Second

// killGroup 殺掉整個群組,回有沒有清空。要在回收子 process 之前呼叫:之後群組號碼可能已經給了別人。
// macOS 殺一次會漏掉正在 fork 的程式,所以殺到清空為止。
func killGroup(pg int) bool {
	list := func() ([]int, error) { return groupPids(pg) }
	for end := time.Now().Add(killLimit); time.Now().Before(end); time.Sleep(time.Millisecond) {
		_ = syscall.Kill(-pg, syscall.SIGKILL)
		if groupEmpty(list, pidDead) {
			return true
		}
	}
	return false
}

// groupEmpty:列名單、確認全死了、再列一次,沒有新的 pid 才算清空。順序不能換:
// 列完才 fork 出來的子代不在第一份名單上,它的上一代卻可能在查狀態時已經死了。那個子代(或它的後代)
// 一定在查完狀態之前就進了群組,所以會出現在第二份名單。
func groupEmpty(list func() ([]int, error), dead func(int) bool) bool {
	first, err := list()
	if err != nil || slices.ContainsFunc(first, func(p int) bool { return !dead(p) }) {
		return false
	}
	again, err := list()
	return err == nil && !slices.ContainsFunc(again, func(p int) bool { return !slices.Contains(first, p) })
}
