//go:build !test

package cuirass_test

import "testing"

func TestRequiresTestTag(t *testing.T) {
	t.Fatal("要帶 -tags test,cuirass_internal_test:go test -tags test,cuirass_internal_test ./...")
}
