//go:build test

package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// fsDir 建一個測試資料夾:a.log、sub/b.log、empty.log。路徑不解 symlink(macOS TempDir 在 /var)。
func fsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "a.log"), []byte("hello\n"), 0o600))
	must(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "sub", "b.log"), []byte("b"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "empty.log"), nil, 0o600))
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newReader(t *testing.T, dirs ...string) (entity.FSReader, *recAudit) {
	t.Helper()
	audit := &recAudit{}
	read, closeAll, err := NewFSReader(dirs, audit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeAll() })
	return read, audit
}

func TestFSReaderReadsInsideDir(t *testing.T) {
	dir := fsDir(t)
	read, audit := newReader(t, dir)
	for path, want := range map[string]string{
		filepath.Join(dir, "a.log"):        "hello\n",
		filepath.Join(dir, "sub", "b.log"): "b",
		filepath.Join(dir, "empty.log"):    "",
	} {
		got, err := read(context.Background(), path)
		if err != nil || got != want {
			t.Fatalf("%s:%q %v", path, got, err)
		}
	}
	if len(audit.events) != 0 {
		t.Fatal("讀檔成功不寫稽核", audit.events)
	}
}

func TestFSReaderBlocksEscape(t *testing.T) {
	dir := fsDir(t)
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "x"), []byte("secret"), 0o600))
	cases := map[string]string{
		"..跳出":     dir + "/../" + filepath.Base(outside) + "/x",
		"資料夾外絕對路徑": filepath.Join(outside, "x"),
		"相對路徑":     "a.log",
		"資料夾本身":    dir,
		"子資料夾":     filepath.Join(dir, "sub"),
	}
	// 建不了 symlink(例如 Windows 沒有權限)時只跳過 symlink 的案例,其餘照跑
	if os.Symlink(filepath.Join(dir, "a.log"), filepath.Join(dir, "link")) == nil {
		cases["絕對路徑 symlink"] = filepath.Join(dir, "link")
	} else {
		t.Log("建不了 symlink,跳過絕對路徑 symlink 案例")
	}
	if os.Symlink(filepath.Join("..", filepath.Base(outside), "x"), filepath.Join(dir, "rel-out")) == nil {
		cases["相對 symlink 跳出"] = filepath.Join(dir, "rel-out")
	} else {
		t.Log("建不了 symlink,跳過相對 symlink 案例")
	}
	read, audit := newReader(t, dir)
	for name, path := range cases {
		before := len(audit.events)
		got, err := read(context.Background(), path)
		if err == nil || err.Error() != "blocked path" || got != "" {
			t.Errorf("%s:%q %v", name, got, err)
			continue
		}
		if len(audit.events) != before+1 {
			t.Errorf("%s:應多一筆稽核 %+v", name, audit.events)
			continue
		}
		if e := audit.events[before]; e.Kind != "fs_block" || e.Args != nil || e.Host != "" || e.Reason != "" {
			t.Errorf("%s:稽核不對 %+v", name, e)
		}
	}
}

func TestFSReaderNestedDirs(t *testing.T) {
	dir := fsDir(t)
	read, _ := newReader(t, dir, filepath.Join(dir, "sub"))
	if got, err := read(context.Background(), filepath.Join(dir, "sub", "b.log")); err != nil || got != "b" {
		t.Fatal(got, err)
	}
	// 反過來排也一樣(不含 symlink 時;子資料夾是 symlink 時由第一個符合的資料夾決定,可能被擋)
	read, _ = newReader(t, filepath.Join(dir, "sub"), dir)
	if got, err := read(context.Background(), filepath.Join(dir, "sub", "b.log")); err != nil || got != "b" {
		t.Fatal(got, err)
	}
}

func TestFSReaderSizeLimit(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "ok"), []byte(strings.Repeat("a", FSReadMaxBytes)), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "big"), []byte(strings.Repeat("a", FSReadMaxBytes+1)), 0o600))
	read, _ := newReader(t, dir)
	if got, err := read(context.Background(), filepath.Join(dir, "ok")); err != nil || len(got) != FSReadMaxBytes {
		t.Fatal(len(got), err)
	}
	if got, err := read(context.Background(), filepath.Join(dir, "big")); err == nil || err.Error() != "檔案超過 2097152 bytes" || got != "" {
		t.Fatal(len(got), err)
	}
}

func TestFSReaderRejectsInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "bin"), []byte("\xff\xfe"), 0o600))
	read, _ := newReader(t, dir)
	if got, err := read(context.Background(), filepath.Join(dir, "bin")); err == nil || got != "" {
		t.Fatal(got, err)
	}
}

func TestFSReaderContextCanceled(t *testing.T) {
	dir := fsDir(t)
	read, _ := newReader(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := read(ctx, filepath.Join(dir, "a.log")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFSReaderBadDirs(t *testing.T) {
	dir := fsDir(t)
	for name, dirs := range map[string][]string{
		"相對路徑":    {"rel"},
		"沒 Clean": {dir + "/"},
		"根目錄":     {"/"},
		"不存在":     {filepath.Join(dir, "nope")},
		"是檔案":     {filepath.Join(dir, "a.log")},
		"第二項壞掉":   {dir, "rel"},
	} {
		if _, _, err := NewFSReader(dirs, nil); err == nil {
			t.Errorf("%s:應回錯", name)
		}
	}
	// 沒有 ReadDirs:建得起來,什麼都讀不到;audit nil 不 panic
	read, closeAll, err := NewFSReader(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := read(context.Background(), filepath.Join(dir, "a.log")); err == nil || err.Error() != "blocked path" {
		t.Fatal(err)
	}
	must(t, closeAll())
}

func TestFSReaderErrorHidesPath(t *testing.T) {
	dir := fsDir(t)
	read, audit := newReader(t, dir)
	name := "sk-ant-aaaaaaaaaaaaaaaaaaaa.log"
	_, err := read(context.Background(), filepath.Join(dir, name))
	if err == nil || strings.Contains(err.Error(), "sk-ant-") || strings.Contains(err.Error(), name) || strings.Contains(err.Error(), dir) {
		t.Fatal(err)
	}
	if len(audit.events) != 0 {
		t.Fatal("不存在不是擋下,不寫 fs_block", audit.events)
	}
}

// 關掉之後(agent Dispose)再讀:回錯,不 panic。
func TestFSReaderAfterClose(t *testing.T) {
	dir := fsDir(t)
	read, closeAll, err := NewFSReader([]string{dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	must(t, closeAll())
	if got, err := read(context.Background(), filepath.Join(dir, "a.log")); err == nil || got != "" {
		t.Fatal(got, err)
	}
}

// New 之後資料夾被改名、原路徑換成別的資料夾:os.Root 釘住的是原本那個,讀到的還是原本的檔案。
func TestFSReaderDirSwapped(t *testing.T) {
	dir := fsDir(t)
	read, _ := newReader(t, dir)
	must(t, os.Rename(dir, dir+".old"))
	must(t, os.Mkdir(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "a.log"), []byte("swapped"), 0o600))
	if got, err := read(context.Background(), filepath.Join(dir, "a.log")); err != nil || got != "hello\n" {
		t.Fatal(got, err)
	}
}

type panicAudit struct{}

func (panicAudit) Write(entity.AuditEvent) bool { panic("sink 壞了") }

// 稽核 sink 寫 fs_block、egress_block 時 panic:算寫入失敗,照樣回 blocked path / blocked host,不讓呼叫端 panic。
func TestBlockAuditPanicSink(t *testing.T) {
	dir := fsDir(t)
	read, closeAll, err := NewFSReader([]string{dir}, panicAudit{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll()
	if _, err := read(context.Background(), filepath.Join(dir, "..", "x")); err == nil || err.Error() != "blocked path" {
		t.Fatal(err)
	}
	h := NewHTTPClient(HTTPClientOptions{Hosts: []string{"api.example.com"}, Audit: panicAudit{}})
	if _, err := h(context.Background(), "https://evil.com/", entity.HTTPOptions{}); err == nil || err.Error() != "blocked host" {
		t.Fatal(err)
	}
}
