//go:build linux || darwin

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"

	"github.com/Mikimoto/cuirass/internal/entity"
	"github.com/Mikimoto/cuirass/internal/usecase"
)

const (
	fdIn  = 3 // 父→子
	fdOut = 4 // 子→父
)

// ChildMain 是子 process 的主迴圈,永不返回。CUIRASS_SANDBOX:1 = Linux 第一段,2 = 第二段(macOS 只有這段)。
// 找不到工具、上鎖失敗、通訊壞掉 → 非 0 結束,不執行工具。
// 不變式:每條路徑都以 os.Exit 結束,絕不返回呼叫端。cuirass.SandboxMain 呼叫完不再補 os.Exit,
// 靠這點保證有 CUIRASS_SANDBOX 的 process 不會回到 main 當父 process 跑下去;改這個函式時要守住。
func ChildMain() {
	in, out := os.NewFile(fdIn, "cuirass-ipc-in"), os.NewFile(fdOut, "cuirass-ipc-out")
	nolock := testHooks != nil && testHooks.nolock()
	switch os.Getenv("CUIRASS_SANDBOX") {
	case "1":
		// 恰好一則 lock:readMsg 不經緩衝,後面的 run 留在 pipe 裡給第二段
		m, err := readMsg(in)
		var plan lockPlan
		if err == nil && m.Type != "lock" {
			err = errors.New("第一則訊息不是 lock")
		}
		if err == nil {
			err = json.Unmarshal(m.Body, &plan)
		}
		if err == nil && !nolock {
			err = lockAndExec(plan) // 成功就 execve 進第二段,不會回來
			if err == nil {
				err = errors.New("第一段沒有進第二段")
			}
		}
		if err != nil {
			die(err)
		}
		// nolock(只有 test build):同一個 process 接著當第二段
	case "2":
		// 確認真的被鎖住才往下;沒過就不執行工具
		if !nolock {
			if err := lockStage2(); err != nil {
				die(err)
			}
			if err := selfCheck(); err != nil {
				die(err)
			}
		}
	default:
		die(errors.New("CUIRASS_SANDBOX 不對"))
	}
	// 被執行的程式拿不到 IPC pipe
	syscall.CloseOnExec(fdIn)
	syscall.CloseOnExec(fdOut)

	m, err := readMsg(in)
	var req runReq
	if err == nil && m.Type != "run" {
		err = errors.New("沒收到 run")
	}
	if err == nil {
		err = json.Unmarshal(m.Body, &req)
	}
	if err != nil {
		die(err)
	}
	def, ok := Lookup(req.Tool)
	if !ok {
		die(fmt.Errorf("工具 %s 沒有登記", req.Tool))
	}
	c := &conn{in: in, out: out}
	res := execute(def, req.Args, entity.ToolCtx{
		HTTP: c.http, FS: c.fs, Write: c.write, Host: c.host,
		ReadDirs: req.ReadDirs, WriteDirs: req.WriteDirs,
	})
	// Stringify:json.Marshal 會把 Content 裡的 <>&、U+2028 重新跳脫,模型看到的就跟同一個 process 跑時不同
	body, err := entity.Stringify(resultBody{Content: res.Content, Details: res.Details, IsError: res.IsError, Failed: res.Failed, Msg: res.Msg})
	if err == nil {
		err = c.send(msg{Type: "result", Body: body})
	}
	if err != nil {
		die(err)
	}
	// 不關 fd 4:父 process 以 pipe 讀到 EOF 判斷這個 process 已結束
	os.Exit(0)
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "cuirass 沙箱:", err)
	os.Exit(1)
}

// execute 跑工具,規則同 usecase 的同一個 process 跑;panic 不讀 panic 值,一律回 failMsg。
func execute(def entity.ToolDef, args map[string]any, tc entity.ToolCtx) (res usecase.RunResult) {
	defer func() {
		if recover() != nil {
			res = usecase.RunResult{Failed: true, Msg: failMsg}
		}
	}()
	o, err := def.Execute(context.Background(), args, tc)
	if err != nil {
		return usecase.RunResult{Failed: true, Msg: err.Error()}
	}
	return usecase.ResultOf(o)
}

// conn 是子 process 端的代辦:請求送 fd 4,回覆從 fd 3 讀。回覆由一個讀取 goroutine 依 ID 交給等待的請求,
// 所以工具的 ctx 結束時請求可以馬上返回;晚到、已沒人等的回覆直接丟掉。
// 丟掉未知 ID 的回覆也代表:父 process 日後若回錯 ID,等待中的請求不會失敗,只會等到 ctx 結束。
// ponytail: 父 process 依序處理請求、不知道子 process 已放棄,取消的那個請求仍佔著父 process 直到它自己結束
// (HTTP 有逾時上限),之後的請求要等它;要更快就加一個取消訊息。排隊等 wmu 時就取消的請求不會送出。
type conn struct {
	in, out io.ReadWriter
	wmu     sync.Mutex // 寫入不交錯:結果可能在別的 goroutine 的請求途中送出
	mu      sync.Mutex // 保護下面的欄位
	id      int
	waiting map[int]chan msg
	reading bool
	rerr    error // 讀取 goroutine 結束的原因;之後的請求都回它
}

