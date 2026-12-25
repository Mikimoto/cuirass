//go:build test && cuirass_internal_test

package sandbox

import (
	"os"
	"testing"
)

// 停止量測時不走完記憶體區,回原本的數字;超過上限的單一 process 不會被平分到上限以下。
func TestSplitFootprint(t *testing.T) {
	stop := make(chan struct{})
	if n, ok := splitFootprint(stop, os.Getpid(), 1<<40); !ok || n == 0 || n == 1<<40 {
		t.Fatalf("沒有真的算:%d %v", n, ok)
	}
	if n, ok := splitFootprint(stop, os.Getpid(), 1); !ok || n != 1 {
		t.Fatalf("不能超過 footprint:%d %v", n, ok)
	}
	close(stop)
	if n, ok := splitFootprint(stop, os.Getpid(), 1<<40); !ok || n != 1<<40 {
		t.Fatalf("停止後還在走:%d %v", n, ok)
	}
	own, err := footprint(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if u, err := newMeter(os.Getpid()).sample(nil, 1); err != nil || u.mem < own/2 {
		t.Fatalf("低於自己的 footprint %d:%+v %v", own, u, err)
	}
}
