//go:build unix && !linux

package repository

// repairMode 把被改成不可寫的 audit.log 改回 0600。經 os.Root:Chmod 帶 AT_SYMLINK_NOFOLLOW,symlink 只在稽核目錄裡解析。
// hardlink 數不是 1(可能是目錄外某個檔的 hardlink)就不改。沒有 O_PATH,檢查與 chmod 是兩次照名稱的操作:
// 中間 audit.log 被換成目錄外某個檔的 hardlink(要有稽核目錄的寫入權)時,那個檔的權限可能被改;開檔時再檢查一次,不會寫進去。
// macOS 的沙箱 profile 本來就擋工具 chmod,工具改不出要修的 0 權限。
func repairMode(dir string) bool {
	r, err := openDirRoot(dir) // 先以 O_DIRECTORY|O_NONBLOCK 開資料夾再從 fd 路徑開 root:被換成 FIFO 不會卡住(這時拿著稽核鎖);沒有 fd 路徑時退回照名稱開,兩次開啟之間被換掉仍會卡住
	if err != nil {
		return false
	}
	defer r.Close()
	st, err := r.Lstat("audit.log")
	return err == nil && st.Mode().IsRegular() && singleLink(st) && r.Chmod("audit.log", 0o600) == nil
}
