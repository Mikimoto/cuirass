//go:build test && unix

package repository

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

func TestFSWriterModes(t *testing.T) {
	dir := t.TempDir()
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	p := filepath.Join(dir, "suid")
	must(t, os.WriteFile(p, []byte("x"), 0o600))
	must(t, os.Chmod(p, os.ModeSetuid|0o755)) // Go 的 FileMode 不認數值位元 0o4000
	if st, _ := os.Stat(p); st.Mode()&os.ModeSetuid == 0 {
		t.Skip("檔案系統不支援 setuid")
	}
	write, _ := newWriter(t, dir)
	must(t, write(context.Background(), p, "y"))
	if st, _ := os.Stat(p); st.Mode()&(os.ModePerm|os.ModeSetuid) != 0o755 {
		t.Fatalf("覆寫後權限要 0755 且不帶 setuid,收到 %v", st.Mode())
	}
	q := filepath.Join(dir, "new")
	must(t, write(context.Background(), q, "z"))
	if st, _ := os.Stat(q); st.Mode().Perm() != 0o644 {
		t.Fatalf("新檔權限要 0644,收到 %v", st.Mode().Perm())
	}
}

func TestFSWriterBlocksFIFOTarget(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "fifo")
	must(t, syscall.Mkfifo(p, 0o600))
	write, _ := newWriter(t, dir)
	done := make(chan error, 1)
	go func() { done <- write(context.Background(), p, "x") }()
	select {
	case err := <-done:
		wantErr(t, err, "blocked path")
	case <-time.After(5 * time.Second):
		t.Fatal("寫 FIFO 卡住")
	}
}

// 上層路徑是沒有寫入端的 FIFO:要回 blocked path,不能卡在開資料夾那一步。
func TestFSWriterBlocksFIFOParent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pipe")
	must(t, syscall.Mkfifo(p, 0o600))
	// 失敗時讓卡住的讀端放開,不留下卡死的 goroutine(沒有讀端時這次開檔會失敗,忽略)
	t.Cleanup(func() {
		if f, err := os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	write, _ := newWriter(t, dir)
	done := make(chan error, 1)
	go func() { done <- write(context.Background(), filepath.Join(p, "out.txt"), "x") }()
	select {
	case err := <-done:
		wantErr(t, err, "blocked path")
	case <-time.After(5 * time.Second):
		t.Fatal("上層是 FIFO 時卡住")
	}
}

// 上層資料夾在寫入途中被換掉:暫存檔與改名都對著開始時釘住的資料夾,不留暫存檔,寫進原本那個資料夾。
func TestFSWriterParentSwapped(t *testing.T) {
	dir := t.TempDir()
	sub, moved := filepath.Join(dir, "sub"), filepath.Join(dir, "moved")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	write, _ := newWriter(t, dir)
	n := 0
	ctx := entity.WithValidity(context.Background(), func() error {
		if n++; n == 2 { // 第二次檢查在改名之前
			if err := os.Rename(sub, moved); err != nil {
				return err
			}
			return os.Mkdir(sub, 0o700)
		}
		return nil
	})
	if err := write(ctx, filepath.Join(sub, "a.txt"), "x"); err != nil {
		t.Fatal(err)
	}
	noTemp(t, moved)
	noTemp(t, sub)
	if got := readFile(t, filepath.Join(moved, "a.txt")); got != "x" {
		t.Fatalf("應寫進原本的資料夾,讀到 %q", got)
	}
}

// 寫入中的暫存檔(新檔、覆寫都一樣)只有擁有者能讀;取消時被刪掉前,別的使用者讀不到內容。
// 改名後的新檔仍是 0644 套用 umask。
func TestFSWriterTempPrivate(t *testing.T) {
	old := syscall.Umask(0o027)
	defer syscall.Umask(old)
	dir := t.TempDir()
	write, _ := newWriter(t, dir)
	must(t, os.WriteFile(filepath.Join(dir, "old"), []byte("x"), 0o644))
	for _, name := range []string{"new", "old"} {
		var modes []os.FileMode
		n := 0
		ctx := entity.WithValidity(context.Background(), func() error {
			if n++; n == 2 { // 改名前那次檢查:內容已寫進暫存檔
				es, err := os.ReadDir(dir)
				must(t, err)
				for _, e := range es {
					if strings.HasPrefix(e.Name(), ".cuirass-tmp-") {
						st, err := os.Stat(filepath.Join(dir, e.Name()))
						must(t, err)
						modes = append(modes, st.Mode().Perm())
					}
				}
			}
			return nil
		})
		must(t, write(ctx, filepath.Join(dir, name), "secret"))
		if len(modes) != 1 || modes[0] != 0o600 {
			t.Fatalf("%s:暫存檔權限要 0600,收到 %v", name, modes)
		}
	}
	if st, _ := os.Stat(filepath.Join(dir, "new")); st.Mode().Perm() != 0o640 {
		t.Fatalf("新檔權限要 0644 套用 umask 027 = 0640,收到 %v", st.Mode().Perm())
	}
	noTemp(t, dir)
}

// 資料夾唯讀時新建檔案:回 blocked path,不留探測檔或暫存檔。
func TestFSWriterReadOnlyDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root 無視資料夾權限")
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "ro")
	must(t, os.Mkdir(sub, 0o500))
	t.Cleanup(func() { _ = os.Chmod(sub, 0o700) })
	write, _ := newWriter(t, dir)
	wantErr(t, write(context.Background(), filepath.Join(sub, "a.txt"), "x"), "blocked path")
	noTemp(t, sub)
}
