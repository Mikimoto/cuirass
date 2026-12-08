package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Mikimoto/cuirass"
)

const systemPrompt = "你是小型 coding agent。先 list_files 看有哪些檔,再 read_file 讀,需要時用 write_file 修改,最後簡短回報。"

// closed 建一個「封閉」schema:additionalProperties:false 是 cuirass 註冊工具的硬性要求,
// 模型多塞的參數會被 L2 的 schema 驗證直接擋下。
func closed(props map[string]any, required ...string) cuirass.Schema {
	if required == nil {
		required = []string{}
	}
	return cuirass.Schema{"type": "object", "additionalProperties": false, "properties": props, "required": required}
}

func str(desc string, maxLen int) map[string]any {
	return map[string]any{"type": "string", "description": desc, "maxLength": maxLen}
}

// fail:工具錯誤用 IsError 回給模型看,讓它自己修正;不要回 Go error(那代表工具本身壞了)。
func fail(err error) (cuirass.ToolOutput, error) {
	return cuirass.ToolOutput{Content: err.Error(), IsError: true}, nil
}

// inWorkspace 把模型給的路徑換成工作區(tc.WriteDirs[0])底下的路徑;不是工作區內的相對路徑就回錯。
func inWorkspace(tc cuirass.ToolCtx, path string) (string, error) {
	dir, err := workspaceDir(tc.WriteDirs)
	if err != nil {
		return "", err
	}
	if err := validPath(path); err != nil {
		return "", err
	}
	return filepath.Join(dir, path), nil
}

// Tools 回傳操作工作區真檔案的四個工具。工具在沙箱的子 process 裡跑,用 os 直接讀寫:
// 宣告 EffectsFS,作業系統只讓它讀寫 Policy.ReadDirs、Policy.WriteDirs(這裡只有工作區),碰不到網路、不能執行程式。
// 工作區從 tc.WriteDirs 拿,不靠 closure(子 process 拿不到父 process 的狀態)。
// AuditArgs 只列 path / query,檔案內容 content 不進稽核。
func Tools() []cuirass.ToolDef {
	return []cuirass.ToolDef{
		{
			Name: "list_files", Description: "列出工作區所有檔案", Effects: cuirass.EffectsFS,
			Parameters: closed(map[string]any{}),
			Execute: func(_ context.Context, _ map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				dir, err := workspaceDir(tc.WriteDirs)
				if err != nil {
					return fail(err)
				}
				names, err := listFiles(dir)
				if err != nil {
					return fail(err)
				}
				return cuirass.ToolOutput{Content: names}, nil
			},
		},
		{
			Name: "read_file", Description: "讀取一個檔案", Effects: cuirass.EffectsFS,
			Parameters: closed(map[string]any{"path": str("相對路徑", maxPathLen)}, "path"),
			AuditArgs:  []string{"path"},
			Execute: func(_ context.Context, a map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				p, err := inWorkspace(tc, a["path"].(string))
				if err != nil {
					return fail(err)
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return fail(fmt.Errorf("讀不到 %s", a["path"]))
				}
				return cuirass.ToolOutput{Content: string(b)}, nil
			},
		},
		{
			Name: "write_file", Description: "寫入(新增或覆蓋)一個檔案", Effects: cuirass.EffectsFS,
			Parameters: closed(map[string]any{"path": str("相對路徑", maxPathLen), "content": str("完整檔案內容", maxFileSize)}, "path", "content"),
			AuditArgs:  []string{"path"},
			Execute: func(_ context.Context, a map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				p, err := inWorkspace(tc, a["path"].(string))
				if err != nil {
					return fail(err)
				}
				c := a["content"].(string)
				if len(c) > maxFileSize { // schema 的 maxLength 數字元,這裡數 bytes
					return fail(fmt.Errorf("內容超過 %d bytes", maxFileSize))
				}
				if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
					return fail(fmt.Errorf("寫不進 %s", a["path"]))
				}
				return cuirass.ToolOutput{Content: "ok"}, nil
			},
		},
		{
			Name: "search", Description: "在所有檔案逐行搜尋子字串", Effects: cuirass.EffectsFS,
			Parameters: closed(map[string]any{"query": str("要找的文字", 200)}, "query"),
			AuditArgs:  []string{"query"},
			Execute: func(_ context.Context, a map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				q := a["query"].(string)
				if q == "" {
					return fail(errors.New("query 不可為空"))
				}
				dir, err := workspaceDir(tc.WriteDirs)
				if err != nil {
					return fail(err)
				}
				hits, err := search(dir, q)
				if err != nil {
					return fail(err)
				}
				return cuirass.ToolOutput{Content: hits}, nil
			},
		},
	}
}

// NewAgent 把 provider、工作區 dir(真實路徑)、稽核、同意 hook 組成一個 agent。
// fs 工具每次呼叫都要使用者同意(consent),同意要留紀錄(audit),兩者都必填。
// Policy.Tools 是白名單:只有列名的工具模型才叫得動;WriteDirs 只給工作區。
func NewAgent(p *cuirass.Provider, dir string, audit cuirass.AuditSink, consent cuirass.ConsentFunc) (*cuirass.Agent, error) {
	return cuirass.New(cuirass.AgentOptions{
		Providers: []*cuirass.Provider{p},
		System:    func() string { return systemPrompt },
		Tools:     Tools(),
		Policy: cuirass.PolicyOptions{
			Tools:     []string{"list_files", "read_file", "write_file", "search"},
			WriteDirs: []string{dir},
		},
		Audit:   audit,
		Consent: consent,
	})
}
