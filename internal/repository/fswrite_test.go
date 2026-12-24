//go:build test

package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

func newWriter(t *testing.T, dirs ...string) (entity.FSWriter, *recAudit) {
	t.Helper()
	audit := &recAudit{}
	write, closeAll, err := NewFSWriter(dirs, audit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeAll() })
	return write, audit
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// noTemp:資料夾裡不能留下暫存檔。
func noTemp(t *testing.T, dir string) {
	t.Helper()
	es, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".cuirass-tmp-") {
			t.Fatal("留下暫存檔", e.Name())
		}
	}
}

func wantErr(t *testing.T, err error, msg string) {
	t.Helper()
	if err == nil || err.Error() != msg {
		t.Fatalf("要 %q,收到 %v", msg, err)
	}
}

func TestFSWriterCreatesAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	write, _ := newWriter(t, dir)
	p := filepath.Join(dir, "out.txt")
	must(t, write(context.Background(), p, "一"))
	if readFile(t, p) != "一" {
		t.Fatal("新檔內容不符")
	}
	must(t, write(context.Background(), p, "二"))
	if readFile(t, p) != "二" {
		t.Fatal("覆寫內容不符")
	}
	noTemp(t, dir)
}

func TestFSWriterBlocksEscape(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	write, audit := newWriter(t, dir)
	cases := map[string]string{
		"..":    filepath.Join(dir, "..", filepath.Base(out), "x.txt"),
		"不在底下":  filepath.Join(out, "x.txt"),
		"資料夾本身": dir,
		"相對路徑":  "x.txt",
	}
	if os.Symlink(out, filepath.Join(dir, "link")) == nil {
		cases["symlink 跳出"] = filepath.Join(dir, "link", "x.txt")
	}
	for name, p := range cases {
		audit.events = nil
		wantErr(t, write(context.Background(), p, "x"), "blocked path")
		if len(audit.events) != 1 || audit.events[0].Kind != "fs_block" || audit.events[0].Reason != "write" {
			t.Fatalf("%s:稽核 %+v", name, audit.events)
		}
		if strings.Contains(audit.events[0].Tool+audit.events[0].Agent+audit.events[0].Reason, "x.txt") {
			t.Fatalf("%s:稽核含路徑", name)
		}
	}
	if es, _ := os.ReadDir(out); len(es) != 0 {
		t.Fatal("寫到資料夾外", es)
	}
}

func TestFSWriterRejectsNonRegularTarget(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "d"), 0o700))
	write, _ := newWriter(t, dir)
	wantErr(t, write(context.Background(), filepath.Join(dir, "d"), "x"), "blocked path")
	if os.Symlink(filepath.Join(dir, "real.txt"), filepath.Join(dir, "ln.txt")) == nil {
		must(t, os.WriteFile(filepath.Join(dir, "real.txt"), []byte("r"), 0o600))
		wantErr(t, write(context.Background(), filepath.Join(dir, "ln.txt"), "x"), "blocked path")
		if readFile(t, filepath.Join(dir, "real.txt")) != "r" {
			t.Fatal("透過 symlink 寫到目標")
		}
	}
}

func TestFSWriterReadOnlyTarget(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ro.txt")
	must(t, os.WriteFile(p, []byte("old"), 0o444))
	write, _ := newWriter(t, dir)
	wantErr(t, write(context.Background(), p, "new"), "目標檔唯讀")
	if readFile(t, p) != "old" {
		t.Fatal("唯讀檔被蓋掉")
	}
	noTemp(t, dir)
}

func TestFSWriterSizeAndUTF8(t *testing.T) {
	dir := t.TempDir()
	write, _ := newWriter(t, dir)
	p := filepath.Join(dir, "big.txt")
	must(t, write(context.Background(), p, strings.Repeat("a", FSReadMaxBytes)))
	q := filepath.Join(dir, "too.txt")
	wantErr(t, write(context.Background(), q, strings.Repeat("a", FSReadMaxBytes+1)), "檔案超過 2097152 bytes")
	wantErr(t, write(context.Background(), q, "\xff"), "內容不是合法的 UTF-8")
	if _, err := os.Stat(q); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("失敗時建立了目標檔")
	}
	noTemp(t, dir)
}

