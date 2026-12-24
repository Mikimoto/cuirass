//go:build test

package usecase_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
	stubp "github.com/Mikimoto/cuirass/internal/repository/providers/stub"
	. "github.com/Mikimoto/cuirass/internal/usecase"
)

// hostSchema:{order: string, note?: string},根層封閉。
func hostSchema() entity.Schema {
	return entity.Schema{"type": "object", "additionalProperties": false, "required": []any{"order"}, "properties": map[string]any{
		"order": map[string]any{"type": "string"}, "note": map[string]any{"type": "string"},
	}}
}

// hostTool:工具 t,參數同 hostSchema,AuditArgs [order],宣告 declared;Execute 交給 run。
func hostTool(declared []string, run func(ctx context.Context, tc entity.ToolCtx)) entity.ToolDef {
	return agentTool(func(d *entity.ToolDef) {
		d.Parameters, d.AuditArgs, d.HostCalls = hostSchema(), []string{"order"}, declared
		d.Execute = func(ctx context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			run(ctx, tc)
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
}

// hostPrompt:stub 用 {order: A1} 呼叫工具 t 一次再回文字,跑一輪,回稽核。
func hostPrompt(t *testing.T, tool entity.ToolDef, hcs map[string]entity.HostCall, limits LimitsOptions) *sessAudit {
	t.Helper()
	audit := &sessAudit{}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"order": "A1"}}}, {Text: "完"}}, nil)},
		Tools:     []entity.ToolDef{tool}, HostCalls: hcs, Audit: audit, Policy: PolicyOptions{Limits: limits},
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	return audit
}

type hostReply struct {
	v   any
	err error
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// 沒宣告或沒登記 → 「主機呼叫未宣告」不執行;有宣告的拿到 Agent、Tool、工具參數的深複本,結果經 JSON 來回;
// Run 回錯 → 原文;panic 或結果無法序列化 → 「主機呼叫失敗」。
func TestHostCallDeclared(t *testing.T) {
	var runs atomic.Int32
	var infos []entity.HostCallInfo
	var seen []any // 收到當下的 ToolArgs["order"]
	hcs := map[string]entity.HostCall{
		"a": {Parameters: hostSchema(), Run: func(_ context.Context, info entity.HostCallInfo, args map[string]any) (any, error) {
			runs.Add(1)
			infos = append(infos, info)
			seen = append(seen, info.ToolArgs["order"])
			info.ToolArgs["order"] = "改" // 下一次拿到的不受影響
			switch args["note"] {
			case "err":
				return nil, errors.New("原文錯誤")
			case "panic":
				panic("炸")
			case "func":
				return func() {}, nil
			}
			return struct {
				X int `json:"x"`
			}{1}, nil
		}},
		"b": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			runs.Add(1)
			return nil, nil
		}},
	}
	var got []hostReply
	tool := hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		for _, c := range []struct{ name, note string }{{"b", ""}, {"zz", ""}, {"a", ""}, {"a", "err"}, {"a", "panic"}, {"a", "func"}} {
			v, err := tc.Host(context.Background(), c.name, map[string]any{"order": "A1", "note": c.note})
			got = append(got, hostReply{v, err})
		}
	})
	hostPrompt(t, tool, hcs, LimitsOptions{})
	want := []string{"主機呼叫未宣告:b", "主機呼叫未宣告:zz", "", "原文錯誤", "主機呼叫失敗", "主機呼叫失敗"}
	for i, w := range want {
		if errText(got[i].err) != w {
			t.Errorf("%d:%v", i, got[i].err)
		}
	}
	if !reflect.DeepEqual(got[2].v, map[string]any{"x": float64(1)}) || runs.Load() != 4 {
		t.Fatalf("%#v %d", got[2].v, runs.Load())
	}
	for _, info := range infos {
		if info.Agent != "main" || info.Tool != "t" || len(info.ToolArgs) != 1 {
			t.Fatalf("%+v", info)
		}
	}
	// 每次都是新的深複本:前一次 Run 改了,下一次收到的還是 A1
	if !reflect.DeepEqual(seen, []any{"A1", "A1", "A1", "A1"}) {
		t.Fatal(seen)
	}

	// 沒宣告任何主機呼叫的工具、沒登記任何主機呼叫的 agent(TurnDeps.HostCalls nil):一律未宣告
	var err error
	hostPrompt(t, hostTool(nil, func(_ context.Context, tc entity.ToolCtx) {
		_, err = tc.Host(context.Background(), "a", map[string]any{"order": "A1"})
	}), nil, LimitsOptions{})
	if errText(err) != "主機呼叫未宣告:a" {
		t.Fatal(err)
	}
}

