//go:build !linux && !darwin

package cuirass

import (
	"fmt"
	"os"
)

// childMain:這個平台沒有沙箱,不執行沒上鎖的工具。
func childMain() {
	fmt.Fprintln(os.Stderr, "這個平台沒有沙箱")
	os.Exit(2)
}