func TestFSWriterMissingParent(t *testing.T) {
	dir := t.TempDir()
	write, _ := newWriter(t, dir)
	wantErr(t, write(context.Background(), filepath.Join(dir, "nope", "x.txt"), "x"), "寫檔失敗")
}

func TestFSWriterFailureKeepsTarget(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "keep.txt")
	must(t, os.WriteFile(p, []byte("old"), 0o640))
	must(t, os.Chmod(p, 0o640))
	write, _ := newWriter(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := write(ctx, p, "new"); !errors.Is(err, context.Canceled) {
		t.Fatalf("要 context.Canceled,收到 %v", err)
	}
	// 通過開頭檢查、在 Rename 前才失效:第二次檢查要擋下並清掉暫存檔
	n := 0
	late := entity.WithValidity(context.Background(), func() error {
		if n++; n > 1 {
			return context.Canceled
		}
		return nil
	})
	if err := write(late, p, "new"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Rename 前失效要回 context.Canceled,收到 %v", err)
	}
	if readFile(t, p) != "old" {
		t.Fatal("原檔內容被改")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o640 {
			t.Fatalf("原檔權限被改:%v", st.Mode().Perm())
		}
	}
	noTemp(t, dir)
}

func TestFSWriterValidity(t *testing.T) {
	dir := t.TempDir()
	write, audit := newWriter(t, dir)
	p := filepath.Join(dir, "v.txt")
	revoked := entity.WithValidity(entity.WithCaller(context.Background(), "main", "w", 1), func() error { return entity.ErrRevoked })
	wantErr(t, write(revoked, p, "x"), "寫檔失敗")
	if len(audit.events) != 1 || audit.events[0].Kind != "fs_block" || audit.events[0].Reason != "revoked" || audit.events[0].Tool != "w" || audit.events[0].Agent != "main" {
		t.Fatalf("稽核 %+v", audit.events)
	}
	audit.events = nil
	canceled := entity.WithValidity(context.Background(), func() error { return context.Canceled })
	if err := write(canceled, p, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("要 context.Canceled,收到 %v", err)
	}
	if len(audit.events) != 0 {
		t.Fatal("turn 中止不記 fs_block", audit.events)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("失效時建立了檔案")
	}
}

func TestFSWriterAuditsSuccess(t *testing.T) {
	dir := t.TempDir()
	write, audit := newWriter(t, dir)
	ctx := entity.WithCaller(context.Background(), "main", "w", 1)
	must(t, write(ctx, filepath.Join(dir, "a.txt"), "a"))
	must(t, write(ctx, filepath.Join(dir, "b.txt"), "b"))
	if len(audit.events) != 2 {
		t.Fatalf("要兩筆 fs_write,收到 %+v", audit.events)
	}
	for _, e := range audit.events {
		if e.Kind != "fs_write" || e.Tool != "w" || e.Agent != "main" || e.Reason != "" || e.Args != nil {
			t.Fatalf("稽核 %+v", e)
		}
	}
}

func TestFSWriterAfterClose(t *testing.T) {
	dir := t.TempDir()
	audit := &recAudit{}
	write, closeAll, err := NewFSWriter([]string{dir}, audit)
	must(t, err)
	must(t, closeAll())
	wantErr(t, write(context.Background(), filepath.Join(dir, "x.txt"), "x"), "寫檔失敗")
	if len(audit.events) != 0 {
		t.Fatal("Dispose 之後不記 fs_block", audit.events)
	}
}

func TestFSWriterBadDirs(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "f"), nil, 0o600))
	for name, dirs := range map[string][]string{
		"相對路徑":    {"rel"},
		"沒 Clean": {dir + "/"},
		"根目錄":     {"/"},
		"不存在":     {filepath.Join(dir, "nope")},
		"是檔案":     {filepath.Join(dir, "f")},
	} {
		_, _, err := NewFSWriter(dirs, nil)
		if err == nil || !strings.HasPrefix(err.Error(), "policy.writeDirs") {
			t.Errorf("%s:要以 policy.writeDirs 開頭的錯誤,收到 %v", name, err)
		}
	}
}
