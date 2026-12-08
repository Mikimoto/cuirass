//go:build !linux && !darwin

package cuirass

import "github.com/Mikimoto/cuirass/internal/usecase"

// newRunner:沒有沙箱的平台在同一個 process 跑工具,並寫 sandbox_unavailable;fs/exec 工具由 usecase 拒絕。
var newRunner = usecase.NoSandboxRunnerFactory

// runnerFactory:沒有沙箱,不檢查 SandboxMain 的登記(契約 tool-sandbox)。
func runnerFactory([]ToolDef) func([]string, AuditSink) (usecase.ToolRunner, error) { return newRunner }
