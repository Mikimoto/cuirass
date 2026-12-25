package sandbox

import "slices"

type pidMeter struct{ pid int }

func newMeter(pid int) meter { return pidMeter{pid} }

func canMeasure() error { return measureSelf() }

// sample 先加總 phys_footprint;超過 max 才用平分共用頁的數字再算一次。
func (m pidMeter) sample(stop <-chan struct{}, max uint64) (procs int, mem uint64, err error) {
	ids, err := groupPids(m.pid)
	if err != nil {
		return 0, 0, err
	}
	if !slices.Contains(ids, m.pid) {
		ids = append(ids, m.pid) // 換了群組也算
	}
	use := make([]uint64, len(ids))
	for i, p := range ids {
		n, err := footprint(p)
		// 其他成員量不到,當作剛結束
		if err != nil && p == m.pid && !pidDead(p) {
			return 0, 0, err
		}
		use[i] = n
		mem += n
	}
	if mem <= max {
		return len(ids), mem, nil
	}
	mem = 0
	for i, p := range ids {
		if stopped(stop) {
			return len(ids), 0, nil
		}
		mem += splitFootprint(p, use[i])
	}
	return len(ids), mem, nil
}
