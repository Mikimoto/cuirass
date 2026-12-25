package sandbox

import "slices"

type pidMeter struct{ pid int }

func newMeter(pid int) meter { return pidMeter{pid} }

func canMeasure() error { return measureSelf() }

// sample 先加總 phys_footprint;超過 limit 才用平分共用頁的數字再算一次。
func (m pidMeter) sample(stop <-chan struct{}, limit uint64) (u used, err error) {
	ids, err := groupPids(m.pid)
	if err != nil {
		return u, err
	}
	if !slices.Contains(ids, m.pid) {
		ids = append(ids, m.pid) // 換了群組也算
	}
	use := make([]uint64, len(ids))
	for i, p := range ids {
		n, err := footprint(p)
		// 其他成員量不到,當作剛結束
		if err != nil && p == m.pid && !pidDead(p) {
			return u, err
		}
		use[i] = n
		u.mem += n
	}
	u.procs = len(ids)
	if u.mem <= limit {
		return u, nil
	}
	u.mem = 0
	all, foot := make([]regions, 0, len(ids)), make([]uint64, 0, len(ids))
	for i, p := range ids {
		rs, ok := readRegions(stop, p)
		if !ok && pidDead(p) {
			u.gone += use[i]
			continue
		}
		rs.full = rs.full || !ok // 讀不到:照原本的數字算
		all, foot = append(all, rs), append(foot, use[i])
	}
	top := uint64(0)
	for i, n := range splitShared(all, foot) {
		u.mem += n
		top = max(top, foot[i])
	}
	// 單一 process 自己的數字沒有重複算,一定用了這麼多
	u.mem = max(u.mem, top)
	return u, nil
}
