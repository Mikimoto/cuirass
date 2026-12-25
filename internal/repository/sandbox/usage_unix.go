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
	watchMisses  = 5 // 連續量不到、或連續只有加上 gone 才超過,幾次就停掉
)

// used 是量一次的結果。
type used struct {
	procs int    // 含殭屍
	mem   uint64 // bytes
	gone  uint64 // 量到一半就結束的 process 開始時的記憶體:可能已經還了,也可能剛交給下一代
}

// meter 量一次工具呼叫用的資源:跑工具的子 process 加上它的 process 群組。
type meter interface {
	// sample 量一次。max 是記憶體上限:沒超過時可以回粗估(共用的部分重複算)。
	// stop 關閉時可以提早返回,數字不用管。只有子 process 還活著卻量不到時才回錯;它已經結束不算錯。
	sample(stop <-chan struct{}, max uint64) (used, error)
}

// measureSelf 量自己一次。量到 0 也算量不到:核心沒給數字的話,上限會靜靜失效。
func measureSelf() error {
	// max 給 0:Linux 兩步都走到
	u, err := newMeter(os.Getpid()).sample(nil, 0)
	if err == nil && u.mem == 0 {
		err = errors.New("記憶體量到 0")
	}
	return err
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// watch 定期量,超過上限就回原因(usecase.Limit*);stop 關閉時回空字串。
func watch(stop <-chan struct{}, m meter, memMB, procs int) string {
	max := uint64(min(memMB, 1<<40)) << 20 // 夾住:換成 bytes 不溢位
	misses, doubts := 0, 0
	for {
		start := time.Now()
		u, err := m.sample(stop, max)
		took := time.Since(start)
		switch {
		case err != nil:
			if misses++; misses >= watchMisses {
				return usecase.LimitUnmeasurable
			}
		case u.procs > procs:
			return usecase.LimitProcesses
		case u.mem > max:
			return usecase.LimitMemory
		case u.mem+u.gone > max:
			// 一次可能只是共用記憶體的 worker 剛好結束;每次都這樣,就是一直換程式拿著同一塊記憶體
			misses = 0
			if doubts++; doubts >= watchMisses {
				return usecase.LimitMemory
			}
		default:
			misses, doubts = 0, 0
		}
		select {
		case <-stop:
			return ""
		case <-time.After(rest(took)):
		}
	}
}

// rest 是量完要休息多久:量得久就休息久,少用一點核心。有上限:機器很忙、或很多 process 共用大量記憶體時,
// 量一次可能要幾百毫秒以上,照比例休息會有好幾秒沒人看著。
func rest(took time.Duration) time.Duration {
	if took <= watchRest/10 {
		return watchRest
	}
	return min(10*took, watchRestMax)
}
