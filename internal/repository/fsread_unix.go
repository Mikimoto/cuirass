//go:build unix

package repository

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"syscall"
)

// openFlags:O_NONBLOCK 讓 FIFO 開檔不會卡住(裝置檔要看驅動程式);開好再對 handle Stat,只讀一般檔案。
const openFlags = os.O_RDONLY | syscall.O_NONBLOCK

// probeFlags:寫檔前確認這個行程真的能寫目標(不截斷);O_NONBLOCK 讓目標被換成 FIFO 時不卡住。
const probeFlags = os.O_WRONLY | syscall.O_NONBLOCK

// fdDir:從 fd 重新開檔用的目錄。
var fdDir = map[string]string{"linux": "/proc/self/fd/", "darwin": "/dev/fd/"}[runtime.GOOS]

// dirFlags:O_DIRECTORY 讓 FIFO、一般檔案立刻回 ENOTDIR,O_NONBLOCK 再保險一次;都不會卡住。
const dirFlags = os.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NONBLOCK

// openDirRoot 把資料夾開成 os.Root。os.OpenRoot 照名稱開、不帶 O_DIRECTORY,先 Stat 再開的空檔裡被換成 FIFO
// 會卡住:先用 dirFlags 開成 handle,再從 handle 開 root。跟 symlink(ReadDirs 本身是 symlink 是開發者的選擇)。
func openDirRoot(dir string) (*os.Root, error) {
	f, err := os.OpenFile(dir, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	return rootFromHandle(f, func() (*os.Root, error) { return os.OpenRoot(dir) })
}

// openDirRootIn 同 openDirRoot,開 top 底下的 rel(Root.OpenRoot 一樣不帶 O_DIRECTORY);跳不出 top。
func openDirRootIn(top *os.Root, rel string) (*os.Root, error) {
	f, err := top.OpenFile(rel, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	return rootFromHandle(f, func() (*os.Root, error) { return top.OpenRoot(rel) })
}

// rootFromHandle 從開好的資料夾 handle 開 os.Root(fdDir + fd),確認是同一個資料夾。沒有 fd 目錄可用
// (fdDir 空的平台、FreeBSD 沒掛 fdescfs、Linux 沒掛 /proc)時退回 byName 照名稱開:同一個資料夾的檢查還在,
// 只剩確認之後被換成 FIFO 會卡住的空檔(跟改之前一樣)。
func rootFromHandle(f *os.File, byName func() (*os.Root, error)) (*os.Root, error) {
	defer f.Close()
	var root *os.Root
	err := fs.ErrNotExist
	if fdDir != "" {
		root, err = os.OpenRoot(fdDir + strconv.Itoa(int(f.Fd())))
	}
	if errors.Is(err, fs.ErrNotExist) {
		root, err = byName()
	}
	if err != nil {
		return nil, err
	}
	fi, err1 := f.Stat()
	ri, err2 := root.Stat(".")
	if err1 != nil || err2 != nil || !os.SameFile(fi, ri) {
		_ = root.Close()
		return nil, errors.New("資料夾開啟途中被換掉了")
	}
	return root, nil
}
