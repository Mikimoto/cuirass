# chatagent

在終端機跟 agent 來回對話的最小範例：讀一行、問模型、邊收邊印回答。工具白名單、次數上限、工具結果遮機密、沙箱、連結清理、提示詞外洩攔截由 cuirass 自動做。遮敏感數字要設 `Masking`，寫稽核檔要設 `Audit`，這個範例都沒設。

```sh
go run ./example/chatagent                        # 離線：stub provider 照劇本查一次股價再回答
SPLASH_MODEL=<id> go run ./example/chatagent      # 接本機的 splash
```

接 splash 前先在另一個終端機開服務，等它印出 Ready，再查 model id：

```sh
splash serve --model unsloth/Qwen3.8-27B-GGUF:UD-Q4_K_M
curl -s http://127.0.0.1:8000/v1/models   # SPLASH_MODEL 填這裡回的 id
```

埠號跟 `splash serve` 一樣看 `SPLASH_PORT`，預設 8000。provider 明填 `local`，送出前不遮蔽數字。模型不支援工具呼叫時只會純聊天，不會印 `[工具] get_price`。

輸入空行或 Ctrl-D 結束。一行的上限是 64 KiB（`bufio.Scanner` 的預設值），超過會印 `token too long` 並結束。

平台：macOS 要有能執行的 `/usr/bin/sandbox-exec`；Linux 要核心 6.2 以上、amd64 或 arm64，不符合時建立 agent 就回錯。其他平台（例如 Windows）沒有沙箱，`get_price` 會直接在同一個 process 裡跑。

入門簡報（逐段講這個範例）：https://claude.ai/artifact/XninhjRmLrP5fzjZvqMMJe
