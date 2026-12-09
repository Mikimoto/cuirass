//go:build linux || darwin

package sandbox

import (
	"os/exec"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// locker 依平台組出啟動子 process 的指令(還沒設 ExtraFiles、SysProcAttr、Dir、Stdout、Stderr,由父 process 補)。
// env 是最小環境,不含 CUIRASS_SANDBOX:標記由 locker 加。
// preamble 非 nil 時,父 process 在 run 之前先送一則帶它的 lock 訊息(Linux 第一段);macOS 回 nil。
type locker interface {
	command(self string, env []string, plan lockPlan) (cmd *exec.Cmd, preamble *lockPlan, err error)
}

// lockPlan 是這次呼叫子 process 能碰什麼。路徑都已 filepath.EvalSymlinks;CovDir 只在 test build 填。
type lockPlan struct {
	Effects            entity.Effects
	Read, Write, Exec  []string
	Temp, Self, CovDir string
}

// hooks 是測試掛鉤:只有帶 cuirass_internal_test tag 編譯的 testing_unix.go 在 init 設定,正式 binary 的 testHooks 永遠是 nil。
type hooks struct {
	nolock   func() bool   // 子 process:跳過上鎖與自我檢查
	covDir   func() string // 父 process:子 process 的 GOCOVERDIR(已 EvalSymlinks;沒有就空字串)
	childEnv []string      // 父 process:子 process 另加的環境變數
}

var testHooks *hooks
