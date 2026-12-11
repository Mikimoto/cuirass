//go:build test

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// TestMain 照 main 先用 SandboxMain 登記工具:沙箱的子 process 也是這個測試 binary。
func TestMain(m *testing.M) {
	cuirass.SandboxMain([]cuirass.ToolDef{getPrice})
	os.Exit(m.Run())
}

func chat(t *testing.T, input string, steps ...cuirass.StubStep) string {
	t.Helper()
	p := cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: &steps})
	var out bytes.Buffer
	if err := run(strings.NewReader(input), &out, p); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// 兩輪都印出回答,空行後結束;串流與最終回答相同時不出現改寫提示。
func TestChatTwoTurns(t *testing.T) {
	out := chat(t, "hi\nbye\n\n", cuirass.StubStep{Text: "你好"}, cuirass.StubStep{Text: "再見"})
	if !strings.Contains(out, "你好") || !strings.Contains(out, "再見") || strings.Contains(out, "以這段為準") {
		t.Fatalf("%q", out)
	}
	if n := strings.Count(out, "> "); n != 3 {
		t.Fatalf("提示字元 %d 次:%q", n, out)
	}
}

// 工具開始與被擋都要印一行,不能靜默。
func TestChatToolEvents(t *testing.T) {
	out := chat(t, "2330?\n",
		cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}},
		cuirass.StubStep{Text: "台積電收盤價 1000 元"})
	if !strings.Contains(out, "[工具] get_price") || !strings.Contains(out, "1000") {
		t.Fatalf("%q", out)
	}
	// 每輪最多查 3 次,第 4 次被額度擋下
	call := cuirass.StubStep{ToolCall: &cuirass.StubCall{Name: "get_price", Args: map[string]any{"symbol": "2330"}}}
	out = chat(t, "x\n", call, call, call, call, cuirass.StubStep{Text: "好"})
	if strings.Count(out, "[工具] get_price") != 3 || !strings.Contains(out, "[工具被擋] get_price") {
		t.Fatalf("%q", out)
	}
}

// 最後一行沒有換行(echo -n hi | go run)照常送出。
func TestChatLastLineWithoutNewline(t *testing.T) {
	if out := chat(t, "hi", cuirass.StubStep{Text: "收到"}); !strings.Contains(out, "收到") {
		t.Fatalf("%q", out)
	}
}

// 串流文字被輸出檢查改寫時,要印出以最終回答為準。
func TestChatFinalReplacesStream(t *testing.T) {
	out := chat(t, "hi\n", cuirass.StubStep{Text: "看 [這](javascript:alert(1))"})
	if !strings.Contains(out, "以這段為準") || !strings.Contains(out, "[連結已移除]") {
		t.Fatalf("%q", out)
	}
}

// 沒有 ANTHROPIC_API_KEY 時用內建劇本離線跑:查一次股價再回答。
func TestChatOfflineDemo(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	p, err := provider()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(strings.NewReader("2330 收盤價?\n"), &out, p); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "[工具] get_price") || !strings.Contains(s, "台積電收盤價 1000 元") {
		t.Fatalf("%q", s)
	}
}
