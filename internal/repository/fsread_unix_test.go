//go:build test && unix

package repository

import (
	"context"
	"os"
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

// 確認是資料夾之後、開啟之前被換成 FIFO:不先 Stat、直接開,也要立刻回錯,不能卡住。
func TestOpenDirRootFIFOSwapped(t *testing.T) {
	dir := t.TempDir()
	must(t, syscall.Mkfifo(filepath.Join(dir, "p"), 0o600))
	top, err := os.OpenRoot(dir)
	must(t, err)
	defer top.Close()
	for name, open := range map[string]func() (*os.Root, error){
		"path": func() (*os.Root, error) { return openDirRoot(filepath.Join(dir, "p")) },
		"in":   func() (*os.Root, error) { return openDirRootIn(top, "p") },
	} {
		done := make(chan error, 1)
		go func() {
			r, err := open()
			if err == nil {
				r.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s:FIFO 不是資料夾,應回錯", name)
			}
		case <-time.After(time.Second):
			t.Errorf("%s:卡在 FIFO 上", name)
		}
	}
}

// 沒有 fd 目錄可用(FreeBSD 沒掛 fdescfs、Linux 沒掛 /proc):退回照名稱開,照樣開得起來、是同一個資料夾。
func TestOpenDirRootNoFdDir(t *testing.T) {
	old := fdDir
	fdDir = filepath.Join(t.TempDir(), "nofd") + "/"
	defer func() { fdDir = old }()
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	r, err := openDirRoot(dir)
	must(t, err)
	defer r.Close()
	sub, err := openDirRootIn(r, "sub")
	must(t, err)
	defer sub.Close()
	a, _ := os.Stat(filepath.Join(dir, "sub"))
	b, err := sub.Stat(".")
	if err != nil || !os.SameFile(a, b) {
		t.Fatal("退回照名稱開,開到的不是同一個資料夾", err)
	}
}

// fd 目錄可用時,root 從開好的 handle 來:handle 開好之後原路徑被換成 FIFO,root 仍是原資料夾,也不會照名稱開。
func TestOpenDirRootHandleSurvivesSwap(t *testing.T) {
	// 沒有 fd 目錄(其他 Unix、Linux 沒掛 /proc)時只會照名稱開,這個測試不適用
	if _, err := os.Stat(fdDir); fdDir == "" || err != nil {
		t.Skip("沒有 fd 目錄可用,只會照名稱開")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "sub")
	must(t, os.Mkdir(p, 0o700))
	f, err := os.OpenFile(p, dirFlags, 0)
	must(t, err)
	must(t, os.Rename(p, p+"2"))
	must(t, syscall.Mkfifo(p, 0o600))
	byNameCalled := false
	r, err := rootFromHandle(f, func() (*os.Root, error) { byNameCalled = true; return nil, os.ErrInvalid })
	must(t, err)
	defer r.Close()
	want, _ := os.Stat(p + "2")
	got, err := r.Stat(".")
	if err != nil || !os.SameFile(want, got) || byNameCalled {
		t.Fatalf("root 不是原資料夾或照名稱開了:%v byName=%v", err, byNameCalled)
	}
}
