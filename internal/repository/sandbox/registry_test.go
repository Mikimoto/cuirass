//go:build test

package sandbox

import (
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

func TestRegistry(t *testing.T) {
	ResetForTest()
	t.Cleanup(ResetForTest)
	if Registered() || Err() != nil {
		t.Fatal("重設後要是沒登記、沒錯誤")
	}
	hc := []string{"h"}
	if err := Register([]entity.ToolDef{{Name: "a", Effects: entity.EffectsNone, HostCalls: hc}, {Name: "b"}}); err != nil {
		t.Fatal(err)
	}
	hc[0] = "改掉"
	if d, ok := Lookup("a"); !ok || d.Name != "a" || d.HostCalls[0] != "h" {
		t.Fatalf("Lookup(a) = %+v, %v(要深複製)", d, ok)
	}
	if _, ok := Lookup("c"); ok {
		t.Fatal("沒登記的名稱不該找到")
	}
	if !Registered() {
		t.Fatal("Register 後 Registered 要是 true")
	}
	err := Register([]entity.ToolDef{{Name: "c"}})
	if err == nil || err.Error() != "SandboxMain 只能呼叫一次" || Err() == nil || Err().Error() != err.Error() {
		t.Fatalf("第二次 = %v, Err = %v", err, Err())
	}
	if _, ok := Lookup("c"); ok {
		t.Fatal("第二次的工具不該登記")
	}

	ResetForTest()
	if Registered() || Err() != nil {
		t.Fatal("ResetForTest 要清旗標與錯誤")
	}
	err = Register([]entity.ToolDef{{Name: "x"}, {Name: "y"}, {Name: "x"}})
	if err == nil || err.Error() != "SandboxMain 的工具名重複:x" || Err() != err || !Registered() {
		t.Fatalf("重複 = %v, Err = %v", err, Err())
	}
	// 先記下的錯誤留著:之後再呼叫也不蓋掉
	if err2 := Register(nil); err2 == nil || Err() != err {
		t.Fatalf("錯誤要留第一個:%v, %v", err2, Err())
	}
}
