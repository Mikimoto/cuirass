//go:build test && cuirass_internal_test

package sandbox

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestSplitShared(t *testing.T) {
	page := uint64(syscall.Getpagesize())
	at := func(addr, pages uint64, obj uint32, off uint64) sharedPart {
		return sharedPart{place{addr, off, pages}, obj, pages}
	}
	same := func(obj uint32) regions { return regions{own: 10, shared: []sharedPart{at(1, 300, obj, 0)}} }
	// 自己把同一份對應三次,每個 process 的位址都一樣
	alias := func(obj uint32) regions {
		return regions{shared: []sharedPart{at(1, 100, obj, 0), at(2, 100, obj, 0), at(3, 100, obj, 0)}}
	}
	slice := func(addr uint64) regions { return regions{shared: []sharedPart{at(addr, 100, 1, addr)}} }
	// 很多只有一頁的段:零頭不能丟掉
	var small regions
	for i := range uint64(100) {
		small.shared = append(small.shared, at(i, 1, 1, i))
	}
	kin := func(pid, ppid int, rs regions) regions { rs.pid, rs.ppid = pid, ppid; return rs }
	for name, c := range map[string]struct {
		all        []regions
		foot, want uint64 // 頁
	}{
		"三個共用同一份":        {[]regions{same(1), same(1), same(1)}, 310, 110},
		"上一代也有,量到一半換了編號": {[]regions{kin(1, 0, same(1)), kin(2, 1, same(1)), kin(3, 1, same(2))}, 310, 110},
		"同一個位址、不同的資料":    {[]regions{same(1), same(2), same(3)}, 310, 310},
		"各自重複對應自己的":      {[]regions{alias(1), alias(2), alias(3)}, 300, 300},
		"同一份的不同段":        {[]regions{slice(0), slice(100), slice(200)}, 100, 100},
		"很多一頁的段":         {[]regions{small, small}, 100, 50},
		"不超過 footprint":  {[]regions{same(1)}, 50, 50},
		"沒走完":            {[]regions{{full: true}}, 70, 70},
	} {
		for i := range c.all {
			if c.all[i].pid == 0 {
				c.all[i].pid = 100 + i
			}
		}
		foot := slices.Repeat([]uint64{c.foot * page}, len(c.all))
		for _, got := range splitShared(nil, c.all, foot) {
			if got != c.want*page {
				t.Errorf("%s:得到 %d 頁,要 %d", name, got/page, c.want)
			}
		}
	}
}

// 很深的 fork 鏈、每個都有很多區:一代一代往上找的結果要記住,不然要好幾秒。
func TestSplitSharedDeepChain(t *testing.T) {
	const procs, places = 4000, 20
	all, foot := make([]regions, procs), make([]uint64, procs)
	for i := range all {
		all[i] = regions{pid: i + 1, ppid: i}
		foot[i] = 1 << 40
		for a := range uint64(places) {
			all[i].shared = append(all[i].shared, sharedPart{place{a, 0, 1}, uint32(i), procs})
		}
	}
	start := time.Now()
	for _, got := range splitShared(nil, all, foot) {
		if got != places*uint64(syscall.Getpagesize()) {
			t.Fatalf("得到 %d", got)
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("花了 %v", d)
	}
}

func TestReadRegions(t *testing.T) {
	stop := make(chan struct{})
	if rs, ok := readRegions(stop, os.Getpid()); !ok || rs.full || rs.pid != os.Getpid() || rs.ppid != os.Getppid() || rs.own == 0 || len(rs.shared) == 0 {
		t.Fatalf("沒有真的走:%+v %v", rs, ok)
	}
	close(stop)
	if rs, ok := readRegions(stop, os.Getpid()); !ok || !rs.full {
		t.Fatalf("停止後還在走:%+v %v", rs, ok)
	}
	// 途中結束(這裡用殭屍):不能把走到一半的數字當真
	c := exec.Command("/usr/bin/true")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500 && !pidDead(c.Process.Pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := readRegions(nil, c.Process.Pid); ok {
		t.Fatal("已結束的 process 要回 false")
	}
	_ = c.Wait()
	own, err := footprint(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if u, err := newMeter(os.Getpid()).sample(nil, 1); err != nil || u.mem < own/2 {
		t.Fatalf("低於自己的 footprint %d:%+v %v", own, u, err)
	}
}
