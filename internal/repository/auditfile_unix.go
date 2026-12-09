//go:build unix

package repository

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// appendLog 把 line 附加到 dir/audit.log,回之後要重用的 handle(失敗時回 nil,held 已關掉)。
// 目錄 0700、檔案 0600;mode 會被 umask 削弱、既有目錄或檔案可能權限太寬,故每次寫入都再 chmod(檔案經 handle 改)。
// 重用 handle:路徑上仍是同一個一般檔案就直接寫,所以檔案被改成不可寫(例如 exec 工具 chmod 0)也寫得進去;
// 路徑換成別的檔、被刪、換成 symlink 或特殊檔時關掉舊的重開(外部輪替後寫進新檔)。
// O_NOFOLLOW:audit.log 是 symlink 就開檔失敗(拒寫),不會寫到連結目標。
// O_NONBLOCK + 只收一般檔案:audit.log 是 FIFO 等特殊檔時立刻拒寫,不會在持鎖時卡住。
func appendLog(dir string, held *os.File, line []byte) (*os.File, error) {
	f, err := appendTo(dir, held, line)
	if err != nil && f != nil {
		f.Close()
		f = nil
	}
	return f, err
}

func appendTo(dir string, f *os.File, line []byte) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return f, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return f, err
	}
	p := filepath.Join(dir, "audit.log")
	if f != nil && !samePath(f, p) {
		f.Close()
		f = nil
	}
	if f == nil {
		var err error
		f, err = os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
		if err != nil {
			return nil, err
		}
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			if err == nil {
				err = errors.New("audit.log 不是一般檔案")
			}
			return f, err
		}
	}
	if err := f.Chmod(0o600); err != nil {
		return f, err
	}
	_, err := f.Write(line)
	return f, err
}

// samePath:路徑(不跟 symlink)現在是不是 f 開著的那個一般檔案。
func samePath(f *os.File, p string) bool {
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	fst, err := f.Stat()
	return err == nil && os.SameFile(st, fst)
}
