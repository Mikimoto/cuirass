package repository

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 回應大小上限(審查 M-h):伺服器送多少就讀多少的話,一個 300 MiB 的回應就能把 heap 推過 1 GB。
const (
	// MaxSSELine 是 SSE 單行上限(不含行尾)。Gemini 的 functionCall 整個放在一行;寫檔工具的參數上限 2 MiB,JSON 跳脫後仍在範圍內。
	MaxSSELine = 8 << 20
	// MaxSSEBytes 是一則串流回應的總量上限。正常回應(含 thinking)遠小於此。
	MaxSSEBytes = 64 << 20
	// MaxErrorBody 是 HTTP 錯誤本文最多讀的量;錯誤訊息只留 500 字(UTF-16,最多 2000 bytes),多讀只吃記憶體。
	// 切點上的半截秘密由 ReadErrorBody 去掉。
	MaxErrorBody = 64 << 10
)

// ErrSSETooLarge:串流回應超過 MaxSSEBytes。
var ErrSSETooLarge = errors.New("SSE 回應超過 64 MiB 上限")

// SseEvent:Event 空字串 = 沒有 event 欄位。「沒有」與「event: (空值)」這裡不分;
// 目前沒有任何 provider 依賴這個差別。
type SseEvent struct {
	Event string
	Data  string
}

// splitLines 是 bufio.SplitFunc:行尾可為 \r\n、\n、\r。資料尾端落單的 \r 可能是 \r\n 被切開,等下一段再判斷。
func splitLines(data []byte, atEOF bool) (int, []byte, error) {
	i := bytes.IndexAny(data, "\r\n")
	if i < 0 {
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	}
	if data[i] == '\n' {
		return i + 1, data[:i], nil
	}
	if i+1 < len(data) {
		if data[i+1] == '\n' {
			return i + 2, data[:i], nil
		}
		return i + 1, data[:i], nil
	}
	if atEOF {
		return i + 1, data[:i], nil
	}
	return 0, nil, nil // 落單的 \r 在尾端:等更多資料
}

// capReader 讀超過 max bytes 時回 ErrSSETooLarge,跨過上限的那次讀取一個 byte 都不交出。不用 io.LimitReader:那會默默回 EOF,看起來像串流正常結束。
type capReader struct {
	r    io.Reader
	read int64
	max  int64
	over bool // 已超過上限:Scanner 讀到錯誤後還會把緩衝裡留著的行(例如等 \n 的 \r)吐出來,呼叫端要先檢查
}

func (c *capReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.read += int64(n); c.read > c.max {
		c.over = true
		return 0, ErrSSETooLarge // 這次讀到的不交出去:裡面的結束事件會讓呼叫端先離開迴圈、收不到大小錯誤
	}
	return n, err
}

// ParseSSE 逐筆產生事件;讀取錯誤以 (零值, err) 產生一次後結束。
// 單行超過 MaxSSELine、總量超過 MaxSSEBytes 都當讀取錯誤(審查 M-h)。
func ParseSSE(r io.Reader) iter.Seq2[SseEvent, error] {
	return func(yield func(SseEvent, error) bool) {
		cr := &capReader{r: r, max: MaxSSEBytes}
		sc := bufio.NewScanner(cr)
		// Scanner 的上限含行尾:多留 2 bytes 給 \r\n,MaxSSELine 只算內容
		sc.Buffer(make([]byte, 64*1024), MaxSSELine+2)
		sc.Split(splitLines)
		var event string
		var data []string
		flush := func() (SseEvent, bool) {
			e, ok := SseEvent{Event: event, Data: strings.Join(data, "\n")}, len(data) > 0
			event, data = "", nil
			return e, ok
		}
		first := true
		for sc.Scan() {
			if cr.over { // 超過上限後吐出的行不處理,直接報錯(結尾 [DONE]\r\r 的 \r 會在這時被當成空行)
				break
			}
			line := sc.Text()
			if first {
				line = strings.TrimPrefix(line, "\xef\xbb\xbf") // TextDecoder 會去掉開頭的 BOM
				first = false
			}
			switch {
			case line == "":
				if e, ok := flush(); ok && !yield(e, nil) {
					return
				}
			case strings.HasPrefix(line, ":"):
				// 註解行
			default:
				field, val, found := strings.Cut(line, ":")
				if found {
					val = strings.TrimPrefix(val, " ")
				}
				switch field {
				case "event":
					event = val
				case "data":
					data = append(data, val)
				}
			}
		}
		if err := sc.Err(); err != nil {
			if errors.Is(err, bufio.ErrTooLong) {
				err = errors.New("SSE 單行超過 8 MiB 上限")
			}
			yield(SseEvent{}, err)
			return
		}
		if e, ok := flush(); ok {
			yield(e, nil)
		}
	}
}

// FetchWithRetry:429 與 5xx 重試,最多 retries 次;退避 500ms×2^n,有 retry-after(秒)照用但上限 10s;
// ctx 取消立刻放棄並回 ctx.Err()。newReq 每次重試都要給新的 *http.Request(body 只能讀一次)。
func FetchWithRetry(ctx context.Context, do func(*http.Request) (*http.Response, error), newReq func() (*http.Request, error), retries int) (*http.Response, error) {
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		res, err := do(req.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 429 && res.StatusCode < 500 || n >= retries {
			return res, nil
		}
		res.Body.Close()
		ms := 500 * math.Pow(2, float64(n))
		if h, ok := res.Header["Retry-After"]; ok {
			// Number(header):照 JS 規則解析("" = 0、"1e1" = 10、"abc" = NaN)
			if ra := entity.JSNumber(strings.Join(h, ", ")); !math.IsNaN(ra) && !math.IsInf(ra, 0) && ra >= 0 {
				ms = ra * 1000
			}
		}
		t := time.NewTimer(time.Duration(min(ms, 10_000) * float64(time.Millisecond)))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}
