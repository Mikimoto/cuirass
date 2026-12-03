//go:build test && unix

package repository

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// FIFO 沒有寫入端:非阻塞開檔不會卡住,而且不是一般檔案 → 擋。
func TestFSReaderBlocksFIFO(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "p")
	must(t, syscall.Mkfifo(p, 0o600))
	read, audit := newReader(t, dir)
	done := make(chan error, 1)
	go func() {
		_, err := read(context.Background(), p)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || err.Error() != "blocked path" {
			t.Fatal(err)
		}
		if len(audit.events) != 1 || audit.events[0].Kind != "fs_block" {
			t.Fatal(audit.events)
		}
	case <-time.After(time.Second):
		t.Fatal("讀 FIFO 卡住了")
	}
}

// ReadDirs 填的是沒有寫入端的 FIFO:New 要立刻回錯,不能卡在 os.OpenRoot。
func TestFSReaderBadDirFIFO(t *testing.T) {
	p := filepath.Join(t.TempDir(), "p")
	must(t, syscall.Mkfifo(p, 0o600))
	done := make(chan error, 1)
	go func() {
		_, _, err := NewFSReader([]string{p}, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO 不是資料夾,應回錯")
		}
	case <-time.After(time.Second):
		t.Fatal("New 卡在 FIFO 上")
	}
}
