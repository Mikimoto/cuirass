//go:build test

package sandbox

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

func TestIPCRoundTrip(t *testing.T) {
	// content 裡的 <>& 與 U+2028 要原樣到達:同一個 process 跑的 Content 不跳脫它們
	content := []byte("{\"s\":\"<a&b> \"}")
	body, err := entity.Stringify(resultBody{Content: content, Details: map[string]any{"n": 1.5}, Msg: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for i, m := range []msg{{Type: "result", ID: 7, Body: body}, {Type: "reply", ID: 8, Body: json.RawMessage(`{"value":null}`)}} {
		if err := writeMsg(&buf, m); err != nil {
			t.Fatalf("#%d writeMsg:%v", i, err)
		}
	}
	m, err := readMsg(&buf)
	if err != nil || m.Type != "result" || m.ID != 7 {
		t.Fatalf("readMsg = %+v, %v", m, err)
	}
	var rb resultBody
	if err := json.Unmarshal(m.Body, &rb); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rb.Content, content) || rb.Msg != "x" {
		t.Fatalf("content 被改了:%s", rb.Content)
	}
	if m, err := readMsg(&buf); err != nil || m.Type != "reply" || m.ID != 8 {
		t.Fatalf("第二則 = %+v, %v", m, err)
	}
	if _, err := readMsg(&buf); err != io.EOF {
		t.Fatalf("讀完要 io.EOF,收到 %v", err)
	}

	// 剛好 maxMsg 放行
	pad := maxMsg - len(`{"type":"x","id":0,"body":""}`)
	exact := []byte(`{"type":"x","id":0,"body":"` + strings.Repeat("a", pad) + `"}`)
	buf.Reset()
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(exact)))
	buf.Write(exact)
	if m, err := readMsg(&buf); err != nil || m.Type != "x" {
		t.Fatalf("剛好 %d bytes 要放行:%v", maxMsg, err)
	}
}

// headerOnly 先給 4 bytes 長度,之後再被讀就讓測試失敗:超過上限時不能去讀(也不能配置)本體。
type headerOnly struct {
	t   *testing.T
	h   []byte
	off int
}

func (r *headerOnly) Read(p []byte) (int, error) {
	if r.off >= len(r.h) {
		r.t.Error("超過上限還去讀本體")
		return 0, io.EOF
	}
	n := copy(p, r.h[r.off:])
	r.off += n
	return n, nil
}

func TestIPCRejectsOversize(t *testing.T) {
	for _, n := range []uint32{maxMsg + 1, 1<<32 - 1} {
		h := binary.BigEndian.AppendUint32(nil, n)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := readMsg(&headerOnly{t: t, h: h})
		runtime.ReadMemStats(&after)
		if !errors.Is(err, errTooLarge) {
			t.Errorf("長度 %d:要 errTooLarge,收到 %v", n, err)
		}
		if d := after.TotalAlloc - before.TotalAlloc; d > 1<<20 {
			t.Errorf("長度 %d:配置了 %d bytes", n, d)
		}
	}
	// 送出端也擋:不寫出任何東西
	var buf bytes.Buffer
	big := json.RawMessage(`"` + strings.Repeat("a", maxMsg) + `"`)
	if err := writeMsg(&buf, msg{Type: "result", Body: big}); !errors.Is(err, errTooLarge) || buf.Len() != 0 {
		t.Fatalf("writeMsg 超過上限 = %v,寫出 %d bytes", err, buf.Len())
	}
}

func TestIPCRejectsGarbage(t *testing.T) {
	frame := func(b string) io.Reader {
		return bytes.NewReader(append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...))
	}
	cases := map[string]io.Reader{
		"不是 JSON":   frame("not json"),
		"空本體":       frame(""),
		"null":      frame("null"),
		"數字":        frame("5"),
		"沒有 type":   frame(`{"id":1}`),
		"type 不是字串": frame(`{"type":1}`),
		"後面多東西":     frame(`{"type":"x"} x`),
		"本體不完整":     bytes.NewReader(append(binary.BigEndian.AppendUint32(nil, 10), `{"type"`...)),
		"長度不完整":     bytes.NewReader([]byte{0, 0}),
	}
	for name, r := range cases {
		if m, err := readMsg(r); err == nil {
			t.Errorf("%s:要回錯,收到 %+v", name, m)
		}
	}
}
