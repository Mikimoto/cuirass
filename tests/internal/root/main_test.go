//go:build test

package root_test

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Mikimoto/cuirass"
)

// TestMain 先用 SandboxMain 登記工具:沙箱的子 process 也是這個測試 binary,經這裡進 ChildMain。
func TestMain(m *testing.M) {
	cuirass.SandboxMain(rootTools())
	os.Exit(m.Run())
}

// rootTools 是這個測試 binary 用 SandboxMain 登記的工具;子 process 只找得到這裡的工具。
func rootTools() []cuirass.ToolDef {
	return append([]cuirass.ToolDef{rootWhich("sandbox"),
		rootProbe("root_none", cuirass.EffectsNone), rootProbe("root_net", cuirass.EffectsNetwork),
		rootProbe("root_fs", cuirass.EffectsFS), rootProbe("root_exec", cuirass.EffectsExec),
		rootChmod("root_chmod_none", cuirass.EffectsNone), rootChmod("root_chmod_write", cuirass.EffectsFSWrite), {
			Name: "root_echo", Description: "回傳 text 與執行它的 process id",
			Parameters: cuirass.Schema{"type": "object", "additionalProperties": false, "required": []any{"text"},
				"properties": map[string]any{"text": map[string]any{"type": "string"}}},
			Effects: cuirass.EffectsNone,
			Execute: func(_ context.Context, args map[string]any, _ cuirass.ToolCtx) (cuirass.ToolOutput, error) {
				out := map[string]any{"echo": args["text"], "pid": os.Getpid()}
				return cuirass.ToolOutput{Content: out, Details: out}, nil
			},
		}}, extraTools...)
}

// extraTools 是只在部分建置編得過的工具:用到 unix syscall 的(部分平台),以及 e2e_test.go 的(cuirass_internal_test tag),
// 由那些測試檔在 init 加進來。
var extraTools []cuirass.ToolDef

// rootWhich 回固定的字串:SandboxMain 登記回 "sandbox" 的那份,TestSandboxUsesRegisteredTool 在 AgentOptions.Tools 給回 "options" 的那份。
func rootWhich(v string) cuirass.ToolDef {
	return cuirass.ToolDef{
		Name: "root_which", Description: "回傳是哪一份定義", Effects: cuirass.EffectsNone,
		Parameters: cuirass.Schema{"type": "object", "additionalProperties": false},
		Execute: func(context.Context, map[string]any, cuirass.ToolCtx) (cuirass.ToolOutput, error) {
			return cuirass.ToolOutput{Content: v, Details: v}, nil
		},
	}
}

// rootProbe 在子 process 裡直接試各種動作(不經 tc 的走 os、net、os/exec),每項結果是 "ok" 或錯誤字串,放進 Details。
// 被擋一律從工具回的錯誤看出來,不能靠子 process 死掉(Task 1、8 的裁決)。
func rootProbe(name string, eff cuirass.Effects) cuirass.ToolDef {
	str := map[string]any{"type": "string"}
	return cuirass.ToolDef{
		Name: name, Description: "試讀寫、連線、執行", Effects: eff,
		Parameters: cuirass.Schema{"type": "object", "additionalProperties": false, "required": []any{"in", "out", "outside", "addr"},
			"properties": map[string]any{"in": str, "out": str, "outside": str, "addr": str}},
		Execute: func(ctx context.Context, a map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
			res := func(err error) string {
				if err != nil {
					return err.Error()
				}
				return "ok"
			}
			in, out, outside, addr := a["in"].(string), a["out"].(string), a["outside"].(string), a["addr"].(string)
			r := map[string]any{"pid": os.Getpid()}
			_, err := os.ReadFile(in)
			r["read_in"] = res(err)
			r["write_out"] = res(os.WriteFile(out, []byte(name), 0o600))
			r["write_in"] = res(os.WriteFile(filepath.Join(filepath.Dir(in), name), []byte(name), 0o600))
			_, err = os.ReadFile(outside)
			r["read_outside"] = res(err)
			if c, err := net.Dial("tcp", addr); err == nil {
				c.Close()
				r["dial"] = "ok"
			} else {
				r["dial"] = err.Error()
			}
			_, err = tc.HTTP(ctx, "https://"+addr+"/", cuirass.HTTPOptions{})
			r["http_allowed"] = res(err)
			_, err = tc.HTTP(ctx, "https://evil.example/", cuirass.HTTPOptions{})
			r["http_evil"] = res(err)
			b, err := exec.Command("/bin/echo", "hi").Output()
			if err == nil {
				r["exec_listed"] = string(b)
			} else {
				r["exec_listed"] = err.Error()
			}
			r["exec_unlisted"] = res(exec.Command("/bin/ls", "/").Run())
			return cuirass.ToolOutput{Content: "done", Details: r}, nil
		},
	}
}

// rootChmod 把 path 改成 mode;有 content 時再經 tc.Write 寫 path。結果("ok" 或錯誤字串)放進 Details。
func rootChmod(name string, eff cuirass.Effects) cuirass.ToolDef {
	str := map[string]any{"type": "string"}
	return cuirass.ToolDef{
		Name: name, Description: "改檔案權限再寫", Effects: eff,
		Parameters: cuirass.Schema{"type": "object", "additionalProperties": false, "required": []any{"path", "mode"},
			"properties": map[string]any{"path": str, "mode": map[string]any{"type": "number"}, "content": str}},
		Execute: func(ctx context.Context, a map[string]any, tc cuirass.ToolCtx) (cuirass.ToolOutput, error) {
			res := func(err error) string {
				if err != nil {
					return err.Error()
				}
				return "ok"
			}
			path := a["path"].(string)
			r := map[string]any{"chmod": res(os.Chmod(path, os.FileMode(a["mode"].(float64))))}
			if c, ok := a["content"].(string); ok {
				r["write"] = res(tc.Write(ctx, path, c))
			}
			return cuirass.ToolOutput{Content: "done", Details: r}, nil
		},
	}
}
