//go:build test

package repository

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fuzz 測試:平常 go test 只跑種子;真的產生隨機輸入用 mise run fuzz。

// slowReader 每次最多交出 n bytes,把行尾與欄位切在任何地方。
type slowReader struct {
	s string
	n int
}

func (r *slowReader) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	n := copy(p, r.s[:min(r.n, len(r.s))])
	r.s = r.s[n:]
	return n, nil
}

// plainSSE 是整段讀進來的簡單寫法,拿來對答案。
func plainSSE(s string) []SseEvent {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	out, event, data := []SseEvent{}, "", []string(nil)
	for _, line := range append(strings.Split(strings.TrimPrefix(s, "\ufeff"), "\n"), "") {
		if line == "" {
			if data != nil {
				out = append(out, SseEvent{Event: event, Data: strings.Join(data, "\n")})
			}
			event, data = "", nil
			continue
		}
		field, val, _ := strings.Cut(line, ":")
		switch val = strings.TrimPrefix(val, " "); field {
		case "event":
			event = val
		case "data":
			data = append(data, val)
		}
	}
	return out
}

// 不管網路怎麼切,事件都一樣,也跟簡單寫法的結果一樣。
func FuzzParseSSE(f *testing.F) {
	for i, s := range []string{
		"", "data: a\n\n", "event: x\r\ndata: a\r\ndata: b\r\n\r\n", "data: a\r\rdata: b\r", "\xef\xbb\xbfdata: a\n\n", ": 註解\ndata\n\n",
		"data:  a\n\ndata: [DONE]\n\n", "event: x\n\ndata: y", "id: 1\nretry: 3\ndata:\n\n", "data: \xff\x00\n\r\n",
	} {
		f.Add(s, uint8(i))
	}
	f.Fuzz(func(t *testing.T, in string, size uint8) {
		if len(in) > 4096 {
			return
		}
		want := plainSSE(in)
		for _, n := range []int{1, int(size) + 1, len(in) + 1} {
			got := []SseEvent{}
			for e, err := range ParseSSE(&slowReader{in, n}) {
				if err != nil {
					t.Fatalf("沒超過上限卻回錯:%v\n輸入 %q", err, in)
				}
				got = append(got, e)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("一次 %d bytes\n輸入 %q\n得到 %q\n預期 %q", n, in, got, want)
			}
		}
	})
}

// 模型給的路徑怎麼寫都讀不到、改不到允許的資料夾外面。隔壁資料夾的名稱故意以允許的資料夾開頭。
func FuzzFSPath(f *testing.F) {
	base, err := filepath.EvalSymlinks(f.TempDir())
	must(f, err)
	dir, out := filepath.Join(base, "in"), filepath.Join(base, "in2")
	must(f, os.MkdirAll(filepath.Join(dir, "sub"), 0o700))
	must(f, os.Mkdir(out, 0o700))
	secret := filepath.Join(out, "x")
	must(f, os.WriteFile(filepath.Join(dir, "a"), []byte("ok"), 0o600))
	must(f, os.WriteFile(secret, []byte("secret"), 0o600))
	for name, target := range map[string]string{"file": secret, "dir": out, "up": ".."} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			f.Logf("建不了 symlink,跳過 %s:%v", name, err)
		}
	}
	read, closeRead, err := NewFSReader([]string{dir}, nil)
	must(f, err)
	write, closeWrite, err := NewFSWriter([]string{dir}, nil)
	must(f, err)
	f.Cleanup(func() { _, _ = closeRead(), closeWrite() })
	for _, s := range []string{
		"/a", "/new", "/sub/new", "", "/", "2/x", "/../in2/x", "/sub/../../in2/x", "/./a", "//a", "/file", "/dir/x", "/dir/new", "/up/in2/x", "/up/new",
		"/a/../../in2/x", "/a\x00", "\\..\\in2\\x", "/sub/..", "/\xff",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, tail string) {
		path := dir + tail // 直接相接:filepath.Join 會先把 .. 整理掉
		ctx := context.Background()
		if got, err := read(ctx, path); err == nil && got != "ok" && got != "new" {
			t.Fatalf("讀到外面的內容 %q\n路徑 %q", got, path)
		}
		werr := write(ctx, path, "new")
		// 先看外面再清理:路徑經過 symlink 時,清理會連寫到外面的檔案一起刪掉
		ents, err := os.ReadDir(out)
		must(t, err)
		if b, err := os.ReadFile(secret); err != nil || string(b) != "secret" || len(ents) != 1 {
			t.Fatalf("外面的資料夾被動到:%q %v %v\n路徑 %q", b, err, ents, path)
		}
		if werr == nil {
			clean := filepath.Clean(path)
			if !strings.HasPrefix(clean, dir+string(filepath.Separator)) {
				t.Fatalf("寫到外面 %q", path)
			}
			// 字面上在裡面還不夠:照 symlink 走到的實際位置也要在裡面
			if real, err := filepath.EvalSymlinks(clean); err != nil || !strings.HasPrefix(real, dir+string(filepath.Separator)) {
				t.Fatalf("實際寫到外面 %q %v\n路徑 %q", real, err, path)
			}
			must(t, os.Remove(clean))
			if clean == filepath.Join(dir, "a") {
				must(t, os.WriteFile(clean, []byte("ok"), 0o600))
			}
		}
	})
}
