//go:build test && (linux || darwin)

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 工具的 ctx 結束時代辦請求馬上回 ctx 的錯誤(errors.Is 可判斷),不等父 process 回覆;
// 之後晚到的那個回覆被丟掉,同一條通訊的下一個請求照常。
func TestConnHTTPHonorsCtx(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &conn{in: a, out: a}
	release := make(chan struct{})
	go func() {
		m1, err := readMsg(b)
		if err != nil {
			return
		}
		<-release
		v, _ := json.Marshal(httpResp{Status: 500})
		rb, _ := json.Marshal(replyBody{Value: v})
		_ = writeMsg(b, msg{Type: "reply", ID: m1.ID, Body: rb}) // 晚到
		m2, err := readMsg(b)
		if err != nil {
			return
		}
		v, _ = json.Marshal(httpResp{Status: 201})
		rb, _ = json.Marshal(replyBody{Value: v})
		_ = writeMsg(b, msg{Type: "reply", ID: m2.ID, Body: rb})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.http(ctx, "https://example.com/", entity.HTTPOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("ctx 結束 2 秒後代辦請求還沒返回")
	}
	close(release)
	r, err := c.http(context.Background(), "https://example.com/", entity.HTTPOptions{})
	if err != nil || r.Status != 201 {
		t.Fatalf("第二個請求 = %+v %v", r, err)
	}
}

// 父 process 的 tc.HTTP 因逾時或取消失敗時,子 process 拿到的錯誤 errors.Is 仍判斷得出來,文字照舊。
func TestConnKeepsCtxErrors(t *testing.T) {
	for _, want := range []error{context.DeadlineExceeded, context.Canceled} {
		a, b := net.Pipe()
		c := &conn{in: a, out: a}
		go func() {
			m, err := readMsg(b)
			if err != nil {
				return
			}
			_ = writeMsg(b, reply(m.ID, nil, want))
		}()
		_, err := c.http(context.Background(), "https://example.com/", entity.HTTPOptions{})
		if !errors.Is(err, want) || err.Error() != want.Error() {
			t.Errorf("err = %v,要 errors.Is %v", err, want)
		}
		a.Close()
		b.Close()
	}
}

// 父 process 沒在讀(pipe 寫滿、或別的請求正寫到一半)時,工具的 ctx 結束也要馬上返回,不卡在送出。
func TestConnSendHonorsCtx(t *testing.T) {
	a, b := net.Pipe() // 沒人讀 b:寫入一直卡住
	defer a.Close()
	defer b.Close()
	c := &conn{in: a, out: a}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.http(ctx, "https://example.com/", entity.HTTPOptions{Body: string(make([]byte, 300<<10))})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ctx 結束 1 秒後還卡在送出")
	}
}

// blockOut 的每次 Write 都卡到 release 關閉,記下寫了幾則。
type blockOut struct {
	mu      sync.Mutex
	n       int
	entered chan struct{}
	release chan struct{}
}

func (o *blockOut) Read([]byte) (int, error) { select {} }

func (o *blockOut) Write(p []byte) (int, error) {
	o.entered <- struct{}{}
	<-o.release
	o.mu.Lock()
	o.n++
	o.mu.Unlock()
	return len(p), nil
}

// 排隊等 wmu 時就被取消的請求不會送出:父 process 不會照做一個工具已經收到逾時的 tc.Write。
func TestConnCanceledWhileQueuedNotSent(t *testing.T) {
	a, b := net.Pipe() // 沒有回覆:讀取 goroutine 一直等
	defer a.Close()
	defer b.Close()
	out := &blockOut{entered: make(chan struct{}, 2), release: make(chan struct{})}
	c := &conn{in: a, out: out}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	go func() { _ = c.write(ctx1, "/w/a", "1") }()
	<-out.entered // 第一個請求佔著 wmu,卡在 Write
	ctx2, cancel2 := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.write(ctx2, "/w/b", "2") }()
	time.Sleep(50 * time.Millisecond) // 讓第二個請求排到 wmu 上
	cancel2()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	close(out.release)
	time.Sleep(100 * time.Millisecond) // 給第二個送出的 goroutine 拿到鎖的時間
	out.mu.Lock()
	n := out.n
	out.mu.Unlock()
	if n != 1 {
		t.Fatalf("送出 %d 則,要 1 則(取消的請求不該送出)", n)
	}
}
