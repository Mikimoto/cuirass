// 教學用 coding agent:用 cuirass 組一個在暫存工作區讀寫真檔案的小 agent,工具在沙箱裡跑。
//
//	go run ./example/codingagent                      # 離線,stub provider 照劇本演,自動同意
//	ANTHROPIC_API_KEY=... go run ./example/codingagent # 真的 Claude,每次工具呼叫在終端機問 y/N
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Mikimoto/cuirass"
)

const fixedAdd = "package main\n\n// Add 回傳兩數之和。\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"

// demoScript 是離線劇本:list -> read -> write -> 回答。
func demoScript() *[]cuirass.StubStep {
	return &[]cuirass.StubStep{
		{ToolCall: &cuirass.StubCall{Name: "list_files", Args: map[string]any{}}},
		{ToolCall: &cuirass.StubCall{Name: "read_file", Args: map[string]any{"path": "add.go"}}},
		{ToolCall: &cuirass.StubCall{Name: "write_file", Args: map[string]any{"path": "add.go", "content": fixedAdd}}},
		{Text: "已修好 add.go:Add 原本用減法,改成加法。"},
	}
}

// provider 回 provider 與是否離線示範。
func provider() (*cuirass.Provider, bool, error) {
	// macOS 上沙箱裡的工具讀得到啟動時的環境變數,正式環境請改從檔案或鑰匙圈讀金鑰(見 README「7. 沙箱做不到的事」)
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		p, err := cuirass.CreateProvider(cuirass.ProviderConfig{
			Name: "claude", API: "anthropic-messages", Model: "claude-sonnet-4-5",
			BaseURL: "https://api.anthropic.com", APIKey: key,
		}, cuirass.CreateDeps{})
		return p, false, err
	}
	fmt.Println("(沒有 ANTHROPIC_API_KEY,使用 stub provider 離線示範)")
	return cuirass.NewStubProvider(cuirass.StubOptions{Name: "stub", Script: demoScript()}), true, nil
}

// askConsent 在終端機問使用者:只有 y(不分大小寫)放行,其他(含讀不到)都拒絕。可能被併發呼叫,一次問一個。
// by 是坐在終端機前的人,寫進稽核;讀不到輸入時沒有人回答,不寫名字。
// 排隊與等答案都照 ctx:逾時或取消就回 ctx.Err(),交出輸入,不印過期的提示。
// 限制:提示印出之前就打好的那一行,會被當成這次的答案;從 stdin 分不出是提示前還是提示後打的。
// 正式環境的介面要讓答案對得上是哪一次請求。
func askConsent(in io.Reader, out io.Writer, by string) cuirass.ConsentFunc {
	// 單一讀取者把每一行送進 lines,讀到 EOF 或錯誤就關掉。
	// ponytail: 這個 goroutine 跟 in 一樣活到程式結束,example 用 stdin 夠了。
	lines := make(chan string)
	go func() {
		defer close(lines)
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadString('\n')
			if line != "" || err == nil {
				lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	lock := make(chan struct{}, 1) // 容量 1 的 channel 當鎖,取鎖時才能配 ctx.Done()
	stale := 0                     // 印了提示卻被取消的次數,只在持鎖時讀寫
	return func(ctx context.Context, req cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
		select {
		case lock <- struct{}{}:
		case <-ctx.Done():
			return cuirass.ConsentAnswer{}, ctx.Err()
		}
		defer func() { <-lock }()
		if ctx.Err() != nil { // 鎖和 ctx 同時就緒時 select 可能選到鎖
			return cuirass.ConsentAnswer{}, ctx.Err()
		}
		// 被取消的提示還欠一行答案(stale > 0)時,接下來到的那一行不算這次的答案:可能是給那次提示、
		// 這次提示出現後才按 Enter 的。丟掉並重印提示,要使用者對這次重新確認(fail closed)。
		for {
			// path 由模型決定,filepath.IsLocal 放行控制字元與 bidi 字元:用 %q 跳脫,提示才不會被改寫
			fmt.Fprintf(out, "允許 %s(%s)path=%q?[y/N] ", req.Tool, req.Effects, req.Args["path"])
			select {
			case line, ok := <-lines:
				if !ok { // 讀不到:拒絕
					return cuirass.ConsentAnswer{}, nil
				}
				if stale > 0 {
					stale--
					fmt.Fprintln(out, "(這行可能是給上一個已取消的提示,不算,請重新回答)")
					continue
				}
				return cuirass.ConsentAnswer{OK: strings.EqualFold(strings.TrimSpace(line), "y"), By: by}, nil
			case <-ctx.Done():
				stale++
				return cuirass.ConsentAnswer{}, ctx.Err()
			}
		}
	}
}

// autoConsent 給離線示範:自動同意,但照樣印出來,讓你看到每次 fs 工具呼叫都經過同意。path 用 %q 印(見 askConsent)。
func autoConsent(out io.Writer) cuirass.ConsentFunc {
	return func(_ context.Context, req cuirass.ConsentRequest) (cuirass.ConsentAnswer, error) {
		fmt.Fprintf(out, "[同意] %s(%s)path=%q:離線示範自動同意\n", req.Tool, req.Effects, req.Args["path"])
		return cuirass.ConsentAnswer{OK: true, By: "auto:offline-demo"}, nil // 自動規則也要取名,稽核才查得到
	}
}

// auditLog 是記在記憶體的稽核,示範結束時印出。正式環境改用 cuirass.NewFileAudit。
type auditLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *auditLog) Write(e cuirass.AuditEvent) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, strings.TrimSpace(e.Kind+" "+e.Tool+" "+e.By))
	return true
}

