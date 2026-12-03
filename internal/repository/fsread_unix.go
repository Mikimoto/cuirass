//go:build unix

package repository

import (
	"os"
	"syscall"
)

// openFlags:O_NONBLOCK 讓 FIFO 開檔不會卡住(裝置檔要看驅動程式);開好再對 handle Stat,只讀一般檔案。
const openFlags = os.O_RDONLY | syscall.O_NONBLOCK
