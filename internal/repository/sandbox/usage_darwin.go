package sandbox

import "slices"

type pidMeter struct{ pid int }

func newMeter(pid int) meter { return pidMeter{pid} }

func canMeasure() error { return measureSelf() }

// sample 先加總 phys_footprint;超過 limit 才用平分共用頁的數字再算一次。
func (m pidMeter) sample(stop <-chan struct{}, limit uint64, maxProcs int) (u used, err error) {
	ids, err := groupPids(m.pid)
	if err != nil {
		return u, err
	}
	if !slices.Contains(ids, m.pid) {
		ids = append(ids, m.pid) // 換了群組也算
	}
	if u.procs = len(ids); u.procs > maxProcs {
		return u, nil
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
	if u.mem <= limit {
		return u, nil
	}
	u.mem = 0
	all, foot := make([]regions, 0, len(ids)), make([]uint64, 0, len(ids))
	for i, p := range ids {
		rs, ok := readRegions(stop, p)
		if !ok {
			// 正在結束(可能還不是殭屍):記憶體已經還了,只剩 top 會看它。子 process 還活著卻讀不到時照原本的數字算
			rs = regions{full: p == m.pid && !pidDead(p)}
			if !rs.full {
				continue
			}
		}
		all, foot = append(all, rs), append(foot, use[i])
	}
	for _, n := range splitShared(stop, all, foot) {
		u.mem += n
	}
	// 單一 process 自己的數字沒有重複算,一定用了這麼多:量到一半就結束的也算
	u.mem = max(u.mem, slices.Max(use))
	return u, nil
}
