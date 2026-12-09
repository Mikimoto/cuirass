//go:build test && cuirass_internal_test

package root_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"testing"

	. "github.com/Mikimoto/cuirass"
	"github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

// AgentOptions.NumberUnits:不合法 New 回 error;合法的同一份給驗證器(VerifyCtx.Units)與遮蔽。
func TestNewNumberUnits(t *testing.T) {
	base := func(units []NumberUnit, ps ...*Provider) AgentOptions {
		if len(ps) == 0 {
			ps = []*Provider{WrapProvider(stub.New(stub.Options{Name: "local", Privacy: Local}))}
		}
		return AgentOptions{Providers: ps, System: func() string { return "s" }, NumberUnits: units}
	}
	t.Run("不合法回 error", func(t *testing.T) {
		for _, us := range [][]NumberUnit{
			{{Name: "", Mult: 10}}, {{Name: "ABCDEFGHIJKLMNOPQ", Mult: 10}}, {{Name: "K1", Mult: 10}}, {{Name: "億", Mult: 10}},
			{{Name: "K", Mult: 1e3}, {Name: "K", Mult: 1e6}}, {{Name: "K", Mult: 1}}, {{Name: "K", Mult: 0.5}},
			{{Name: "K", Mult: math.Inf(1)}}, {{Name: "K", Mult: math.NaN()}},
		} {
			if a, err := New(base(us)); err == nil || !strings.HasPrefix(err.Error(), "number_units:") {
				t.Errorf("%v:err=%v agent=%v", us, err, a)
			}
		}
		if _, err := New(base([]NumberUnit{{Name: "ABCDEFGHIJKLMNOP", Mult: 2}, {Name: "k", Mult: 1e3}})); err != nil {
			t.Errorf("合法的回錯:%v", err)
		}
	})
	t.Run("驗證器與遮蔽拿到同一份", func(t *testing.T) {
		var mu sync.Mutex
		var reqs []usecase.LLMRequest
		capture := func(r usecase.LLMRequest) { mu.Lock(); reqs = append(reqs, r); mu.Unlock() }
		script := []stub.Step{{Text: "好"}, {Text: "好"}}
		local := WrapProvider(stub.New(stub.Options{Name: "local", Privacy: Local, Script: &script}))
		cloud := WrapProvider(stub.New(stub.Options{Name: "cloud", Privacy: Remote, Script: &script, OnRequest: capture}))
		units := []NumberUnit{{Name: "SOL", Mult: 1e9}}
		var got [][]NumberUnit
		o := base(units, local, cloud)
		o.Masking = &Masking{Snapshot: func() ([]float64, error) { return []float64{1523000000}, nil }}
		o.Verifiers = []Verifier{func(_ context.Context, s string, vc VerifyCtx) (string, error) {
			mu.Lock()
			got = append(got, vc.Units)
			mu.Unlock()
			return s, nil
		}}
		agent, err := New(o)
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Dispose()
		units[0].Name = "XXX" // New 之後改呼叫端的切片不影響
		if err := agent.Prompt(context.Background(), "我有 1.5 SOL"); err != nil {
			t.Fatal(err)
		}
		agent.SetProvider("cloud")
		if err := agent.Prompt(context.Background(), "還有多少"); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(got) != 2 || len(got[0]) != 1 || got[0][0].Name != "SOL" || got[0][0].Mult != 1e9 {
			t.Fatalf("VerifyCtx.Units = %v", got)
		}
		if len(reqs) != 1 {
			t.Fatalf("cloud 請求 %d 次", len(reqs))
		}
		b, _ := json.Marshal(reqs[0].Messages)
		s := string(b)
		if strings.Contains(s, "1.5 SOL") || !strings.Contains(s, "▇▇ SOL") {
			t.Fatalf("1.5 SOL 沒遮:%s", s)
		}
	})
}
