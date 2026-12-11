//go:build !unix

package repository

import (
	"errors"
	"os"
)

// 沒有 O_NOFOLLOW 的平台(Windows)擋不住 symlink,寧可拒寫。
func appendLog(string, *os.File, []byte) (*os.File, error) {
	return nil, errors.New("此平台不支援 O_NOFOLLOW")
}
