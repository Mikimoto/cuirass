//go:build test && cuirass_internal_test && (linux || darwin)

package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func probeOK() error { return nil }

// Policy.Exec 每項要是絕對、Clean 過、EvalSymlinks 後是一般檔案;不合法 → policy.exec: 開頭的錯誤,而且不會試 locker。
func TestPolicyExecValidation(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "tool")
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkFile, linkDir := filepath.Join(dir, "link-file"), filepath.Join(dir, "link-dir")
	if err := os.Symlink(file, linkFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, linkDir); err != nil {
		t.Fatal(err)
	}
	ok := func() (locker, error) { return testLocker{}, nil }
	for _, c := range []struct {
		path, want string
	}{
		{"tool", `policy.exec: 必須是絕對路徑:"tool"`},
		{dir + "/./tool", `policy.exec: 必須是 Clean 過的路徑:"` + dir + `/./tool"`},
		{file + "/", `policy.exec: 必須是 Clean 過的路徑:"` + file + `/"`},
		{dir, `policy.exec: 不是一般檔案:"` + dir + `"`},
		{linkDir, `policy.exec: 不是一般檔案:"` + linkDir + `"`},
		{filepath.Join(dir, "nope"), `policy.exec: 不存在或無法解析:"` + filepath.Join(dir, "nope") + `"`},
	} {
		tried := false
		lk := func() (locker, error) { tried = true; return testLocker{}, nil }
		// 合法的放前面:整份清單任一項不合法就回錯
		if _, err := newRunnerFrom(lk, probeOK, []string{file, c.path}, nil); err == nil || err.Error() != c.want {
			t.Errorf("%q:got %v, want %q", c.path, err, c.want)
		}
		if tried {
			t.Errorf("%q:Policy.Exec 不合法時不該試 locker", c.path)
		}
	}
	// 合法:一般檔案、指向一般檔案的連結
	r, err := newRunnerFrom(ok, probeOK, []string{file, linkFile}, nil)
	if err != nil || r == nil || !r.Sandboxed() {
		t.Fatal(r, err)
	}
	// locker 的錯誤原樣回,回的是真正的 nil 介面
	want := errors.New("這台機器不能用沙箱:測試")
	r, err = newRunnerFrom(func() (locker, error) { return nil, want }, probeOK, []string{file}, nil)
	if err != want || r != nil {
		t.Fatal(r, err)
	}
	// 量不到資源(例如 /proc 掛了 hidepid):不建
	r, err = newRunnerFrom(ok, func() error { return errors.New("x") }, nil, nil)
	if err == nil || err.Error() != "這台機器不能用沙箱:量不到工具用的資源" || r != nil {
		t.Fatal(r, err)
	}
	// 正式工廠:這台機器(macOS 本機、Linux 容器)能上鎖
	r, err = NewRunner(nil, nil)
	if err != nil || r == nil || !r.Sandboxed() {
		t.Fatal(r, err)
	}
	if _, err := NewRunner([]string{"rel"}, nil); err == nil || !strings.HasPrefix(err.Error(), "policy.exec: ") {
		t.Fatal(err)
	}
}
