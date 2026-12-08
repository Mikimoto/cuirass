//go:build !unix

package repository

import "os"

// openFlags:非 unix(Windows)沒有開 FIFO 卡住的問題,只靠開檔後的 IsRegular 檢查。
const openFlags = os.O_RDONLY

// probeFlags:寫檔前確認這個行程真的能寫目標(不截斷)。
const probeFlags = os.O_WRONLY

// openDirRoot:非 unix(Windows)沒有開 FIFO 卡住的問題,照名稱開。
func openDirRoot(dir string) (*os.Root, error) { return os.OpenRoot(dir) }

// openDirRootIn:同 openDirRoot,開 top 底下的 rel。
func openDirRootIn(top *os.Root, rel string) (*os.Root, error) { return top.OpenRoot(rel) }