func main() {
	// 一定要在最前面:沙箱的子 process 也是這個執行檔,從這裡進去跑工具,不會往下執行
	cuirass.SandboxMain(Tools())
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "錯誤:", err)
		os.Exit(1)
	}
}

func run() error {
	p, offline, err := provider()
	if err != nil {
		return err
	}
	// 暫存工作區:Policy.WriteDirs 要真實路徑(macOS 的暫存目錄經過符號連結)
	dir, err := os.MkdirTemp("", "codingagent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return err
	}
	if err := SeedWorkspace(dir); err != nil {
		return err
	}
	fmt.Println("工作區:", dir)
	consent := autoConsent(os.Stdout)
	if !offline {
		// 用作業系統的 uid:帳號名稱可能是 email 格式,會被擋下。Web 服務改用登入者的代號
		consent = askConsent(os.Stdin, os.Stdout, fmt.Sprintf("uid:%d", os.Getuid()))
	}
	audit := &auditLog{}
	agent, err := NewAgent(p, dir, audit, consent)
	if err != nil {
		return err
	}
	defer agent.Dispose()

	agent.On(func(e cuirass.Event) {
		switch e.Type {
		case cuirass.EventToolStart:
			fmt.Printf("[工具開始] %s path=%q\n", e.Name, e.Args["path"]) // 不印 content;path 由模型決定,跳脫控制字元
		case cuirass.EventToolBlocked:
			fmt.Printf("[工具被擋] %s:%s\n", e.Name, e.Reason)
		case cuirass.EventToolEnd:
			fmt.Printf("[工具結束] %s 錯誤=%v\n", e.Name, e.IsError)
		case cuirass.EventMessage:
			if e.Final {
				fmt.Println("[回答]", cuirass.TextOf(*e.Message))
				if e.Message.Unverified { // cuirass 設的欄位,模型寫不出來
					fmt.Println("⚠ 這則回答未能完成核對")
				}
			}
		}
	})
	if err := agent.Prompt(context.Background(), "add.go 的 Add 有 bug,請修好。"); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "add.go"))
	if err != nil {
		return err
	}
	fmt.Printf("--- add.go 現在的內容 ---\n%s", b)
	fmt.Println("--- 稽核 ---")
	audit.mu.Lock()
	defer audit.mu.Unlock()
	for _, l := range audit.lines {
		fmt.Println(l)
	}
	return nil
}
