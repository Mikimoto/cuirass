package usecase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 一輪的迴圈:送出 → 輸出檢查 → 工具執行 → 驗證器。任何防護步驟回 error 或 panic 都當成擋(spec §7.1)。
//
// 併發規則:MaskSet、NumberBook 沒上鎖,只有 turn 自己的 goroutine 會碰。
//   - 串流在另一個 goroutine 讀,與 ctx 賽跑;它不碰共用狀態,事件由 turn 的 goroutine 轉發。
//   - 工具的 Execute 在 runTool 裡與 ctx 賽跑;被放棄的 Execute 回來後結果直接丟掉,後面的步驟(含 Collect)不會跑。
//   - 驗證器在另一個 goroutine 跑,與 ctx 賽跑;它與它的 Ask 只碰 MaskSet、NumberBook 的複本,
//     驗證器準時回來才由 turn 把複本裡新增的遮蔽數字併回去。
//
// 因此被放棄的 goroutine 在 RunTurn 返回後仍可能呼叫 Audit.Write、Masking.Snapshot、Rewrite、provider 的 Stream:
// 這些要能併發呼叫(檔案稽核已上鎖)。

// TurnDeps 是 RunTurn 的相依;取消由 RunTurn 的 ctx 帶。
type TurnDeps struct {
	AgentID     string
	Turn        int // 輪次,從 1 開始;RunTurn 填進這一輪的每筆稽核
	Provider    func() LLMProvider
	System      func() string
	LeakSources func() []string
	LeakAllow   []string // 每一句都要過 ValidateLeakAllow
	Tools       map[string]entity.ToolDef
	Policy      entity.Policy
	Budget      *entity.Budget
	Audit       entity.AuditSink // nil = entity.NullAudit()
	Emit        *Emitter
	HTTP        entity.HTTPClient
	FS          entity.FSReader
	Write       entity.FSWriter
	Consent     entity.ConsentFunc
	TurnTimeout time.Duration
	MaskSet     *entity.MaskSet
	Masking     Masking
	Rewrite     ContentRewrite
	Verifiers   []Verifier
	NumberBook  *entity.NumberBook
	Units       []entity.NumberUnit        // AgentOptions.NumberUnits,遮蔽與驗證器共用
	Runner      ToolRunner                 // nil = InProcessRunner()
	HostCalls   map[string]entity.HostCall // nil = 沒有主機呼叫
	Secrets     []string                   // AgentOptions.HTTPHeaders 的值;nil = 沒有要遮的金鑰
}

// TurnResult:Messages 是本輪新增的訊息(含使用者訊息);StopReason 是 turn_end 的 reason。
type TurnResult struct {
	Messages   []entity.Message
	StopReason string
}

const (
	blockedText = "(已攔下:回答含系統指令內容)"
	abortedText = "已中止"
	noDoneText  = "provider 沒有回傳完成訊息"
)

var (
	errTurnTimeout = errors.New("timeout")
	errStopped     = errors.New("本輪已中止")
	errAskFailed   = errors.New("複核請求失敗")
	errNoBudget    = errors.New("複核額度已用完")
	errTokenCap    = errors.New("本次對話 token 已達上限")
)

// ValidateLeakAllow:允許句(回答可以照抄的提示詞句子)正規化後至少 entity.LeakMin 個字。
// 外洩比對是在提示詞上挖掉允許句再找長 LeakMin 的片段:空字串會把提示詞拆成單字、常見短詞會把它切碎,外洩偵測等於關掉。
// 短於 LeakMin 的句子本身也不會被判外洩,不需要允許。Agent 建立時也要呼叫。
func ValidateLeakAllow(allow []string) error {
	for i, a := range allow {
		if n := entity.UTF16Len(entity.NormalizeLeak(a)); n < entity.LeakMin {
			return fmt.Errorf("leakAllow[%d] 太短:正規化後只有 %d 字,至少要 %d 字(空字串或短句會讓外洩偵測失效)", i, n, entity.LeakMin)
		}
	}
	return nil
}

