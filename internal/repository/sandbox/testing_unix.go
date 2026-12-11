//go:build cuirass_internal_test && (linux || darwin)

package sandbox

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// 測試掛鉤只在專案專用的 cuirass_internal_test build:正式 binary 與下游專案的 -tags test 建置都沒有 nolock 分支,也不帶 GOCOVERDIR。
func init() {
	testHooks = &hooks{
		nolock: func() bool { return os.Getenv("CUIRASS_SANDBOX_TEST") == "nolock" },
		covDir: func() string {
			// 指到父 process 的 -test.gocoverdir:子 process os.Exit 時寫出的計數由 go test 自動併進 coverage.out
			f := flag.Lookup("test.gocoverdir")
			if f == nil || f.Value.String() == "" {
				return ""
			}
			d, err := filepath.EvalSymlinks(f.Value.String())
			if err != nil {
				return ""
			}
			return d
		},
		// -race 的 binary 結束時預設睡 1 秒等其他 goroutine 回報;子 process 每次呼叫都會多等,測試整套變慢
		childEnv: []string{"GORACE=atexit_sleep_ms=0"},
	}
}

// NewTestRunner 與沙箱 runner 工廠同形,可直接注入 usecase.NewAgent;子 process 不上鎖(CUIRASS_SANDBOX_TEST=nolock)。
func NewTestRunner(exec []string, audit entity.AuditSink) (usecase.ToolRunner, error) {
	r, err := newRunnerWith(testLocker{}, exec, audit)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// testLocker 不上鎖。preamble 為 true 時照 Linux 的形狀走第一段(先送 lock 再送 run)。
type testLocker struct{ preamble bool }

func (l testLocker) command(self string, env []string, plan lockPlan) (*exec.Cmd, *lockPlan, error) {
	stage, pre := "2", (*lockPlan)(nil)
	if l.preamble {
		stage, pre = "1", &plan
	}
	cmd := exec.Command(self)
	cmd.Env = append([]string{"CUIRASS_SANDBOX=" + stage, "CUIRASS_SANDBOX_TEST=nolock"}, env...)
	return cmd, pre, nil
}
