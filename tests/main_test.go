//go:build test

package cuirass_test

import (
	"os"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// TestMain 先用 SandboxMain 登記工具:沙箱的子 process 也是這個測試 binary,經這裡進 ChildMain。
func TestMain(m *testing.M) {
	cuirass.SandboxMain(allTools())
	os.Exit(m.Run())
}

// allTools 是這個測試 binary 用 SandboxMain 登記的工具;子 process 只找得到這裡的工具。
// 工具不能靠 closure 帶測試的區域變數:沙箱裡跑時碰不到,結果一律放進 ToolOutput 讓測試讀回。
func allTools() []cuirass.ToolDef {
	return []cuirass.ToolDef{confirmRun, egressFetch, fsreadRead, fswriteSave}
}
