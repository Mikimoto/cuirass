package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// sbLocker 用 sandbox-exec 包住子 process:從第一個指令就在 profile 裡,沒有第一段。
// macOS 沒有 /proc/self/exe,sandbox-exec 只能照路徑啟動 self;self 記下建立時的檔案,每次啟動前比對。
type sbLocker struct{ self os.FileInfo }

// newLocker 試跑一次 sandbox-exec;不存在或跑不起來(含已在 App Sandbox 裡)就回錯,不退回不上鎖。
func newLocker() (locker, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return nil, err
	}
	return newLockerAt(sandboxExec, self)
}

func newLockerAt(path, self string) (locker, error) {
	if err := exec.Command(path, "-p", "(version 1)(allow default)", "/usr/bin/true").Run(); err != nil {
		return nil, errors.New("這台機器不能用沙箱:sandbox-exec 無法執行")
	}
	st, err := os.Stat(self)
	if err != nil {
		return nil, err
	}
	return sbLocker{self: st}, nil
}

// command 先確認 self 還是建立時那個檔:執行中被換成別版就回錯(runner 記 sandbox_spawn_failed),要重啟 agent。
// ponytail: 比的是 inode,原地覆寫同一個檔抓不到;部署用 rename 換檔才偵測得到。
func (l sbLocker) command(self string, env []string, plan lockPlan) (*exec.Cmd, *lockPlan, error) {
	if st, err := os.Stat(self); err != nil || !os.SameFile(st, l.self) {
		return nil, nil, fmt.Errorf("執行檔 %s 在啟動後被換掉,要重啟 agent", self)
	}
	prof, defs := profile(plan)
	args := append(append([]string{"-p", prof}, defs...), self)
	cmd := exec.Command(sandboxExec, args...)
	cmd.Env = append([]string{"CUIRASS_SANDBOX=2"}, env...)
	return cmd, nil, nil
}

// selfCheck:讀 selfCheckPath 必須被沙箱以 EPERM 拒絕。讀得到、或是別的錯誤(例如不存在),都不能證明鎖住了。
func selfCheck() error {
	f, err := os.Open(selfCheckPath)
	if err == nil {
		f.Close()
	}
	if !errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("自我檢查沒過:讀 %s 要被沙箱拒絕,結果是 %v", selfCheckPath, err)
	}
	return nil
}
