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

// 沙箱相關額度的預設值:工具逾時 60 秒、每次工具呼叫最多 32 次主機呼叫、2048 MiB、256 個 process。
func TestDefaultLimitsSandbox(t *testing.T) {
	if l := DefaultLimits(); l.ToolTimeoutMs != 60000 || l.HostCallsPerTool != 32 || l.ToolMemoryMB != 2048 || l.ToolProcesses != 256 {
		t.Fatalf("%+v", l)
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
	if err := ValidityFrom(WithCaller(v, "main", "w", 1)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("WithCaller 之後仍應取得 check,收到 %v", err)
	}
	if DefaultLimits().ConsentTimeoutMs != 120000 {
		t.Fatalf("ConsentTimeoutMs 預設應為 120000,收到 %d", DefaultLimits().ConsentTimeoutMs)
	}
}

// HTTPAuthFrom 拿到的是複本;沒放時 nil;內層的 WithHTTPAuth(含 nil)蓋掉外層。
func TestWithHTTPAuth(t *testing.T) {
	hosts := []string{"a.example"}
	ctx := WithHTTPAuth(context.Background(), hosts)
	hosts[0] = "改"
	if got := HTTPAuthFrom(ctx); len(got) != 1 || got[0] != "a.example" {
		t.Fatal(got)
	}
	if HTTPAuthFrom(context.Background()) != nil || HTTPAuthFrom(WithHTTPAuth(ctx, nil)) != nil {
		t.Fatal("應為 nil")
	}
}
