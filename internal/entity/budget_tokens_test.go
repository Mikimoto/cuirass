//go:build test

package entity

import (
	"encoding/json"
	"strings"
	"testing"
)

func tokensOf(t *testing.T, b *Budget) int {
	t.Helper()
	n := b.Snapshot().Tokens
	if n == nil {
		t.Fatal("用量應該已知")
	}
	return *n
}

func reserves(b *Budget, n int) bool {
	_, ok := b.ReserveTokens(n)
	return ok
}

func TestBudgetTokens(t *testing.T) {
	limit := func(n int) Limits { return limitsWith(func(l *Limits) { l.TokensPerSession = &n }) }
	if DefaultLimits().TokensPerSession != nil {
		t.Fatal("預設不限制")
	}
	b := NewBudget(limit(100), nil)
	if !reserves(b, 90) || tokensOf(t, b) != 90 {
		t.Fatal("沒到上限要放行並預扣")
	}
	b.SettleTokens(90, 99)
	if !reserves(b, 50) {
		t.Fatal("99 < 100 還可以再一次")
	}
	b.SettleTokens(50, 1)
	if tokensOf(t, b) != 100 || reserves(b, 1) || tokensOf(t, b) != 100 {
		t.Fatal("剛好到上限就擋,被擋的不計數")
	}
	b.ResetTurn("main")
	if reserves(b, 0) {
		t.Fatal("換一輪不重算")
	}
	if reserves(NewBudget(limit(0), nil), 0) {
		t.Fatal("0 = 不准呼叫模型")
	}
	// 沒設上限也計數;加到頂就停住,不溢位
	b = NewBudget(DefaultLimits(), nil)
	for range 3 {
		if !reserves(b, maxSafeInteger) {
			t.Fatal("沒設上限不擋")
		}
	}
	if tokensOf(t, b) != maxSafeInteger {
		t.Fatal(tokensOf(t, b))
	}
	// 預扣太大被截住、或是負數時,先前的用量不能跟著不見
	for _, n := range []int{maxSafeInteger, 1 << 62, -1} {
		b = NewBudget(limit(1000), nil)
		b.SettleTokens(0, 600)
		r, reserved := b.ReserveTokens(n)
		if b.SettleTokens(r, 600); !reserved || tokensOf(t, b) != 1200 || reserves(b, 1) {
			t.Fatalf("預扣 %d:剩 %d", n, tokensOf(t, b))
		}
	}
	// 同時有好幾個預扣、加起來碰到頂時,先結算的用量不能被截掉
	b = NewBudget(DefaultLimits(), nil)
	b.SettleTokens(0, 100)
	r1, _ := b.ReserveTokens(maxSafeInteger)
	r2, _ := b.ReserveTokens(maxSafeInteger)
	if tokensOf(t, b) != maxSafeInteger {
		t.Fatal("讀出來的數字要在存檔的合法範圍內")
	}
	b.SettleTokens(r2, 20)
	if b.SettleTokens(r1, 10); tokensOf(t, b) != 130 {
		t.Fatal(tokensOf(t, b))
	}
	// 一直預扣不還也不溢位
	for range 3000 {
		b.ReserveTokens(maxSafeInteger)
	}
	if tokensOf(t, b) != maxSafeInteger {
		t.Fatal(tokensOf(t, b))
	}
	if raw, _ := json.Marshal(NewBudget(DefaultLimits(), nil).Snapshot()); !strings.Contains(string(raw), `"tokens":0`) {
		t.Fatalf("%s", raw)
	}
}

func TestBudgetTokensRestore(t *testing.T) {
	five := 5
	capped := limitsWith(func(l *Limits) { l.TokensPerSession = &five })
	from := func(js string) *BudgetState {
		var s BudgetState
		if err := json.Unmarshal([]byte(js), &s); err != nil {
			t.Fatal(err)
		}
		return &s
	}
	if b := NewBudget(capped, from(`{"session":1,"turn":{},"tokens":4}`)); !reserves(b, 1) || tokensOf(t, b) != 5 || reserves(b, 1) {
		t.Fatal("合法值照用")
	}
	// 舊存檔:沒設上限照常用、維持不知道;設了上限就擋
	old := from(`{"session":1,"turn":{}}`)
	if old.Exhausted || old.Tokens != nil {
		t.Fatalf("%+v", old)
	}
	b := NewBudget(DefaultLimits(), old)
	if !reserves(b, 3) || !b.Spend() {
		t.Fatal("沒設上限時舊存檔照常用")
	}
	b.SettleTokens(3, 1)
	if raw, _ := json.Marshal(b.Snapshot()); strings.Contains(string(raw), "tokens") {
		t.Fatalf("不知道的用量不能變成數字:%s", raw)
	}
	if reserves(NewBudget(capped, old), 1) {
		t.Fatal("不知道用量又設了上限要擋")
	}
	for _, bad := range []string{"null", "-1", "1.5", `"3"`, "9007199254740992", "[]", "true"} {
		if st := from(`{"session":1,"turn":{},"tokens":` + bad + `}`); !st.Exhausted {
			t.Errorf("tokens=%s 應該整個用完", bad)
		}
	}
	for _, n := range []int{-1, maxSafeInteger + 1} {
		b := NewBudget(capped, &BudgetState{Turn: map[string]TurnState{}, Tokens: &n})
		if s := b.Snapshot(); !s.Exhausted || s.Tokens != nil || reserves(b, 1) {
			t.Errorf("Tokens=%d:%+v", n, s)
		}
	}
	// 額度用完:設了 token 上限也不呼叫模型;沒設時跟以前一樣不擋
	locked := &BudgetState{Turn: map[string]TurnState{}, Exhausted: true, Tokens: new(int)}
	if reserves(NewBudget(capped, locked), 1) || !reserves(NewBudget(DefaultLimits(), locked), 1) {
		t.Fatal("鎖死狀態")
	}
	// 深複製
	n := 1
	b = NewBudget(capped, &BudgetState{Turn: map[string]TurnState{}, Tokens: &n})
	n = 99
	*b.Snapshot().Tokens = 77
	if tokensOf(t, b) != 1 {
		t.Fatal("要複製")
	}
}

func TestSessionTokensRoundTrip(t *testing.T) {
	key := []byte(strings.Repeat("k", SessionKeyMin))
	seven := 7
	for name, in := range map[string]BudgetState{
		"有用量": {Session: 1, Turn: map[string]TurnState{}, Tokens: &seven},
		"舊存檔": {Session: 1, Turn: map[string]TurnState{}},
		"鎖死":  {Exhausted: true, Turn: map[string]TurnState{}, Tokens: &seven},
	} {
		blob, err := EncodeSession(key, SessionState{Budget: in, Mask: NewMaskSet(), Book: NewNumberBook(DefaultNumberBookMax)})
		if err != nil {
			t.Fatal(name, err)
		}
		st, why := DecodeSession(key, blob)
		if why != "" || st.Budget.Exhausted != in.Exhausted || (st.Budget.Tokens == nil) != (in.Tokens == nil) || in.Tokens != nil && *st.Budget.Tokens != 7 {
			t.Errorf("%s:%s %+v", name, why, st.Budget)
		}
	}
	payload := []byte(`{"messages":[],"budget":{"session":0,"turn":{},"tokens":null},"mask":[],"numbers":[],"data":[]}`)
	if _, why := DecodeSession(key, sealSession(key, sessionVersion, payload)); why != "content" {
		t.Fatal(why)
	}
}