// 參數不合 schema(含無法轉成 JSON)→ 「主機呼叫參數不符 schema」,不執行、不寫稽核。
func TestHostCallSchema(t *testing.T) {
	var runs atomic.Int32
	hcs := map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
		runs.Add(1)
		return nil, nil
	}}}
	var errs []error
	audit := hostPrompt(t, hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		for _, args := range []map[string]any{{"order": 1}, {}, {"order": "A1", "x": "y"}, {"order": "A1", "note": func() {}}} {
			_, err := tc.Host(context.Background(), "a", args)
			errs = append(errs, err)
		}
	}), hcs, LimitsOptions{})
	for i, err := range errs {
		if errText(err) != "主機呼叫參數不符 schema" {
			t.Errorf("%d:%v", i, err)
		}
	}
	if runs.Load() != 0 || len(audit.of("host_call")) != 0 {
		t.Fatal(runs.Load(), audit.of("host_call"))
	}
}

// HostCallsPerTool 2:第 3 次回「主機呼叫次數超過上限」,不執行。下一次工具呼叫重新計數。
func TestHostCallLimit(t *testing.T) {
	var runs atomic.Int32
	hcs := map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
		runs.Add(1)
		return "v", nil
	}}}
	var errs []error
	tool := hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		for range 3 {
			_, err := tc.Host(context.Background(), "a", map[string]any{"order": "A1"})
			errs = append(errs, err)
		}
	})
	// 同一輪呼叫工具兩次:第二次的前兩次主機呼叫照樣執行
	call := stubp.Step{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"order": "A1"}}}
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{call, call, {Text: "完"}}, nil)},
		Tools:     []entity.ToolDef{tool}, HostCalls: hcs, Policy: PolicyOptions{Limits: LimitsOptions{HostCallsPerTool: ip(2)}},
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	over := "主機呼叫次數超過上限"
	if len(errs) != 6 || errs[0] != nil || errs[1] != nil || errText(errs[2]) != over ||
		errs[3] != nil || errs[4] != nil || errText(errs[5]) != over || runs.Load() != 4 {
		t.Fatal(errs, runs.Load())
	}
}

// 同一次工具呼叫內,工具併發呼叫 tc.Host 也依序執行。
func TestHostCallSequential(t *testing.T) {
	var cur, peak atomic.Int32
	hcs := map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
		n := cur.Add(1)
		if n > peak.Load() {
			peak.Store(n)
		}
		time.Sleep(5 * time.Millisecond)
		cur.Add(-1)
		return nil, nil
	}}}
	var errs atomic.Int32
	hostPrompt(t, hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, err := tc.Host(context.Background(), "a", map[string]any{"order": "A1"}); err != nil {
					errs.Add(1)
				}
			})
		}
		wg.Wait()
	}), hcs, LimitsOptions{})
	if peak.Load() != 1 || errs.Load() != 0 {
		t.Fatal(peak.Load(), errs.Load())
	}
}

// 結果 JSON 超過 1 MiB → 「主機呼叫結果超過 1048576 bytes」;剛好 1 MiB 可以。
func TestHostCallResultTooLarge(t *testing.T) {
	hcs := map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(_ context.Context, _ entity.HostCallInfo, args map[string]any) (any, error) {
		n := 1<<20 - 2 // 加上兩個引號剛好 1 MiB
		if args["note"] == "big" {
			n++
		}
		return strings.Repeat("x", n), nil
	}}}
	var errs []error
	audit := hostPrompt(t, hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		for _, note := range []string{"", "big"} {
			_, err := tc.Host(context.Background(), "a", map[string]any{"order": "A1", "note": note})
			errs = append(errs, err)
		}
	}), hcs, LimitsOptions{})
	if errs[0] != nil || errText(errs[1]) != "主機呼叫結果超過 1048576 bytes" {
		t.Fatal(errs)
	}
	if ev := audit.of("host_call"); len(ev) != 2 || ev[1].Reason != "error" {
		t.Fatal(ev)
	}
}

