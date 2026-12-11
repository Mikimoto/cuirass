# chatagent

在終端機跟 agent 來回對話的最小範例：讀一行、問模型、邊收邊印回答。遮蔽、外洩檢查、連結清理、沙箱、稽核都由 cuirass 做。

```sh
go run ./example/chatagent                       # 離線：stub provider 照劇本查一次股價再回答
ANTHROPIC_API_KEY=... go run ./example/chatagent # 接真的 Claude
```

輸入空行或 Ctrl-D 結束。
