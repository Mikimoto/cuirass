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
	procPidTBSD    = 3 // procPidInfo 的 flavor:struct proc_bsdinfo,136 bytes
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

// bsdInfo 是 struct proc_bsdinfo:[1] 是狀態,[4] 是上一代的 pid。
func bsdInfo(pid int) (info [34]uint32, e syscall.Errno) {
	// arg 是 1:殭屍也要查得到
	_, _, e = syscall.Syscall6(sysProcInfo, procPidInfo, uintptr(pid), procPidTBSD, 1, uintptr(unsafe.Pointer(&info[0])), unsafe.Sizeof(info))
	return info, e
}

// pidDead:是殭屍,或已經被回收。其他查不到的情況當成還活著。
func pidDead(pid int) bool {
	info, e := bsdInfo(pid)
	return e == syscall.ESRCH || e == 0 && info[1] == procStatusZomb
}

// parentPid 查不到回 0。
func parentPid(pid int) int {
	info, _ := bsdInfo(pid)
	return int(info[4])
}

// maxRegions:一般程式幾十到幾千個區,走一個約 20µs。
const maxRegions = 20_000

// regionInfo 是 struct proc_regioninfo。
type regionInfo struct {
	_               [4]uint32 // protection、max_protection、inheritance、flags
	off             uint64    // 在共用物件裡的位置
	_               [4]uint32 // behavior、user_wired_count、user_tag、pages_resident
	_               uint32    // pages_sharednow_private
	swapped         uint32
	_               uint32    // pages_dirtied
	_               uint32    // ref_count
	_               [2]uint32 // shadow_depth、share_mode
	private, shared uint32    // 頁數
	obj, _          uint32    // obj_id、depth
	addr, size      uint64
}

// regions 是一個 process 的記憶體區:自己的頁數,與每份共用記憶體的頁數。
type regions struct {
	pid, ppid int
	own       uint64
	shared    []sharedPart
	full      bool // 區太多或停止量測,沒走完
}

type sharedPart struct {
	place
	obj   uint32 // 最底層物件的編號:fork 之後兩邊各自改過資料,編號還是一樣
	pages uint64
}

// place 是放在哪個位址、共用物件的哪一段。
type place struct{ addr, off, size uint64 }

// readRegions 走過 pid 的每個記憶體區;讀不到、或途中結束回 false。
func readRegions(stop <-chan struct{}, pid int) (rs regions, ok bool) {
	rs.pid, rs.ppid = pid, parentPid(pid)
	for at, n := uint64(0), 0; ; n++ {
		if n >= maxRegions || stopped(stop) {
			return regions{pid: pid, full: true}, true
		}
		var r regionInfo
		got, _, e := syscall.Syscall6(sysProcInfo, procPidInfo, uintptr(pid), procPidRegion, uintptr(at), uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r))
		if e != 0 || got < unsafe.Sizeof(r) || r.addr+r.size <= at {
			return rs, n > 0 && !pidDead(pid)
		}
		rs.own += uint64(r.private)
		if n := uint64(r.shared) + uint64(r.swapped); n > 0 {
			rs.shared = append(rs.shared, sharedPart{place{r.addr, r.off, r.size}, r.obj, n})
		}
		at = r.addr + r.size
	}
}

// splitShared 回每個 process 分到多少 bytes:核心說共用的頁,除以群組裡有幾個 process 用同一份。
// fork 出來的程式讀過上一代的資料時,phys_footprint 會把同一份各算一次;它們的位址一定相同。
//
// 同一份的意思:在同一個位址對應到同一段,而且物件編號相同,或上一代在那裡也有共用的頁。
// 只看編號不夠:有 process 結束時核心會合併底層物件,編號就換了,量到一半會新舊都有。
// 只看位址也不行:各自配置的資料常常在同一個位址。
//
// 自己把同一份對應到好幾個位址,數字除不小。fork 之後切法變了的段對不起來,會照全部算:只會多算。
// 不看核心給的共用數:上一代在幾次 fork 之間改過資料時,每一代看到的共用數不同,除出來會偏大。
// 不超過 footprint(檔案對應等不算在內的頁會讓它偏大);沒走完的直接用 footprint,只會多算。
// stop 關閉時提早返回,數字不用管。
func splitShared(stop <-chan struct{}, all []regions, footprint []uint64) []uint64 {
	type holder struct {
		pid int
		place
	}
	type group struct {
		obj uint32
		place
	}
	ppid, objs := make(map[int]int), make(map[holder]uint32)
	for _, rs := range all {
		if stopped(stop) {
			return footprint
		}
		ppid[rs.pid] = rs.ppid
		for _, p := range rs.shared {
			objs[holder{rs.pid, p.place}] = p.obj
		}
	}
	// 一代一代往上找,用最上面那一代的編號代表整家。找過的記下來:很深的 fork 鏈不用每次重走
	tops := make(map[holder]uint32)
	var topOf func(holder) uint32
	topOf = func(h holder) uint32 {
		if t, ok := tops[h]; ok {
			return t
		}
		tops[h] = objs[h] // 先記自己的:pid 被重用時不會繞圈
		up := holder{ppid[h.pid], h.place}
		if _, ok := objs[up]; ok {
			tops[h] = topOf(up)
		}
		return tops[h]
	}
	groupOf := func(pid int, p sharedPart) group { return group{topOf(holder{pid, p.place}), p.place} }
	count := make(map[group]uint64)
	for _, rs := range all {
		if stopped(stop) {
			return footprint
		}
		for _, p := range rs.shared {
			count[groupOf(rs.pid, p)]++ // 位址在一個 process 裡不會重複
		}
	}
	out, page := make([]uint64, len(all)), uint64(syscall.Getpagesize())
	for i, rs := range all {
		if stopped(stop) {
			return footprint
		}
		sum := rs.own * page
		for _, p := range rs.shared {
			sum += p.pages * page / count[groupOf(rs.pid, p)]
		}
		if out[i] = min(sum, footprint[i]); rs.full {
			out[i] = footprint[i]
		}
	}
	return out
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