// 每次執行寫一筆 host_call:Name 是主機呼叫名,Args 只含工具 AuditArgs 的欄位,Reason 成功 ""、Run 回錯(含空訊息)"error"。
func TestHostCallAudit(t *testing.T) {
	hcs := map[string]entity.HostCall{
		"refund": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) { return nil, nil }},
		"lookup": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			return nil, errors.New("查不到")
		}},
		"empty": {Parameters: hostSchema(), Run: func(context.Context, entity.HostCallInfo, map[string]any) (any, error) {
			return nil, errors.New("") // 訊息是空字串也是失敗
		}},
	}
	var emptyErr error
	audit := hostPrompt(t, hostTool([]string{"refund", "lookup", "empty"}, func(_ context.Context, tc entity.ToolCtx) {
		_, _ = tc.Host(context.Background(), "refund", map[string]any{"order": "A1", "note": "秘密"})
		_, _ = tc.Host(context.Background(), "lookup", map[string]any{"order": "B2", "note": "秘密"})
		_, emptyErr = tc.Host(context.Background(), "empty", map[string]any{"order": "C3"})
	}), hcs, LimitsOptions{})
	want := []entity.AuditEvent{
		{Kind: "host_call", Seq: 2, Turn: 1, Tool: "t", Agent: "main", Name: "refund", Args: map[string]any{"order": "A1"}},
		{Kind: "host_call", Seq: 3, Turn: 1, Tool: "t", Agent: "main", Name: "lookup", Args: map[string]any{"order": "B2"}, Reason: "error"},
		{Kind: "host_call", Seq: 4, Turn: 1, Tool: "t", Agent: "main", Name: "empty", Args: map[string]any{"order": "C3"}, Reason: "error"},
	}
	if emptyErr == nil || emptyErr.Error() != "" {
		t.Fatal(emptyErr)
	}
	got := audit.of("host_call")
	for i := range got { // 執行編號每次不同
		if got[i].Run == "" {
			t.Errorf("沒有執行編號:%+v", got[i])
		}
		got[i].Run = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

// Abort:Run 的 ctx 被取消、不等 Run、Prompt 返回、稽核 aborted;之後再呼叫 tc.Host 不執行也記 aborted。下一輪正常。
// 工具逾時也一樣取消 Run 的 ctx。
func TestHostCallCanceledOnAbort(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var runs atomic.Int32
	runCtxErr := make(chan error, 1) // 框架不等 Run:Run 看到取消後自己送
	hcs := map[string]entity.HostCall{"a": {Parameters: hostSchema(), Run: func(ctx context.Context, _ entity.HostCallInfo, _ map[string]any) (any, error) {
		if runs.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			runCtxErr <- ctx.Err()
			<-release // 框架不等這裡
		}
		return "late", nil
	}}}
	toolDone := make(chan [2]error, 1)
	tool := hostTool([]string{"a"}, func(_ context.Context, tc entity.ToolCtx) {
		_, err1 := tc.Host(context.Background(), "a", map[string]any{"order": "A1"})
		_, err2 := tc.Host(context.Background(), "a", map[string]any{"order": "A1"})
		select {
		case toolDone <- [2]error{err1, err2}:
		default: // 第二輪的工具呼叫不送
		}
	})
	audit := &sessAudit{}
	script := []stubp.Step{{ToolCall: &stubp.Call{Name: "t", Args: map[string]any{"order": "A1"}}}, {Text: "第二輪"}}
	a := mustAgent(t, AgentOptions{Providers: []LLMProvider{stubOf("", "", script, nil)}, Tools: []entity.ToolDef{tool}, HostCalls: hcs, Audit: audit})
	ch := promptAsync(a, "一")
	<-started
	a.Abort()
	_ = await(t, ch)
	errs := <-toolDone
	if !errors.Is(errs[0], context.Canceled) || !errors.Is(errs[1], context.Canceled) || runs.Load() != 1 {
		t.Fatal(errs, runs.Load())
	}
	if e := <-runCtxErr; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	ev := audit.of("host_call")
	if len(ev) != 2 || ev[0].Reason != "aborted" || ev[1].Reason != "aborted" {
		t.Fatal(ev)
	}
	if err := a.Prompt(context.Background(), "二"); err != nil {
		t.Fatal(err)
	}
	if ms := a.Messages(); entity.TextOf(ms[len(ms)-1]) != "第二輪" {
		t.Fatal(ms)
	}

	// 工具逾時:Run 的 ctx 取消,稽核 aborted
	timeoutErr := make(chan error, 1) // 逾時後 runner 不等工具:工具之後才送
	audit = hostPrompt(t, hostTool([]string{"b"}, func(_ context.Context, tc entity.ToolCtx) {
		_, err := tc.Host(context.Background(), "b", map[string]any{"order": "A1"})
		timeoutErr <- err
	}), map[string]entity.HostCall{"b": {Parameters: hostSchema(), Run: func(ctx context.Context, _ entity.HostCallInfo, _ map[string]any) (any, error) {
		<-ctx.Done()
		return nil, nil
	}}}, LimitsOptions{ToolTimeoutMs: ip(50)})
	// host_call 在 tc.Host 返回前寫:等工具收到錯誤再看稽核
	if err := <-timeoutErr; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if ev := audit.of("host_call"); len(ev) != 1 || ev[0].Reason != "aborted" || audit.of("tool_timeout") == nil {
		t.Fatal(ev, audit.of("tool_timeout"))
	}
}

