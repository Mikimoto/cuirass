package cuirass

import (
	"os"

	"github.com/Mikimoto/cuirass/internal/repository/sandbox"
)

// SandboxMain 登記子 process 能執行的工具,要在 main 開頭、任何其他工作之前呼叫(契約 tool-sandbox)。
//
// 父 process(環境沒有 CUIRASS_SANDBOX):記下工具集合後返回。第二次呼叫、名稱重複的錯誤先記下,New 時回。
// 子 process(環境有 CUIRASS_SANDBOX,只由父 process 設定):Linux、macOS 上鎖住自己、執行工具、送回結果後結束,永不返回;
// 其他平台印「這個平台沒有沙箱」後以 2 結束,絕不執行沒上鎖的工具。
func SandboxMain(tools []ToolDef) {
	_ = sandbox.Register(tools) // 錯誤由登記表記下,New 時回
	if _, child := os.LookupEnv("CUIRASS_SANDBOX"); child {
		childMain()
	}
}
