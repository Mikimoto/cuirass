//go:build unix

package repository

import (
	"os"
	"syscall"
)

// openFlags:O_NONBLOCK 讓 FIFO 開檔不會卡住(裝置檔要看驅動程式);開好再對 handle Stat,只讀一般檔案。
const openFlags = os.O_RDONLY | syscall.O_NONBLOCK

// probeFlags:寫檔前確認這個行程真的能寫目標(不截斷);O_NONBLOCK 讓目標被換成 FIFO 時不卡住。
const probeFlags = os.O_WRONLY | syscall.O_NONBLOCK
