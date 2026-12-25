//go:build linux || darwin

package sandbox

import (
	"errors"
	"os"
	"time"

	"github.com/Mikimoto/cuirass/internal/usecase"
)

const (
	watchRest    = 20 * time.Millisecond
	watchRestMax = 200 * time.Millisecond
	watchMisses  = 5 // 連續量不到幾次就停掉
)

// meter 量一次工具呼叫用的資源:跑工具的子 process 加上它的 process 群組。
type meter interface {
	// sample 回 process 數(含殭屍)與記憶體(bytes)。max 是記憶體上限:沒超過時可以回粗估(共用的部分重複算)。
	// 只有子 process 還活著卻量不到時才回錯;它已經結束不算錯。
	sample(max uint64) (procs int, mem uint64, err error)
}

// measureSelf 量自己一次。量到 0 也算量不到:核心沒給數字的話,上限會靜靜失效。
func measureSelf() error {
	// max 給 0:Linux 兩步都走到
	_, mem, err := newMeter(os.Getpid()).sample(0)
	if err == nil && mem == 0 {
		err = errors.New("記憶體量到 0")
	}
	return err
}

// watch 定期量,超過上限就回原因(usecase.Limit*);stop 關閉時回空字串。
func watch(stop <-chan struct{}, m meter, memMB, procs int) string {
	max := uint64(min(memMB, 1<<40)) << 20 // 夾住:換成 bytes 不溢位
	misses := 0
	for {
		start := time.Now()
		n, mem, err := m.sample(max)
		took := time.Since(start)
		switch {
		case err != nil:
			if misses++; misses >= watchMisses {
				return usecase.LimitUnmeasurable
			}
		case n > procs:
			return usecase.LimitProcesses
		case mem > max:
			return usecase.LimitMemory
		default:
			misses = 0
		}
		select {
		case <-stop:
			return ""
		case <-time.After(rest(took)):
		}
	}
}

// rest 是量完要休息多久:量得久就休息久,最多用掉約一成核心。有上限:機器很忙時量一次可能被卡住幾百毫秒,
// 照比例休息會有好幾秒沒人看著。
func rest(took time.Duration) time.Duration {
	if took <= watchRest/10 {
		return watchRest
	}
	return min(10*took, watchRestMax)
}