func (c *conn) send(m msg) error {
	return c.sendCtx(context.Background(), m)
}

// sendCtx 拿到 wmu 後若 ctx 已結束就不寫:排隊中就取消的請求不送出。開始寫之後不中斷,串流才不會斷在半則。
func (c *conn) sendCtx(ctx context.Context, m msg) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeMsg(c.out, m)
}

// readLoop 讀回覆、依 ID 交給等待的請求;讀失敗或收到不是 reply 的訊息,就讓所有等待中與之後的請求失敗。
func (c *conn) readLoop() {
	for {
		m, err := readMsg(c.in)
		if err == nil && m.Type != "reply" {
			err = errors.New("IPC 回覆不對")
		}
		c.mu.Lock()
		if err != nil {
			c.rerr = err
			for id, ch := range c.waiting {
				close(ch)
				delete(c.waiting, id)
			}
			c.mu.Unlock()
			return
		}
		ch := c.waiting[m.ID]
		delete(c.waiting, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m // 容量 1,不會卡
		}
	}
}

// do 送一個請求、等回覆或 ctx 結束,把 value 解進 v(v nil 就不解)。回覆的 error 原文交給工具;
// 父 process 那邊是逾時或取消時,錯誤仍能用 errors.Is 判斷。
func (c *conn) do(ctx context.Context, typ string, body, v any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.rerr != nil {
		err := c.rerr
		c.mu.Unlock()
		return err
	}
	c.id++
	id, ch := c.id, make(chan msg, 1)
	if c.waiting == nil {
		c.waiting = map[int]chan msg{}
	}
	c.waiting[id] = ch
	if !c.reading {
		c.reading = true
		go c.readLoop()
	}
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}
	// 送出也可能卡住(父 process 沒在讀、別的請求正寫到一半佔著 wmu),所以也跟 ctx 比快。
	// ctx 先結束時送出的 goroutine 照樣把整則寫完,串流不會斷在半則;之後的回覆沒人等就丟掉。
	errc := make(chan error, 1)
	go func() { errc <- c.sendCtx(ctx, msg{Type: typ, ID: id, Body: b}) }()
	select {
	case err := <-errc:
		if err != nil {
			forget()
			return err // 太大:什麼都沒送出,通訊照常
		}
	case <-ctx.Done():
		forget()
		return ctx.Err()
	}
	var m msg
	select {
	case got, ok := <-ch:
		if !ok {
			c.mu.Lock()
			err := c.rerr
			c.mu.Unlock()
			return err
		}
		m = got
	case <-ctx.Done():
		forget()
		return ctx.Err()
	}
	var rep replyBody
	if err := json.Unmarshal(m.Body, &rep); err != nil {
		return err
	}
	if rep.Error != nil {
		switch rep.Code {
		case codeDeadline:
			return ctxErr{*rep.Error, context.DeadlineExceeded}
		case codeCanceled:
			return ctxErr{*rep.Error, context.Canceled}
		}
		return errors.New(*rep.Error)
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(rep.Value, v) // any:數字是 float64,同主機呼叫在同一個 process 跑時
}

// ctxErr 保留父 process 錯誤的原文,errors.Is 對得到 context 的 sentinel。
type ctxErr struct {
	msg string
	is  error
}

func (e ctxErr) Error() string { return e.msg }
func (e ctxErr) Unwrap() error { return e.is }

func (c *conn) http(ctx context.Context, url string, o entity.HTTPOptions) (entity.HTTPResponse, error) {
	var r httpResp
	if err := c.do(ctx, "http", httpReq{URL: url, Method: o.Method, Headers: o.Headers, Body: []byte(o.Body)}, &r); err != nil {
		return entity.HTTPResponse{}, err
	}
	return entity.HTTPResponse{Status: r.Status, Headers: r.Headers, Body: string(r.Body)}, nil
}

func (c *conn) fs(ctx context.Context, path string) (string, error) {
	var b []byte
	err := c.do(ctx, "fs", fsReq{Path: path}, &b)
	return string(b), err
}

func (c *conn) write(ctx context.Context, path, content string) error {
	return c.do(ctx, "write", writeReq{Path: path, Content: []byte(content)}, nil)
}

func (c *conn) host(ctx context.Context, name string, args map[string]any) (any, error) {
	var v any
	if err := c.do(ctx, "host", hostReq{Name: name, Args: args}, &v); err != nil {
		return nil, err
	}
	return v, nil
}
