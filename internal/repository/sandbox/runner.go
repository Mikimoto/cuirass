//go:build linux || darwin

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// NewRunner 是 Linux、macOS 的沙箱 runner 工廠(形狀同 usecase.NewAgent 的 newRunner):
// 先驗 Policy.Exec,再確認這台機器能上鎖(newLocker 的錯誤原樣回)、量得到工具用的資源,才組 runner。不會退回不上鎖。
func NewRunner(exec []string, audit entity.AuditSink) (usecase.ToolRunner, error) {
	return newRunnerFrom(newLocker, exec, audit)
}

// probeUsage 確認量得到工具用的資源;測試會換掉。
var probeUsage = canMeasure

func newRunnerFrom(newLk func() (locker, error), exec []string, audit entity.AuditSink) (usecase.ToolRunner, error) {
	if err := checkExec(exec); err != nil {
		return nil, err
	}
	lk, err := newLk()
	if err != nil {
		return nil, err
	}
	if probeUsage() != nil {
		return nil, errors.New("這台機器不能用沙箱:量不到工具用的資源")
	}
	r, err := newRunnerWith(lk, exec, audit)
	if err != nil {
		return nil, err // 明確回 nil 介面:nil 的 *runner 包進介面不等於 nil
	}
	return r, nil
}

// checkExec:每項是絕對路徑、Clean 過、EvalSymlinks 後 Lstat 是一般檔案(資料夾、裝置、FIFO 都不收)。
func checkExec(exec []string) error {
	for _, p := range exec {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("policy.exec: 必須是絕對路徑:%q", p)
		}
		if filepath.Clean(p) != p {
			return fmt.Errorf("policy.exec: 必須是 Clean 過的路徑:%q", p)
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return fmt.Errorf("policy.exec: 不存在或無法解析:%q", p)
		}
		if st, err := os.Lstat(real); err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("policy.exec: 不是一般檔案:%q", p)
		}
	}
	return nil
}
