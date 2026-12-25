package entity

import "errors"

var errPastCalls = errors.New("對話紀錄的工具呼叫與結果對不上")

// PastCalls 從對話紀錄整理出執行過的工具呼叫,依時間順序。NotRun 的不算;最後一批還沒有結果的(正在檢查的與排在後面的)不算。
// 呼叫與結果照同一批裡的順序配對,名稱與 id 也要相同:只看 id 會配錯,有些 provider 每次回應都從頭編號。對不上回錯。
// effects 回目前註冊的同名工具的 Effects,沒有這個工具時回空字串。
func PastCalls(msgs []Message, effects func(tool string) Effects) ([]PastCall, error) {
	var out []PastCall
	var open []Part // 還沒配到結果的呼叫
	for _, m := range msgs {
		if m.Role != RoleToolResult {
			if len(open) > 0 {
				return nil, errPastCalls
			}
			for _, p := range m.Content {
				if p.Type == PartToolCall {
					open = append(open, p)
				}
			}
			continue
		}
		if len(open) == 0 || open[0].Name != m.ToolName || open[0].ID != m.ToolCallID {
			return nil, errPastCalls
		}
		c := open[0]
		open = open[1:]
		if m.NotRun {
			continue
		}
		args, err := CloneJSON(c.Args)
		if err != nil {
			return nil, err
		}
		if args == nil {
			args = map[string]any{}
		}
		out = append(out, PastCall{Tool: c.Name, Args: args, Effects: effects(c.Name)})
	}
	return out, nil
}