type turn struct {
	deps    TurnDeps
	ctx     context.Context
	history []entity.Message
	user    entity.Message
	added   []entity.Message
	last    LLMProvider
	// mu 保護 closed:Ask 在鎖裡「檢查還沒結束 → 扣額度」,RunTurn 返回前在鎖裡關門,
	// 所以 RunTurn 返回之後,被放棄的 Ask 不會再扣額度(沒有檢查與 Spend 之間的空窗)。
	mu     sync.Mutex
	closed bool
	// slot:設了 token 上限時一次只送一個呼叫。實際用量可能比預扣多,同時送好幾個就會一起超出。
	slot chan struct{}
}

// spend:這輪還沒結束(含 Ask 自己的 ctx)才扣額度。stopped = 已結束,沒扣。
func (t *turn) spend(ctxs ...context.Context) (ok, stopped bool) {
	t.mu.Lock()
	defer t.mu.Unlock() // Spend panic 也要放鎖,否則 RunTurn 關門時卡死
	if t.closed {
		return false, true
	}
	for _, c := range ctxs {
		if c.Err() != nil {
			return false, true
		}
	}
	return t.deps.Budget.Spend(), false
}

// reserveTokens:這輪還沒結束(含 Ask 自己的 ctx)才預扣。規則同 spend。
func (t *turn) reserveTokens(n int, ctxs ...context.Context) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, errStopped
	}
	for _, c := range ctxs {
		if c.Err() != nil {
			return 0, errStopped
		}
	}
	reserved, ok := t.deps.Budget.ReserveTokens(n)
	if !ok {
		return 0, errTokenCap
	}
	return reserved, nil
}

// settleTokens 把預扣的換成實際用量;輪已結束就不動(預扣的留著,寧可多算)。
func (t *turn) settleTokens(reserved, actual int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.deps.Budget.SettleTokens(reserved, actual)
	}
}

// tokensUsed 是一次呼叫的用量:provider 回報的(大於 0)優先,否則估算。出錯的呼叫,回報的輸出可能只是開頭的數字
// (Anthropic 先報 1),內容也可能不全,所以輸出至少算 maxOut。
func tokensUsed(m entity.Message, estIn, maxOut int) int {
	in, out := estIn, 0
	if m.Usage != nil {
		if m.Usage.Input > 0 {
			in = m.Usage.Input
		}
		out = max(0, m.Usage.Output)
	}
	if m.StopReason == "error" || m.StopReason == "aborted" {
		out = max(out, maxOut)
	} else if out == 0 {
		out = maxOut
		if j, err := entity.Stringify(m.Content); err == nil {
			out = entity.EstimateTokens(string(j))
		}
	}
	return addTokens(in, out)
}

