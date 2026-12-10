//go:build test

package repository

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// chunks 讓每次 Read 只回一段,模擬跨 chunk。
type chunks struct{ parts []string }

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.parts[0])
	c.parts[0] = c.parts[0][n:]
	if c.parts[0] == "" {
		c.parts = c.parts[1:]
	}
	return n, nil
}

func collect(t *testing.T, parts ...string) []SseEvent {
	t.Helper()
	out := []SseEvent{}
	for e, err := range ParseSSE(&chunks{parts}) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestParseSSE(t *testing.T) {
	cases := []struct {
		name  string
		parts []string
		want  []SseEvent
	}{
		{"跨 chunk 的事件", []string{"event: a\nda", "ta: 1\n\ndata: 2\n", "\n"}, []SseEvent{{Event: "a", Data: "1"}, {Data: "2"}}},
		{`\r\n 與多行 data`, []string{"data: x\r\ndata: y\r\n\r\n"}, []SseEvent{{Data: "x\ny"}}},
		{"註解行略過", []string{": ping\n\ndata: ok\n\n"}, []SseEvent{{Data: "ok"}}},
		// \r\n 剛好被切在兩個 chunk 之間,不能多出一個空行事件
		{`\r\n 被切在 chunk 邊界`, []string{"data: x\r", "\ndata: y\r\n\r\n"}, []SseEvent{{Data: "x\ny"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := collect(t, c.parts...); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %#v", got)
			}
		})
	}
	t.Run("讀取錯誤會回報", func(t *testing.T) {
		boom := errors.New("boom")
		var got error
		for _, err := range ParseSSE(iotest.ErrReader(boom)) {
			got = err
		}
		if !errors.Is(got, boom) {
			t.Fatal(got)
		}
	})
}

func res(status int, h map[string]string) *http.Response {
	r := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("x"))}
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return r
}

func newReq() (*http.Request, error) { return http.NewRequest("GET", "http://x", nil) }

func TestFetchWithRetry(t *testing.T) {
	ctx := context.Background()
	t.Run("兩次 429 後 200", func(t *testing.T) {
		seq, n := []int{429, 429, 200}, 0
		do := func(*http.Request) (*http.Response, error) {
			n++
			return res(seq[n-1], map[string]string{"retry-after": "0"}), nil
		}
		r, err := FetchWithRetry(ctx, do, newReq, 2)
		if err != nil || r.StatusCode != 200 || n != 3 {
			t.Fatal(r, err, n)
		}
	})
	t.Run("三次 429 回最後一個 429", func(t *testing.T) {
		n := 0
		do := func(*http.Request) (*http.Response, error) {
			n++
			return res(429, map[string]string{"retry-after": "0"}), nil
		}
		r, err := FetchWithRetry(ctx, do, newReq, 2)
		if err != nil || r.StatusCode != 429 || n != 3 {
			t.Fatal(r, err, n)
		}
	})
	t.Run("abort 時立即丟 AbortError", func(t *testing.T) {
		// AbortError → context.Canceled;500 後會等 500ms 退避,取消要立刻打斷
		ctx, cancel := context.WithCancel(ctx)
		do := func(*http.Request) (*http.Response, error) { cancel(); return res(500, nil), nil }
		t0 := time.Now()
		_, err := FetchWithRetry(ctx, do, newReq, 2)
		if !errors.Is(err, context.Canceled) || time.Since(t0) > 100*time.Millisecond {
			t.Fatal(err, time.Since(t0))
		}
	})
	t.Run("404 不重試", func(t *testing.T) {
		n := 0
		do := func(*http.Request) (*http.Response, error) { n++; return res(404, nil), nil }
		r, _ := FetchWithRetry(ctx, do, newReq, 2)
		if r.StatusCode != 404 || n != 1 {
			t.Fatal(r.StatusCode, n)
		}
	})
}

// endless 每次 Read 都填滿 line 的內容,永遠不回 EOF(模擬惡意或壞掉的伺服器);n 記讀了多少 bytes。
type endless struct {
	line string
	off  int
	n    int64
}

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = e.line[e.off]
		e.off = (e.off + 1) % len(e.line)
	}
	e.n += int64(len(p))
	return len(p), nil
}

