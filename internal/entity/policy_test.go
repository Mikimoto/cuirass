//go:build test

package entity

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// DefaultLimits() 與 golden 逐欄相同(PerTool nil = {})。
func TestDefaultLimitsGolden(t *testing.T) {
	want := loadGolden(t, []goldenCase{{Fn: "defaultLimits"}})
	l := DefaultLimits()
	if l.PerTool != nil {
		t.Fatal("DefaultLimits().PerTool 應為 nil,避免複製後寫到共用的 map")
	}
	got, _ := json.Marshal(map[string]any{
		"perTurn": l.PerTurn, "perSession": l.PerSession, "perToolPerTurn": map[string]int{}, "turnTimeoutMs": l.TurnTimeoutMs,
		"maxOutputTokens": l.MaxOutputTokens, "toolResultBytes": l.ToolResultBytes, "maxModelCallsPerTurn": l.MaxModelCallsPerTurn,
	})
	if !reflectEqual(normalize(t, got), normalize(t, want[0])) {
		t.Fatalf("go: %s\nts: %s", got, want[0])
	}
}

func TestValidityFrom(t *testing.T) {
	ctx := context.Background()
	if err := ValidityFrom(ctx); err != nil {
		t.Fatalf("沒放 check 應回 nil,收到 %v", err)
	}
	v := WithValidity(ctx, func() error { return ErrRevoked })
	if err := ValidityFrom(v); !errors.Is(err, ErrRevoked) {
		t.Fatalf("應回 ErrRevoked,收到 %v", err)
	}
	if err := ValidityFrom(WithCaller(v, "main", "w")); !errors.Is(err, ErrRevoked) {
		t.Fatalf("WithCaller 之後仍應取得 check,收到 %v", err)
	}
	if DefaultLimits().ConsentTimeoutMs != 120000 {
		t.Fatalf("ConsentTimeoutMs 預設應為 120000,收到 %d", DefaultLimits().ConsentTimeoutMs)
	}
}