// addTokens 相加不溢位;兩個都不是負數。
func addTokens(a, b int) int {
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

// RunTurn 跑一輪。只有設定檢查(ValidateLeakAllow)失敗會回 error,此時不送任何事件;其餘結果都在 TurnResult。
// ctx 取消或逾時後馬上返回,不等不理會 ctx 的工具、驗證器或 provider。
func RunTurn(ctx context.Context, history []entity.Message, user entity.Message, deps TurnDeps) (TurnResult, error) {
	if err := ValidateLeakAllow(deps.LeakAllow); err != nil {
		return TurnResult{}, err
	}
	if deps.Audit == nil {
		deps.Audit = entity.NullAudit()
	}
	deps.Audit = turnAudit{deps.Audit, deps.Turn}
	t := &turn{deps: deps, history: history, user: user, added: []entity.Message{user}, slot: make(chan struct{}, 1)}
	deps.Emit.Emit(Event{Type: "turn_start", Agent: deps.AgentID})
	tctx, cancel := context.WithTimeoutCause(ctx, deps.TurnTimeout, errTurnTimeout)
	t.ctx = tctx

	reason := t.run()
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	// 中止還在跑的請求(如逾時被放棄的複核)
	cancel()
	if reason == "timeout" {
		// 不在計時器觸發當下寫,而在 turn 的 goroutine 寫,不與其他稽核併發,順序同樣在 turn_end 之前
		ms := deps.TurnTimeout.Milliseconds()
		t.write(entity.AuditEvent{Kind: "timeout", Reason: fmt.Sprintf("%dms", ms)})
		deps.Emit.Emit(Event{Type: "notice", Agent: deps.AgentID, Text: fmt.Sprintf("✗ 本輪逾時已中止(%d 秒)", int64(math.Round(float64(ms)/1000)))})
	}
	// local 輪結束時快照(之後帳本被改也遮得到);失敗忽略,送 remote 時會再快照
	_ = try(func() error {
		if t.last != nil && t.last.Privacy() == entity.Local && deps.Masking.Snapshot != nil {
			snap, err := deps.Masking.Snapshot()
			if err != nil {
				return err
			}
			deps.MaskSet.Add(snap)
		}
		return nil
	})
	deps.Emit.Emit(Event{Type: "turn_end", Agent: deps.AgentID, Reason: reason})
	return TurnResult{Messages: t.added, StopReason: reason}, nil
}

// run:loop 回 error 或 panic → 已中止就是 aborted/timeout,否則 error。
func (t *turn) run() (reason string) {
	defer func() {
		if recover() != nil {
			reason = t.orError()
		}
	}()
	reason, err := t.loop()
	if err != nil {
		return t.orError()
	}
	return reason
}

func (t *turn) orError() string {
	if s := t.stopped(); s != "" {
		return s
	}
	return "error"
}

func (t *turn) stopped() string {
	if t.ctx.Err() == nil {
		return ""
	}
	if errors.Is(context.Cause(t.ctx), errTurnTimeout) {
		return "timeout"
	}
	return "aborted"
}

// write:稽核失敗(含 panic)不影響輪的結束。
func (t *turn) write(e entity.AuditEvent) {
	e.Agent = t.deps.AgentID
	_ = try(func() error { t.deps.Audit.Write(e); return nil })
}

// stripMessageLinks 對每個 text part 跑 StripUnsafeLinks;Content 複製一份,不改呼叫端的切片。
// 畫面與紀錄常把 text part 直接串起來(TextOf),! 與 [x] 分在兩個 part 會拼回圖片或連結:
// 串起來的文字再清一次會變的話,把全部文字併進第一個 text part、清理後的整段放那裡,其他 text part 拿掉
// (工具呼叫等其他 part 照原順序留著,原本在工具呼叫後面的文字會移到前面)。串起來再清不變的訊息不會被併;
// 看起來普通的訊息也可能被併(例如 ! 結尾接 [ 開頭,或連結長度上限從串起來的文字算),寧可多拿。
func stripMessageLinks(m entity.Message) entity.Message {
	content := make([]entity.Part, len(m.Content))
	first := -1
	for i, p := range m.Content {
		if p.Type == entity.PartText {
			p.Text = entity.StripUnsafeLinks(p.Text)
			if first < 0 {
				first = i
			}
		}
		content[i] = p
	}
	m.Content = content
	joined := entity.TextOf(m)
	clean := entity.StripUnsafeLinks(joined)
	if clean == joined {
		return m
	}
	merged := make([]entity.Part, 0, len(content))
	for i, p := range content {
		switch {
		case i == first:
			p.Text = clean
		case p.Type == entity.PartText:
			continue
		}
		merged = append(merged, p)
	}
	m.Content = merged
	return m
}

// ownMessage 複製 provider 交出來的訊息:provider 可能留著原本的資料繼續改(參數 map、用量),不能改到對話紀錄。
// 只有參數可以是任意值,所以只有它要深複製;不能複製就回錯,不留共用的資料。
func ownMessage(m entity.Message) (*entity.Message, error) {
	m.Content = slices.Clone(m.Content)
	for i, p := range m.Content {
		args, err := entity.CloneJSON(p.Args)
		if err != nil {
			return nil, err
		}
		m.Content[i].Args = args
	}
	if m.Usage != nil {
		u := *m.Usage
		m.Usage = &u
	}
	return &m, nil
}

func (t *turn) emitMessage(m entity.Message, final bool) {
	t.deps.Emit.Emit(Event{Type: "message", Agent: t.deps.AgentID, Message: &m, Final: final})
}

// 收哪些字串(toolCall args 的外洩檢查用)。
const (
	collectVals = 1 << iota // 字串值
	collectKeys             // 鍵名
)

// stringsOf 遞迴收字串值與(或)鍵名,what 是 collectVals、collectKeys 的組合;map 依鍵排序(JS 照插入順序,Go 沒有)。
func stringsOf(v any, what int, out []string) []string {
	switch x := v.(type) {
	case string:
		if what&collectVals != 0 {
			out = append(out, x)
		}
	case []any:
		for _, e := range x {
			out = stringsOf(e, what, out)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if what&collectKeys != 0 {
				out = append(out, k)
			}
			out = stringsOf(x[k], what, out)
		}
	}
	return out
}

// leaks 外洩檢查;panic 當外洩。比對三個版本,任一個外洩就算:只串文字與參數值的版本(鍵名、工具名稱插在中間
// 會打斷跨段的連續片段)、只串工具名稱與鍵名的版本(拆在幾個鍵名時參數值會插在中間),以及全部一起串的版本
// (外洩可能就在名稱裡)。這三種接法之外的拆法(鍵名與值交錯、兩個工具呼叫的鍵名、中間夾巢狀鍵名、文字接鍵名)
// 不在範圍內,契約已寫明:名稱與順序都由模型決定,固定幾種接法擋不完。
func (t *turn) leaks(m entity.Message) bool {
	leak := false
	err := try(func() error {
		var vals, names, full []string
		for _, p := range m.Content {
			if p.Type == entity.PartToolCall {
				vals = stringsOf(p.Args, collectVals, vals)
				names = stringsOf(p.Args, collectKeys, append(names, p.Name))
				full = stringsOf(p.Args, collectVals|collectKeys, append(full, p.Name))
			} else {
				vals = append(vals, p.Text)
				full = append(full, p.Text)
			}
		}
		if m.ErrorMessage != "" {
			vals = append(vals, m.ErrorMessage)
			full = append(full, m.ErrorMessage)
		}
		texts := []string{strings.Join(vals, "\n"), strings.Join(names, "\n"), strings.Join(full, "\n")}
		allow := append(slices.Clone(t.deps.LeakAllow), entity.SecurityPreamble)
		for _, src := range t.deps.LeakSources() {
			for _, text := range texts {
				if entity.LeaksPrompt(text, src, allow) {
					leak = true
					return nil
				}
			}
		}
		return nil
	})
	return err != nil || leak
}

// aborted 補上「已中止」的工具結果,對話紀錄才不會有沒結果的工具呼叫。notRun:這個呼叫沒有開始執行。
func (t *turn) aborted(c entity.Part, privacy entity.Privacy, notRun bool) {
	t.added = append(t.added, entity.Message{
		Role: entity.RoleToolResult, ToolCallID: c.ID, ToolName: c.Name,
		Content: []entity.Part{{Type: entity.PartText, Text: abortedText}}, IsError: true, Privacy: privacy, Ts: time.Now().UnixMilli(), NotRun: notRun,
	})
}

// block 整則換掉(不留工具呼叫、thinking、錯誤訊息)。
func (t *turn) block(m entity.Message) string {
	t.write(entity.AuditEvent{Kind: "output_block"})
	m.ErrorMessage, m.StopReason = "", "stop"
	m.Content = []entity.Part{{Type: entity.PartText, Text: blockedText}}
	t.added = append(t.added, m)
	t.emitMessage(m, true)
	return "blocked"
}

func toolCalls(m entity.Message) []entity.Part {
	var out []entity.Part
	for _, p := range m.Content {
		if p.Type == entity.PartToolCall {
			out = append(out, p)
		}
	}
	return out
}

type streamItem struct {
	ev       LLMEvent
	panicked string
	isPanic  bool
}

// call 送一次。provider panic 或沒有 done → stopReason error 的訊息。ctx 結束 → errStopped(不等 provider 自己停)。
// also 是送出前另外要檢查的 ctx:Ask 的 actx 結束時,ctx 可能還沒跟上。
// PrepareRequest 在呼叫端的 goroutine 跑(用呼叫端給的 MaskSet);只有讀串流在另一個 goroutine。
func (t *turn) call(ctx context.Context, p LLMProvider, system string, msgs []entity.Message, tools []ToolSpec, forward bool, set *entity.MaskSet, also ...context.Context) (entity.Message, error) {
	maxOut := t.deps.Policy.Limits.MaxOutputTokens
	if n := p.MaxTokens(); n > 0 { // 0 或負數不照送:有些服務把 -1 當不限,MaxOutputTokens 就失效了
		maxOut = min(maxOut, n)
	}
	req, err := PrepareRequest(PrepareInput{
		Provider: p, System: system, Messages: msgs, Tools: tools, MaxTokens: maxOut,
		Rewrite: t.deps.Rewrite, MaskSet: set, Masking: t.deps.Masking, Units: t.deps.Units, Audit: t.deps.Audit,
	})
	if err != nil {
		return entity.Message{}, err
	}
	// 先預扣輸入估算加輸出上限;中途結束(下面的 errStopped)拿不到用量,預扣的就不退
	raw, err := entity.Stringify(struct {
		System   string
		Messages []entity.Message
		Tools    []ToolSpec
	}{req.System, req.Messages, req.Tools})
	if err != nil {
		return entity.Message{}, err
	}
	estIn := entity.EstimateTokens(string(raw))
	if t.deps.Policy.Limits.TokensPerSession != nil {
		select {
		case t.slot <- struct{}{}:
			defer func() { <-t.slot }()
		case <-ctx.Done():
			return entity.Message{}, errStopped
		}
	}
	reserved, err := t.reserveTokens(addTokens(estIn, maxOut), append(also, t.ctx, ctx)...)
	if err != nil {
		return entity.Message{}, err
	}
	ch, quit := make(chan streamItem), make(chan struct{})
	defer close(quit)
	go func() {
		defer close(ch)
		defer func() {
			if r := recover(); r != nil {
				select {
				case ch <- streamItem{panicked: fmt.Sprint(r), isPanic: true}:
				case <-quit:
				}
			}
		}()
		for ev := range p.Stream(ctx, req) {
			// 要在交出去之前複製:交出去後 provider 就繼續跑
			if ev.Message != nil {
				var m *entity.Message
				if try(func() (err error) { m, err = ownMessage(*ev.Message); return err }) != nil {
					panic("模型回應的工具參數不能複製") // 由上面的 recover 變成出錯的回應;原本的錯誤可能帶參數內容,不用
				}
				ev.Message = m
			}
			select {
			case ch <- streamItem{ev: ev}:
			case <-quit:
				return // yield 回 false,provider 自己 return、關 body
			}
		}
	}()
	var msg *entity.Message
	errText := noDoneText
read:
	for {
		select {
		case <-ctx.Done():
			return entity.Message{}, errStopped
		case it, ok := <-ch:
			if !ok {
				break read
			}
			if it.isPanic {
				errText = it.panicked
				break read
			}
			if ctx.Err() != nil {
				return entity.Message{}, errStopped
			}
			if it.ev.Type == LLMEventDone {
				msg = it.ev.Message
				break read
			}
			if forward && (it.ev.Type == LLMEventTextDelta || it.ev.Type == LLMEventNotice) {
				t.deps.Emit.Emit(Event{Type: it.ev.Type, Agent: t.deps.AgentID, Text: it.ev.Text})
			}
		}
	}
	if ctx.Err() != nil {
		return entity.Message{}, errStopped
	}
	var m entity.Message
	if msg != nil {
		m = *msg
	} else {
		m = entity.Message{
			Role: entity.RoleAssistant, Content: []entity.Part{}, Ts: time.Now().UnixMilli(), Provider: p.Name(),
			StopReason: "error", ErrorMessage: entity.Redact(errText),
		}
	}
	t.settleTokens(reserved, tokensUsed(m, estIn, maxOut))
	m.Privacy = p.Privacy()
	return m, nil
}

func (t *turn) loop() (string, error) {
	d := t.deps
	agent := d.AgentID
	// 只影響數字核對(多標記),不影響防護
	// 另收使用者寫的「1.5K」「5 SOL」本體,回答照抄時才對得上;逐個 text part 收(串起來會黏出沒人寫過的數字)。
	// 去重後才加:核對只看值在不在,重複的值會把其他數字擠出 NumberBook 的上限。
	_ = try(func() error {
		nums := entity.CollectNumbers(t.user.Content)
		for _, p := range t.user.Content {
			if p.Type == "text" {
				nums = append(nums, entity.UserUnitNumbers(p.Text)...)
			}
		}
		seen := map[float64]bool{}
		nums = slices.DeleteFunc(nums, func(n float64) bool {
			dup := seen[n]
			seen[n] = true
			return dup
		})
		d.NumberBook.Add(nums)
		return nil
	})
	d.Budget.ResetTurn(agent)
	system := entity.SecurityPreamble + "\n\n" + d.System()
	// 順序照 Policy.Tools(Agent 預設的 Policy.Tools 就是註冊順序)
	var specs []ToolSpec
	for _, name := range d.Policy.Tools {
		if def, ok := d.Tools[name]; ok && !slices.ContainsFunc(specs, func(s ToolSpec) bool { return s.Name == name }) {
			specs = append(specs, ToolSpec{Name: def.Name, Description: def.Description, Parameters: def.Parameters})
		}
	}

	for n := 1; ; n++ {
		if s := t.stopped(); s != "" {
			return s, nil
		}
		if n > d.Policy.Limits.MaxModelCallsPerTurn {
			t.write(entity.AuditEvent{Kind: "cap", Reason: fmt.Sprintf("模型呼叫已達上限(%d 次)", d.Policy.Limits.MaxModelCallsPerTurn)})
			return "cap", nil
		}
		p := d.Provider()
		t.last = p
		msg, err := t.call(t.ctx, p, system, slices.Concat(t.history, t.added), specs, true, d.MaskSet)
		if errors.Is(err, errTokenCap) {
			t.write(entity.AuditEvent{Kind: "cap", Reason: fmt.Sprintf("%v(%d)", errTokenCap, *d.Policy.Limits.TokensPerSession)})
			return "cap", nil
		}
		if err != nil {
			return "", err
		}

		// 輸出檢查:text、thinking、toolCall 參數、錯誤訊息都比
		if t.leaks(msg) {
			return t.block(msg), nil
		}

		// 進對話紀錄與畫面前先拿掉不安全連結:出錯 / 中止的半截回答、帶工具呼叫的中間訊息也一樣(畫面會照 final 顯示)
		msg = stripMessageLinks(msg)

		if msg.StopReason == "error" || msg.StopReason == "aborted" {
			t.added = append(t.added, msg)
			// 串流中途斷掉時 content 可能已有工具呼叫:不執行,但補上結果,
			// 否則對話紀錄留下沒結果的工具呼叫,之後每一輪都被 provider 拒絕(400)
			for _, c := range toolCalls(msg) {
				t.aborted(c, msg.Privacy, true)
			}
			t.emitMessage(msg, true)
			return msg.StopReason, nil
		}

		if calls := toolCalls(msg); len(calls) > 0 {
			t.added = append(t.added, msg)
			t.emitMessage(msg, false)
			cap := false
			for _, c := range calls {
				if t.stopped() != "" {
					t.aborted(c, msg.Privacy, true)
					continue
				}
				// 訊息先固定在這一刻,規則用到才整理:規則可能留著 ctx,之後在別的 goroutine 呼叫
				// 只記切片邊界:之後只會往後加,已有的訊息不會改;沒有規則用到就不必合併
				history, added := t.history, t.added
				past := func() ([]entity.PastCall, error) {
					return entity.PastCalls(slices.Concat(history, added), func(name string) entity.Effects { return d.Tools[name].Effects })
				}
				r := ExecuteToolCall(t.ctx, c, ToolExecDeps{
					AgentID: agent, Turn: d.Turn, Tools: d.Tools, Policy: d.Policy, Budget: d.Budget, Privacy: msg.Privacy,
					Audit: d.Audit, Emit: d.Emit, HTTP: d.HTTP, FS: d.FS, Write: d.Write, Consent: d.Consent, MaskSet: d.MaskSet, Masking: d.Masking,
					Runner: d.Runner, HostCalls: d.HostCalls, Secrets: d.Secrets, Past: past,
				})
				// 已中止:結果不用;被放棄的 Execute 回來後也不會寫任何東西。有沒有執行過照實記,規則要看
				if t.ctx.Err() != nil {
					t.aborted(c, msg.Privacy, r.Message.NotRun)
					continue
				}
				t.added = append(t.added, r.Message)
				if r.Cap {
					cap = true
				}
				// 失敗結果不進:錯誤字串可能回顯參數。只影響數字核對(多標記);不能讓工具呼叫少了結果
				_ = try(func() error {
					if r.Message.IsError || r.Details == nil {
						return nil
					}
					d.NumberBook.Add(entity.CollectNumbers(r.Details))
					// hideResult 的工具整則不送 remote:原始資料也不進複核資料(複核可能送 remote);HideResult panic → 跳過(擋)
					if d.Masking.HideResult != nil {
						if _, hidden := d.Masking.HideResult(c.Name); hidden {
							return nil
						}
					}
					j, err := entity.Stringify(r.Details)
					if err != nil {
						return err
					}
					d.NumberBook.AddData(string(j))
					return nil
				})
			}
			if s := t.stopped(); s != "" {
				return s, nil
			}
			if cap {
				return "cap", nil
			}
			continue
		}

		return t.final(p, msg)
	}
}

// verifyState 是驗證器階段的複本:驗證器與它的 Ask 在別的 goroutine 跑,可能比 turn 活得久,只碰這裡。
type verifyState struct {
	mu      sync.Mutex // 保護 set、snapped;不在 hook 或串流期間持有
	set     *entity.MaskSet
	snapped bool
	book    *entity.NumberBook // 唯讀
}

func (v *verifyState) setCopy() *entity.MaskSet {
	v.mu.Lock()
	defer v.mu.Unlock()
	return entity.NewMaskSet(v.set.Values()...)
}

// final:驗證器 → 連結檢查(放最後,驗證器加的連結也拿掉)→ 對話紀錄也存改過的。
func (t *turn) final(p LLMProvider, msg entity.Message) (string, error) {
	d := t.deps
	text := entity.TextOf(msg)
	remote := p.Privacy() != entity.Local
	vs := &verifyState{set: entity.NewMaskSet(d.MaskSet.Values()...), book: d.NumberBook.Clone()}
	// mask:remote 時遮;快照只拿一次,失敗就 panic(VerifyCtx.Mask 沒有 error 回傳值;驗證器當成失敗、保留標記)
	mask := func(s string) string {
		if !remote {
			return s
		}
		vs.mu.Lock()
		need := !vs.snapped
		vs.mu.Unlock()
		if need {
			var snap []float64
			if d.Masking.Snapshot != nil {
				var err error
				if snap, err = d.Masking.Snapshot(); err != nil {
					panic(fmt.Errorf("遮蔽快照失敗:%w", err))
				}
			}
			vs.mu.Lock()
			vs.set.Add(snap)
			vs.snapped = true
			vs.mu.Unlock()
		}
		vs.mu.Lock()
		defer vs.mu.Unlock()
		return entity.MaskText(s, vs.set, d.Units...)
	}
	vc := VerifyCtx{
		Final: true,
		// remote 時每段先遮再截,截斷處才不會留半個沒遮的數字
		ToolData: func() string {
			if remote {
				return vs.book.Context(mask)
			}
			return vs.book.Context(nil)
		},
		KnownNumbers: vs.book.Values,
		Remote:       func() bool { return remote },
		Mask:         mask,
		Units:        slices.Clone(d.Units),
		// 與 Remote()/Mask 同一個 provider。任何失敗(含 panic)回 error。
		Ask: func(actx context.Context, system, user string) (reply string, err error) {
			defer func() {
				if r := recover(); r != nil {
					reply, err = "", fmt.Errorf("panic: %v", r)
				}
			}()
			// 請求在 Ask 的 ctx 或本輪結束時取消(驗證器可能傳進不相干的 ctx)
			sctx, cancel := context.WithCancel(t.ctx)
			defer cancel()
			defer context.AfterFunc(actx, cancel)()
			// actx 另外檢查:AfterFunc 在另一個 goroutine 取消 sctx,actx 剛結束時 sctx 可能還沒跟上
			if ok, stopped := t.spend(t.ctx, actx, sctx); stopped {
				return "", errStopped
			} else if !ok {
				return "", errNoBudget
			}
			q := entity.Message{Role: entity.RoleUser, Content: []entity.Part{{Type: entity.PartText, Text: user}}, Privacy: entity.Local, Ts: time.Now().UnixMilli()}
			m, err := t.call(sctx, p, system, []entity.Message{q}, []ToolSpec{}, false, vs.setCopy(), actx) // 空切片:Apple FM 估 token 時序列化成 "[]" 而不是 "null"
			if err != nil {
				return "", err
			}
			if m.StopReason == "error" || m.StopReason == "aborted" {
				return "", errAskFailed
			}
			return entity.TextOf(m), nil
		},
	}
	failed := false
	for _, v := range d.Verifiers {
		out, err := t.verify(v, text, vc)
		if err != nil {
			failed = true
			t.write(entity.AuditEvent{Kind: "output_flag", Reason: "驗證器失敗"})
		} else {
			text = out
		}
		if s := t.stopped(); s != "" {
			return s, nil
		}
	}
	// 驗證器都準時回來了:快照拿到的遮蔽數字併回共用集合
	d.MaskSet.Add(vs.setCopy().Values())
	// 驗證器失敗(R15)記在欄位,不加進文字:模型寫得出同樣的句子,驗證器也拿不掉欄位
	msg.Unverified = failed
	text = entity.StripUnsafeLinks(text)
	content := make([]entity.Part, 0, len(msg.Content)+1)
	for _, part := range msg.Content {
		if part.Type != entity.PartText {
			content = append(content, part)
		}
	}
	msg.Content = append(content, entity.Part{Type: entity.PartText, Text: text})
	// 驗證器可能貼進複核回覆:改過的文字再查一次外洩
	if t.leaks(msg) {
		return t.block(msg), nil
	}
	t.added = append(t.added, msg)
	t.emitMessage(msg, true)
	return "done", nil
}

// verify 跑一個驗證器,與 ctx(含逾時)賽跑:卡住的驗證器不會拖住這輪。error 或 panic → 失敗。
func (t *turn) verify(v Verifier, text string, vc VerifyCtx) (string, error) {
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- res{err: fmt.Errorf("panic: %v", r)}
			}
		}()
		s, err := v(t.ctx, text, vc)
		ch <- res{s, err}
	}()
	select {
	case r := <-ch:
		return r.s, r.err
	case <-t.ctx.Done():
		return "", t.ctx.Err()
	}
}
