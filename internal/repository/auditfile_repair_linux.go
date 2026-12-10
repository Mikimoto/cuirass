package repository

import (
	"strconv"
	"syscall"
)

// oPath 是 Linux 的 O_PATH。標準函式庫 syscall 只在部分架構(例如 arm64)定義,Go 支援的 Linux 架構值都是 0x200000。
const oPath = 0x200000

// repairMode 把被改成不可寫的 audit.log 改回 0600。經 os.Root 以 O_PATH|O_NOFOLLOW 開出 handle(不需要讀寫權,
// symlink 不跟),對這個 handle fstat 確認是只有一個 hardlink 的一般檔案,再經 /proc/self/fd 對同一個 inode chmod:
// 檢查與改權限是同一個檔,中間被換成目錄外某個檔的 hardlink 或 symlink 也改不到。沒有 /proc 就不修(稽核照規則 warn)。
func repairMode(dir string) bool {
	r, err := openDirRoot(dir) // 先以 O_DIRECTORY|O_NONBLOCK 開資料夾再從 fd 路徑開 root:被換成 FIFO 不會卡住(這時拿著稽核鎖);沒有 fd 路徑時退回照名稱開,兩次開啟之間被換掉仍會卡住
	if err != nil {
		return false
	}
	defer r.Close()
	f, err := r.OpenFile("audit.log", oPath|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !singleLink(st) {
		return false
	}
	return syscall.Chmod("/proc/self/fd/"+strconv.Itoa(int(f.Fd())), 0o600) == nil
}
