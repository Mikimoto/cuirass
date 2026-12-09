//go:build test && !cuirass_internal_test

package root_test

import "testing"

// 用 testing.go 旁路的測試(e2e、options、units)只在 cuirass_internal_test tag 下編譯;少了 tag 會默默略過,
// 覆蓋率下限也會跟著掉。照 tests/notag_test.go 的做法直接失敗。
func TestRequiresInternalTestTag(t *testing.T) {
	t.Fatal("要帶 -tags test,cuirass_internal_test:go test -tags test,cuirass_internal_test ./...")
}
