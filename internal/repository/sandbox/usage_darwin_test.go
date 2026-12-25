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
	same := regions{own: 10, shared: []sharedPart{{part{obj: 1}, 3, 300}}}
	// 自己把同一份對應三次,核心給的共用數一樣是 3
	alias := func(obj uint32) regions {
		x := sharedPart{part{obj: obj}, 3, 100}
		return regions{shared: []sharedPart{x, x, x}}
	}
	// 同一份的不同段
	slice := func(off uint64) regions { return regions{shared: []sharedPart{{part{1, off, 100}, 3, 100}}} }
	// 很多只有一頁的段:零頭不能丟掉
	var small regions
	for i := range uint64(100) {
		small.shared = append(small.shared, sharedPart{part{1, i, 1}, 2, 1})
	}
	for name, c := range map[string]struct {
		all        []regions
		foot, want uint64 // 頁
	}{
		"三個共用同一份":       {[]regions{same, same, same}, 310, 110},
		"各自重複對應自己的":     {[]regions{alias(1), alias(2), alias(3)}, 300, 300},
		"同一份的不同段":       {[]regions{slice(0), slice(100), slice(200)}, 100, 100},
		"很多一頁的段":        {[]regions{small, small}, 100, 50},
		"不超過 footprint": {[]regions{same}, 50, 50},
		"沒走完":           {[]regions{{full: true}}, 70, 70},
	} {
		foot := slices.Repeat([]uint64{c.foot * page}, len(c.all))
		for _, got := range splitShared(c.all, foot) {
			if got != c.want*page {
				t.Errorf("%s:得到 %d 頁,要 %d", name, got/page, c.want)
			}
		}
	}
}

func TestReadRegions(t *testing.T) {
	stop := make(chan struct{})
	if rs, ok := readRegions(stop, os.Getpid()); !ok || rs.full || rs.own == 0 || len(rs.shared) == 0 {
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
