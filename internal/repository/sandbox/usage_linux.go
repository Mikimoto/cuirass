package sandbox

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
)

// procMeter 讀 /proc。prev 是上一次量到的成員。
type procMeter struct {
	pid  int
	prev map[int]bool
}

func newMeter(pid int) meter { return &procMeter{pid: pid} }

// canMeasure:別人的 process 也要讀得到。/proc 掛了 hidepid 時,不可 dump 的子 process 會看不見。
func canMeasure() error {
	if _, _, err := procStat(1); err != nil {
		return err
	}
	return measureSelf()
}

// sample 先用便宜的數字(共用的部分會重複算,只會多不會少);超過 max 才用平分共用部分的數字再算一次。
func (m *procMeter) sample(max uint64) (procs int, mem uint64, err error) {
	ids, err := m.members()
	if err != nil {
		return 0, 0, err
	}
	now := make(map[int]bool, len(ids))
	rough := make(map[int]usage, len(ids))
	for _, p := range ids {
		u, err := status(p)
		// 其他成員量不到,當作剛結束
		if err != nil && p == m.pid && !m.dead() {
			return 0, 0, err
		}
		now[p], rough[p] = true, u
		mem += u.shared + u.own
	}
	prev := m.prev
	m.prev = now
	if mem <= max {
		return len(ids), mem, nil
	}
	mem = 0
	for p, u := range rough {
		// 只算上次就在的:剛開的程式在 execve 之前可能跟上一代用同一份記憶體(vfork、Go 的 os/exec),
		// 這時兩邊的平分數字都是整份,會算成兩倍
		if p != m.pid && !prev[p] {
			continue
		}
		if pss, ok := smaps(p); ok { // 跑工具的子 process 不可 dump,讀不到就沿用第一步
			u.shared = pss
		}
		mem += u.shared + u.own
	}
	return len(ids), mem, nil
}

// members 是跑工具的子 process 與它群組裡的 process(含殭屍)。/proc 只列 process,不列執行緒。
func (m *procMeter) members() ([]int, error) {
	d, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	ids := []int{m.pid} // 換了群組也算
	for _, n := range names {
		p, err := strconv.Atoi(n)
		if err != nil || p == m.pid {
			continue
		}
		if _, pg, err := procStat(p); err == nil && pg == m.pid {
			ids = append(ids, p)
		}
	}
	return ids, nil
}

// dead:子 process 已經結束、等著被回收。看不見它(hidepid)不算結束:還沒回收,一定在。
func (m *procMeter) dead() bool {
	st, _, err := procStat(m.pid)
	return err == nil && (st == 'Z' || st == 'X')
}

// procStat 讀 /proc/<pid>/stat 的狀態與 process 群組。
func procStat(pid int) (state byte, pgrp int, err error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, err
	}
	// 「pid (名稱) 狀態 ppid pgrp …」:名稱可以含空白與括號,從最後一個右括號往後切
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 3 || len(f[0]) != 1 {
		return 0, 0, errors.New("看不懂 /proc/<pid>/stat")
	}
	pgrp, err = strconv.Atoi(f[2])
	return f[0][0], pgrp, err
}

// usage 的 shared 是可能跟別人共用的記憶體,own 是自己的。
type usage struct{ shared, own uint64 }

// status 是第一步的數字。正在結束的 process 與殭屍沒有這些欄位:記憶體已經還了,算 0。
func status(pid int) (usage, error) {
	kv, err := kbFields(pid, "status")
	if err != nil {
		return usage{}, err
	}
	return usage{shared: kv["RssAnon"] + kv["RssShmem"] + kv["VmSwap"], own: kv["VmPTE"] + kv["HugetlbPages"]}, nil
}

// smaps 是平分共用部分的匿名、共享與換出去的記憶體。
func smaps(pid int) (uint64, bool) {
	kv, err := kbFields(pid, "smaps_rollup")
	_, ok := kv["Pss_Anon"]
	return kv["Pss_Anon"] + kv["Pss_Shmem"] + kv["SwapPss"], err == nil && ok
}

// kbFields 把「名稱: 數字 kB」的行讀成 bytes。
func kbFields(pid int, file string) (map[string]uint64, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/" + file)
	if err != nil {
		return nil, err
	}
	kv := map[string]uint64{}
	for l := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(l, ":")
		if f := strings.Fields(v); len(f) == 2 && f[1] == "kB" {
			if n, err := strconv.ParseUint(f[0], 10, 64); err == nil {
				kv[k] = n << 10
			}
		}
	}
	return kv, nil
}
