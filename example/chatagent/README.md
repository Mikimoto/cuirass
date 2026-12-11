# chatagent

在終端機跟 agent 來回對話的最小範例：讀一行、問模型、邊收邊印回答。工具白名單、次數上限、工具結果遮機密、沙箱、連結清理、提示詞外洩攔截由 cuirass 自動做。遮敏感數字要設 `Masking`，寫稽核檔要設 `Audit`，這個範例都沒設。

```sh
go run ./example/chatagent                       # 離線：stub provider 照劇本查一次股價再回答
ANTHROPIC_API_KEY=... go run ./example/chatagent # 接真的 Claude
```

輸入空行或 Ctrl-D 結束。

入門簡報（逐段講這個範例）：https://claude.ai/artifact/XninhjRmLrP5fzjZvqMMJe
