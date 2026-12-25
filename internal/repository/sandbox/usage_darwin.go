package sandbox

import "slices"

type pidMeter struct{ pid int }

func newMeter(pid int) meter { return pidMeter{pid} }

func canMeasure() error { return measureSelf() }

func (m pidMeter) sample(uint64) (procs int, mem uint64, err error) {
	ids, err := groupPids(m.pid)
	if err != nil {
		return 0, 0, err
	}
	if !slices.Contains(ids, m.pid) {
		ids = append(ids, m.pid) // 換了群組也算
	}
	for _, p := range ids {
		n, err := footprint(p)
		// 其他成員量不到,當作剛結束
		if err != nil && p == m.pid && !pidDead(p) {
			return 0, 0, err
		}
		mem += n
	}
	return len(ids), mem, nil
}
