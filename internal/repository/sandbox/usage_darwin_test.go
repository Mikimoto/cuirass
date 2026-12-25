//go:build test && cuirass_internal_test

package sandbox

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// 停止量測時不走完記憶體區,回原本的數字;超過上限的單一 process 不會被平分到上限以下。
func TestSplitFootprint(t *testing.T) {
	stop := make(chan struct{})
	if n, ok := splitFootprint(stop, os.Getpid(), 1, 1<<40); !ok || n == 0 || n == 1<<40 {
		t.Fatalf("沒有真的算:%d %v", n, ok)
	}
	if n, ok := splitFootprint(stop, os.Getpid(), 1, 1); !ok || n != 1 {
		t.Fatalf("不能超過 footprint:%d %v", n, ok)
	}
	close(stop)
	if n, ok := splitFootprint(stop, os.Getpid(), 1, 1<<40); !ok || n != 1<<40 {
		t.Fatalf("停止後還在走:%d %v", n, ok)
	}
	// 途中結束(這裡用殭屍):不能把走到一半的數字當真
	c := exec.Command("/usr/bin/true")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500 && !pidDead(c.Process.Pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n, ok := splitFootprint(nil, c.Process.Pid, 1, 7); ok || n != 7 {
		t.Fatalf("已結束的 process:%d %v", n, ok)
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
