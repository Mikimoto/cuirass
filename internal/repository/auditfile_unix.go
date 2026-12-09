//go:build unix

package repository

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// appendLog 把 line 附加到 dir/audit.log,回之後要重用的 handle(可能跟錯誤一起回;nil 表示下次重開)。
// 目錄 0700、檔案 0600;mode 會被 umask 削弱、既有目錄或檔案可能權限太寬,故每次寫入都再 chmod(檔案經 handle 改)。
// 重用 handle:檔案或目錄被改成不可寫、不可進入(例如 exec 工具 chmod 0)也寫得進去。只有確定路徑上已經不是這個檔
// (不存在、換成別的檔、symlink 或特殊檔)才關掉重開(外部輪替後寫進新檔);建目錄或 Lstat 的其他失敗(上層暫時
// 不可進入)不丟 handle:丟了之後若檔案也被改成 0,重開永遠被拒,稽核就永久壞掉。
// O_NOFOLLOW:audit.log 是 symlink 就開檔失敗(拒寫),不會寫到連結目標。
// O_NONBLOCK + 只收一般檔案:audit.log 是 FIFO 等特殊檔時立刻拒寫,不會在持鎖時卡住。
func appendLog(dir string, f *os.File, line []byte) (*os.File, error) {
	dirErr := os.MkdirAll(dir, 0o700)
	if dirErr == nil {
		dirErr = os.Chmod(dir, 0o700)
	}
	p := filepath.Join(dir, "audit.log")
	if f != nil && replaced(f, p) {
		f.Close()
		f = nil
	}
	if f == nil {
		if dirErr != nil {
			return nil, dirErr
		}
		var err error
		f, err = openLog(p)
		if errors.Is(err, fs.ErrPermission) && repairMode(dir) {
			f, err = openLog(p)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := f.Chmod(0o600); err != nil {
		return f, err
	}
	_, err := f.Write(line)
	return f, err
}

func openLog(p string) (*os.File, error) {
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || !singleLink(st) {
		f.Close()
		if err == nil {
			err = errors.New("audit.log 不是只有一個連結的一般檔案")
		}
		return nil, err
	}
	return f, nil
}

// singleLink:檔案只有一個 hardlink。audit.log 若是稽核目錄外某個檔的 hardlink,改權限或寫入都會落到目錄外的檔,一律拒絕。
func singleLink(st fs.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && uint64(sys.Nlink) == 1
}

// replaced:確定路徑(不跟 symlink)上已經不是 f 開著的那個一般檔案。Lstat 的其他錯誤(例如 EACCES)確認不了,當成沒換。
func replaced(f *os.File, p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	}
	fst, err := f.Stat()
	return err == nil && (!st.Mode().IsRegular() || !os.SameFile(st, fst))
}

// repairMode 把被改成不可寫的 audit.log 改回 0600。經 os.Root:Chmod 帶 AT_SYMLINK_NOFOLLOW,symlink 只在稽核目錄裡解析,
// 檢查之後被換成指向目錄外的 symlink 也改不到目錄外。不是自己的檔,核心回 EPERM。
// hardlink 數不是 1(可能是目錄外某個檔的 hardlink)就不改:hardlink 就是目錄外那個檔本身,os.Root 擋不住。
func repairMode(dir string) bool {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer r.Close()
	st, err := r.Lstat("audit.log")
	return err == nil && st.Mode().IsRegular() && singleLink(st) && r.Chmod("audit.log", 0o600) == nil
}
