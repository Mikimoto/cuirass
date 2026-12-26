package sandbox

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
)

// maxMerge:同一個 process 最多連續合併計算幾次(約 1 秒)。正常的程式早就 execve 了。
const maxMerge = 50

// 上一代已經不在等、子程式卻還沒換掉記憶體的空檔很短:最多合併這麼多次,而且兩邊的數字要幾乎一樣。
const (
	maxLate  = 5
	lateDiff = 4 << 20
)

// procMeter 讀 /proc。prev 是上一次量到的成員各已連續看到幾次。
type procMeter struct {
	pid  int
	prev map[int]int
}

func newMeter(pid int) meter { return &procMeter{pid: pid} }

// canMeasure:別人的 process 也要讀得到。/proc 掛了 hidepid 時,不可 dump 的子 process 會看不見。
// 自己就是 pid 1 時看不出來(看自己一定看得到),之後工具會以 unmeasurable 停掉。
func canMeasure() error {
	if _, err := procStat(1); err != nil {
		return err
	}
	return measureSelf()
}

// sample 先用便宜的數字(共用的部分會重複算);超過 limit 才用平分共用部分的數字再算一次。
// 結果不低於單一 process 自己的數字(top):剛 fork 的程式分走一份、
// 量到一半就結束、一直換程式拿著同一塊記憶體時,平分的數字會偏低。
// 代價是自己把同一塊共享記憶體對應到好幾個位址時,核心每個位址各算一次,會多算。
func (m *procMeter) sample(stop <-chan struct{}, limit uint64, maxProcs int) (total used, err error) {
	all, err := m.members(stop)
	if err != nil {
		return total, err
	}
	total.procs = len(all)
	if total.procs > maxProcs {
		return total, nil
	}
	now := make(map[int]int, len(all))
	use := make(map[int]usage, len(all))
	top := uint64(0)
	for p := range all {
		if stopped(stop) {
			return total, nil
		}
		u, err := status(p)
		// 其他成員量不到,當作剛結束
		if err != nil && p == m.pid && !m.dead() {
			return total, err
		}
		now[p], use[p] = m.prev[p]+1, u
		total.mem += u.shared + u.own
		top = max(top, u.shared+u.own)
	}
	prev := m.prev
	m.prev = now
	if total.mem <= limit {
		return total, nil
	}
	total.mem = 0
	// 先看上一代的執行緒在做什麼,再重讀數字:子程式換掉記憶體之後,重讀就不會再是共用那份
	par := make(map[int]forking)
	for _, st := range all {
		if _, ok := all[st.ppid]; ok {
			if _, done := par[st.ppid]; !done {
				par[st.ppid] = forkingThreads(st.ppid)
			}
		}
	}
	for p := range use {
		if stopped(stop) {
			return total, nil
		}
		u, err := status(p)
		if err != nil && p == m.pid && !m.dead() {
			return total, err
		}
		use[p] = u // 量到一半結束的是 0
		if pss, mm, ok := smaps(u.dir); ok {
			u.shared, u.mm = pss, mm
			use[p] = u
		} else if u, err = status(p); err != nil || u.shared == 0 { // 剛結束
			use[p] = usage{}
		} // 跑工具的子 process 不可 dump,讀不到就沿用便宜的數字
	}
	mergeShared(use, all, prev, par, m.pid)
	for _, u := range use {
		total.mem += u.shared + u.own
	}
	total.mem = max(total.mem, top)
	return total, nil
}

// mergeShared:剛開的程式在 execve 之前可能跟上一代用同一份記憶體(vfork、Go 的 os/exec),這時兩邊的平分數字都是整份。
// 上一代在群組裡、位址範圍(mm)相同的才可能是,execve 之後位址範圍就不同了。
// 只 fork 不 execve 的也符合這些,所以還要下面其中一個成立,兩個才只算大的那個:
//   - 上一代有執行緒在不可中斷的等待。機器忙的時候會等好一陣子,最多合併 maxMerge 次。
//     分不出是在等子程式還是等磁碟:跑工具的子 process 不可 dump,wchan、syscall 都讀不到。等磁碟時會少算。
//   - 兩邊的數字幾乎一樣。核心先叫醒上一代才換掉子程式的記憶體,這個空檔裡上一代看起來是閒著的。
//
// 一條執行緒同時只能 vfork 一個,所以一條最多合併一個,數字最接近的優先。
// 一層接一層的 vfork 全都用同一份:上一代已經併走了,就併到它併去的那一個。
func mergeShared(use map[int]usage, all map[int]stat, prev map[int]int, threads map[int]forking, leader int) {
	type pair struct {
		pid  int
		diff uint64
	}
	var same []pair
	for p, st := range all {
		_, ok := all[st.ppid]
		if c, u := use[p], use[st.ppid]; ok && p != leader && c.mm == u.mm {
			a, b := c.shared+c.own, u.shared+u.own
			same = append(same, pair{p, max(a, b) - min(a, b)})
		}
	}
	slices.SortFunc(same, func(a, b pair) int { return cmp.Compare(a.diff, b.diff) })
	into := make(map[int]int) // 在等的上一代併走之後去了哪裡
	for _, s := range same {
		p, st := s.pid, all[s.pid]
		to := st.ppid
		for up, ok := into[to]; ok; up, ok = into[to] {
			to = up
		}
		if to == p { // pid 被重用,繞成一圈
			continue
		}
		switch f := threads[st.ppid]; {
		case f.waiting > 0 && prev[p] <= maxMerge:
			f.waiting--
			threads[st.ppid] = f
			into[p] = to
		case f.others > 0 && prev[p] <= maxLate && s.diff <= lateDiff:
			f.others--
			threads[st.ppid] = f
		default:
			continue
		}
		if c, u := use[p], use[to]; c.shared+c.own > u.shared+u.own {
			use[to] = c
		}
		use[p] = usage{}
	}
}