// New 的四種錯誤:未登記、schema 不合法、Run nil、名稱不合法。合法的照常建立。
func TestHostCallNewErrors(t *testing.T) {
	run := func(context.Context, entity.HostCallInfo, map[string]any) (any, error) { return nil, nil }
	ok := entity.HostCall{Parameters: hostSchema(), Run: run}
	cases := []struct {
		tools []string
		hcs   map[string]entity.HostCall
		want  string
	}{
		{[]string{"a", "nope"}, map[string]entity.HostCall{"a": ok}, "工具 t 宣告了未登記的主機呼叫:nope"},
		{nil, map[string]entity.HostCall{"a": {Parameters: entity.Schema{"type": "object"}, Run: run}}, "主機呼叫 a 的 "},
		{nil, map[string]entity.HostCall{"a": {Parameters: hostSchema()}}, "主機呼叫 a 缺少 Run"},
		{nil, map[string]entity.HostCall{"a b": ok}, "主機呼叫名不合法:a b"},
	}
	for _, c := range cases {
		o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{hostTool(c.tools, nil)}, HostCalls: c.hcs}
		_, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || (c.want == "主機呼叫 a 的 " && !errors.Is(err, entity.ErrSchemaNotClosed)) {
			t.Errorf("%q:%v", c.want, err)
		}
	}
	o := AgentOptions{Providers: []LLMProvider{stubOf("", "", nil, nil)}, System: sys, Tools: []entity.ToolDef{hostTool([]string{"a"}, nil)}, HostCalls: map[string]entity.HostCall{"a": ok}}
	if _, err := NewAgent(o, newClient, newFS, newWrite, InProcessRunnerFactory); err != nil {
		t.Fatal(err)
	}
}

// tc.ReadDirs、tc.WriteDirs 等於 Policy 的值,是深複本:工具改了,下一次呼叫拿到的不變。
func TestToolCtxDirs(t *testing.T) {
	rd, wd := t.TempDir(), t.TempDir()
	var got [][2][]string
	tool := agentTool(func(d *entity.ToolDef) {
		d.Execute = func(_ context.Context, _ map[string]any, tc entity.ToolCtx) (entity.ToolOutput, error) {
			got = append(got, [2][]string{append([]string(nil), tc.ReadDirs...), append([]string(nil), tc.WriteDirs...)})
			tc.ReadDirs[0], tc.WriteDirs[0] = "/改", "/改"
			return entity.ToolOutput{Content: "ok"}, nil
		}
	})
	a := mustAgent(t, AgentOptions{
		Providers: []LLMProvider{stubOf("", "", []stubp.Step{toolCall(), toolCall(), {Text: "完"}}, nil)},
		Tools:     []entity.ToolDef{tool}, Policy: PolicyOptions{ReadDirs: []string{rd}, WriteDirs: []string{wd}},
	})
	if err := a.Prompt(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	want := [2][]string{{rd}, {wd}}
	if len(got) != 2 || !reflect.DeepEqual(got[0], want) || !reflect.DeepEqual(got[1], want) {
		t.Fatal(got)
	}
}
