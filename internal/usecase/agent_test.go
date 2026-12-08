//go:build test

package usecase

import (
	"slices"
	"testing"
)

// header 值頭尾的空格與 tab 會被去掉:net/http 送出前也會修剪,存原值的話對方回顯修剪後的金鑰就遮不到。
func TestCheckHTTPHeadersTrimsValue(t *testing.T) {
	out, secrets, err := checkHTTPHeaders(map[string]map[string]string{"h": {"X-Key": "\tmy-private-credential-789\t"}}, []string{"h"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = "my-private-credential-789"
	if out["h"]["X-Key"] != want || !slices.Equal(secrets, []string{want}) {
		t.Fatalf("%q %q", out["h"]["X-Key"], secrets)
	}
}
