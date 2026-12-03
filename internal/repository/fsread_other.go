//go:build !unix

package repository

import "os"

// openFlags:非 unix(Windows)沒有開 FIFO 卡住的問題,只靠開檔後的 IsRegular 檢查。
const openFlags = os.O_RDONLY