// forking 是上一代的執行緒數。vfork 之後等子程式 execve 是不可中斷的等待(D)。
type forking struct{ waiting, others int }

func forkingThreads(pid int) (f forking) {
	dir := "/proc/" + strconv.Itoa(pid) + "/task"
	tids, _ := dirNames(dir)
	for _, t := range tids {
		if st, err := readStat(dir + "/" + t + "/stat"); err == nil && st.state == 'D' {
			f.waiting++
		} else {
			f.others++
		}
	}
	return f
}

// members 是跑工具的子 process 與它群組裡的 process(含殭屍)。/proc 只列 process,不列執行緒。
// stop 關閉時提早返回,名單不完整。
func (m *procMeter) members(stop <-chan struct{}) (map[int]stat, error) {
	names, err := dirNames("/proc")
	if err != nil {
		return nil, err
	}
	self, _ := procStat(m.pid)       // 看不見時由 status 回錯
	all := map[int]stat{m.pid: self} // 換了群組也算
	for _, n := range names {
		if stopped(stop) {
			break
		}
		p, err := strconv.Atoi(n)
		if err != nil || p == m.pid {
			continue
		}
		if st, err := procStat(p); err == nil && st.pgrp == m.pid {
			all[p] = st
		}
	}
	return all, nil
}

func dirNames(path string) ([]string, error) {
	d, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Readdirnames(-1)
}

// dead:子 process 已經結束、等著被回收。看不見它(hidepid)不算結束:還沒回收,一定在。
func (m *procMeter) dead() bool {
	st, err := procStat(m.pid)
	return err == nil && (st.state == 'Z' || st.state == 'X')
}

// stat 是 /proc/<pid>/stat 裡要用的欄位。
type stat struct {
	state      byte
	ppid, pgrp int
}

func procStat(pid int) (stat, error) { return readStat("/proc/" + strconv.Itoa(pid) + "/stat") }

func readStat(path string) (st stat, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	// 「pid (名稱) 狀態 ppid pgrp …」:名稱可以含空白與括號,從最後一個右括號往後切
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 3 || len(f[0]) != 1 {
		return st, errors.New("看不懂 /proc/<pid>/stat")
	}
	st.state = f[0][0]
	var e1, e2 error
	st.ppid, e1 = strconv.Atoi(f[1])
	st.pgrp, e2 = strconv.Atoi(f[2])
	return st, errors.Join(e1, e2)
}

// usage 的 shared 是可能跟別人共用的記憶體,own 是自己的;dir 是讀到數字的 /proc 目錄,
// mm 是整個位址空間的範圍(讀不到是空的)。
type usage struct {
	shared, own uint64
	dir, mm     string
}

// status 是第一步的數字。主執行緒先結束、別的執行緒還在跑時,/proc/<pid> 本身沒有記憶體欄位,要改看還活著的執行緒。
// 每個執行緒都沒有:正在結束或已是殭屍,記憶體已經還了,算 0。
func status(pid int) (usage, error) {
	dir := "/proc/" + strconv.Itoa(pid)
	kv, err := kbFields(dir + "/status")
	if err != nil {
		return usage{}, err
	}
	if _, ok := kv["RssAnon"]; !ok {
		tids, _ := dirNames(dir + "/task")
		for _, t := range tids {
			d := dir + "/task/" + t
			if v, err := kbFields(d + "/status"); err == nil && v["RssAnon"] > 0 {
				kv, dir = v, d
				break
			}
		}
	}
	return usage{shared: kv["RssAnon"] + kv["RssShmem"] + kv["VmSwap"], own: kv["VmPTE"] + kv["HugetlbPages"], dir: dir}, nil
}

// smaps 是平分共用部分的匿名、共享與換出去的記憶體,與位址空間的範圍(第一行「開始-結束 …」)。
func smaps(dir string) (pss uint64, mm string, ok bool) {
	b, err := os.ReadFile(dir + "/smaps_rollup")
	kv := parseKB(b)
	_, ok = kv["Pss_Anon"]
	mm, _, _ = strings.Cut(string(b), " ")
	return kv["Pss_Anon"] + kv["Pss_Shmem"] + kv["SwapPss"], mm, err == nil && ok
}

func kbFields(path string) (map[string]uint64, error) {
	b, err := os.ReadFile(path)
	return parseKB(b), err
}

// parseKB 把「名稱: 數字 kB」的行讀成 bytes。
func parseKB(b []byte) map[string]uint64 {
	kv := map[string]uint64{}
	for l := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(l, ":")
		if f := strings.Fields(v); len(f) == 2 && f[1] == "kB" {
			if n, err := strconv.ParseUint(f[0], 10, 64); err == nil {
				kv[k] = n << 10
			}
		}
	}
	return kv
}
