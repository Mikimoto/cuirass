//go:build linux || darwin

package cuirass

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Mikimoto/cuirass/internal/repository/sandbox"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// newRunner:Linux、macOS 上每個工具呼叫都在沙箱的子 process 裡跑(契約 tool-sandbox),沒有選項或旁路能換掉。
var newRunner = sandbox.NewRunner

// runnerFactory 包住 New 收到的工具,交給 usecase.NewAgent 當 runner 工廠。usecase 只在 Tools 非空、
// 既有檢查都過之後才呼叫它;它先做 SandboxMain 的登記檢查,過了才建 runner(newLocker 的錯誤原樣回)。
func runnerFactory(tools []ToolDef) func([]string, AuditSink) (usecase.ToolRunner, error) {
	return func(exec []string, audit AuditSink) (usecase.ToolRunner, error) {
		if err := checkRegistered(tools); err != nil {
			return nil, err
		}
		return newRunner(exec, audit)
	}
}

// checkRegistered:每個工具都要用 SandboxMain 登記,Effects、HostCalls、HTTPAuth 與登記的那份相同。
// 父 process 依 AgentOptions.Tools 的宣告給能力、子 process 跑登記的那份,兩份宣告不同就等於宣告與實際執行的程式對不上。
func checkRegistered(tools []ToolDef) error {
	if !sandbox.Registered() {
		return errors.New("有工具時要先在 main 開頭呼叫 cuirass.SandboxMain")
	}
	if err := sandbox.Err(); err != nil {
		return err
	}
	for _, t := range tools {
		r, ok := sandbox.Lookup(t.Name)
		if !ok {
			return fmt.Errorf("工具 %s 沒有用 SandboxMain 登記", t.Name)
		}
		if r.Effects != t.Effects || !slices.Equal(r.HostCalls, t.HostCalls) || !slices.Equal(r.HTTPAuth, t.HTTPAuth) {
			return fmt.Errorf("工具 %s 與 SandboxMain 登記的宣告不一致", t.Name)
		}
	}
	return nil
}