func parseErr(r io.Reader) (events int, err error) {
	for _, e := range ParseSSE(r) {
		if e != nil {
			return events, e
		}
		events++
	}
	return events, nil
}

// 審查 M-h:一行超過 MaxSSELine 時回明確的錯誤,不一直長 buffer。
func TestParseSSELineLimit(t *testing.T) {
	long := "data: " + strings.Repeat("x", MaxSSELine) + "\n\n"
	if _, err := parseErr(strings.NewReader(long)); err == nil || !strings.Contains(err.Error(), "SSE 單行超過") {
		t.Fatal(err)
	}
	// 剛好在上限內(含 "data: ")照常解析
	ok := "data: " + strings.Repeat("x", MaxSSELine-len("data: ")-1) + "\n\n"
	if n, err := parseErr(strings.NewReader(ok)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// 審查 M-h:回應總量超過 MaxSSEBytes 時回明確的錯誤並停止讀取(300 MiB 的回應曾把 heap 推過 1 GB)。
func TestParseSSETotalLimit(t *testing.T) {
	src := &endless{line: ": " + strings.Repeat("x", 1<<20) + "\n"} // 註解行:不累積 data
	_, err := parseErr(src)
	if !errors.Is(err, ErrSSETooLarge) || !strings.Contains(err.Error(), "SSE 回應超過") {
		t.Fatal(err)
	}
	if src.n > MaxSSEBytes+MaxSSELine {
		t.Fatalf("超過上限後還在讀:%d bytes", src.n)
	}
	// 剛好等於上限的回應照常解析
	exact := strings.Repeat(": "+strings.Repeat("x", 1<<20-3)+"\n", MaxSSEBytes>>20)
	if len(exact) != MaxSSEBytes {
		t.Fatal(len(exact))
	}
	if _, err := parseErr(strings.NewReader(exact)); err != nil {
		t.Fatal(err)
	}
}

// Copilot PR #24:跨過上限的那次讀取裡有完整的結束事件([DONE])時,不能先交出事件再報錯:
// provider 遇到 [DONE] 就離開迴圈,收不到大小錯誤,會當成正常結束。
func TestParseSSEOverLimitChunkNotDelivered(t *testing.T) {
	line := ": " + strings.Repeat("x", 1<<20-3) + "\n"
	rest := MaxSSEBytes - 5 - (MaxSSEBytes-5)/(1<<20)*(1<<20)
	filler := strings.Repeat(line, (MaxSSEBytes-5)/(1<<20)) + ": " + strings.Repeat("x", rest-3) + "\n"
	if len(filler) != MaxSSEBytes-5 {
		t.Fatal(len(filler))
	}
	src := io.MultiReader(strings.NewReader(filler), strings.NewReader("data: x\n\ndata: [DONE]\n\n"))
	var gotErr error
	for ev, err := range ParseSSE(src) {
		if err != nil {
			gotErr = err
			break
		}
		if ev.Data != "" {
			t.Fatalf("超過上限的那次讀取交出了事件 %q", ev.Data)
		}
	}
	if !errors.Is(gotErr, ErrSSETooLarge) {
		t.Fatal(gotErr)
	}
}

// Copilot PR #24:前 64 MiB 剛好以 data: [DONE]\r\r 結尾、下一次讀取才超過上限時,Scanner 讀到錯誤後
// 會把留著等 \n 的 \r 當成空行吐出來,[DONE] 不能在大小錯誤之前交出去。
func TestParseSSEOverLimitTrailingCR(t *testing.T) {
	tail := "data: [DONE]\r\r"
	n := MaxSSEBytes - len(tail)
	line := ": " + strings.Repeat("x", 1<<20-3) + "\n"
	full := n / len(line)
	filler := strings.Repeat(line, full) + ": " + strings.Repeat("x", n-full*len(line)-3) + "\n"
	if len(filler)+len(tail) != MaxSSEBytes {
		t.Fatal(len(filler) + len(tail))
	}
	src := io.MultiReader(strings.NewReader(filler+tail), strings.NewReader("data: more\n\n"))
	var gotErr error
	for ev, err := range ParseSSE(src) {
		if err != nil {
			gotErr = err
			break
		}
		t.Fatalf("超過上限前交出了事件 %q", ev.Data)
	}
	if !errors.Is(gotErr, ErrSSETooLarge) {
		t.Fatal(gotErr)
	}
}
