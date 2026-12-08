// Package sandbox 讓每一次工具呼叫在被作業系統鎖住的子 process 裡執行(契約 tool-sandbox)。
// 父 process 重新執行同一個執行檔;父子用 fd 3(父→子)、fd 4(子→父)上的長度前綴 JSON 溝通。
// 子 process 送來的一切都不可信:有大小上限,格式錯就當工具失敗。
package sandbox

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// maxMsg 是單則訊息(不含 4 bytes 長度)的上限。
const maxMsg = 8 << 20

// failMsg 是子 process 起不來、異常結束、通訊壞掉或工具 panic 時給模型的錯誤。
const failMsg = "工具執行失敗"

var errTooLarge = errors.New("IPC 訊息超過 8 MiB")

// msg 是 IPC 的一則訊息。Type:lock | run | http | fs | write | host | reply | result。
type msg struct {
	Type string          `json:"type"`
	ID   int             `json:"id"`
	Body json.RawMessage `json:"body"`
}

// runReq 是父→子的執行請求。
type runReq struct {
	Tool      string         `json:"tool"`
	Args      map[string]any `json:"args"`
	ReadDirs  []string       `json:"readDirs"`
	WriteDirs []string       `json:"writeDirs"`
}

// resultBody 是子→父的最終結果。Content 是 entity.Stringify 的輸出,原樣傳。
type resultBody struct {
	Content json.RawMessage `json:"content"`
	Details any             `json:"details"`
	IsError bool            `json:"isError"`
	Failed  bool            `json:"failed"`
	Msg     string          `json:"msg"`
}

// replyBody 是父→子對代辦請求的回覆。Error 非 nil 就是失敗(空字串也算);Code 標出逾時或取消,
// 子 process 據此讓 errors.Is 對得到 context.DeadlineExceeded、context.Canceled。
type replyBody struct {
	Value json.RawMessage `json:"value"`
	Error *string         `json:"error,omitempty"`
	Code  string          `json:"code,omitempty"`
}

const (
	codeDeadline = "deadline"
	codeCanceled = "canceled"
)

// 代辦請求。內容可能是任意位元組的欄位用 []byte(base64):原樣到達,控制字元也不會讓 JSON 膨脹到 6 倍。
type (
	httpReq struct {
		URL     string            `json:"url"`
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
		Body    []byte            `json:"body"`
	}
	httpResp struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    []byte            `json:"body"`
	}
	fsReq struct {
		Path string `json:"path"`
	}
	writeReq struct {
		Path    string `json:"path"`
		Content []byte `json:"content"`
	}
	hostReq struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	}
)

// writeMsg 一次寫出一則訊息;超過 maxMsg 回 errTooLarge,什麼都不寫。
func writeMsg(w io.Writer, m msg) error {
	f, err := encodeMsg(m)
	if err == nil {
		_, err = w.Write(f)
	}
	return err
}

// encodeMsg 轉成一則完整的訊息(含長度);超過 maxMsg 回 errTooLarge。
// 用 entity.Stringify:不跳脫 <>&、U+2028,Content 的位元組才跟同一個 process 跑時一樣。
func encodeMsg(m msg) ([]byte, error) {
	b, err := entity.Stringify(m)
	if err != nil {
		return nil, err
	}
	if len(b) > maxMsg {
		return nil, errTooLarge
	}
	return append(binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(b)), uint32(len(b))), b...), nil
}

// readMsg 讀恰好一則訊息。不經緩衝(io.ReadFull),不會多讀到下一則;先檢查長度才配置。
func readMsg(r io.Reader) (msg, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return msg{}, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if n > maxMsg {
		return msg{}, errTooLarge
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return msg{}, err
	}
	var m msg
	if err := json.Unmarshal(b, &m); err != nil {
		return msg{}, err
	}
	if m.Type == "" {
		return msg{}, errors.New("IPC 訊息沒有 type")
	}
	return m, nil
}
