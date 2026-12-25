//go:build test && unix

package repository

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

var signKey = bytes.Repeat([]byte{7}, entity.AuditKeyMin)

func signedSink(t *testing.T, dir string) *fileAudit {
	t.Helper()
	a, err := NewSignedFileAudit(dir, signKey, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	return a.(*fileAudit)
}

func mustWrite(t *testing.T, a entity.AuditSink, n int) {
	t.Helper()
	for range n {
		if !a.Write(entity.AuditEvent{Kind: "tool", Tool: "quote"}) {
			t.Fatal("寫入失敗")
		}
	}
}

func mustClose(t *testing.T, a io.Closer) {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

// problems 驗 dir 裡的檔(舊的在前),回問題種類。
func problems(t *testing.T, dir string, names ...string) ([]string, entity.AuditReport) {
	t.Helper()
	var files []io.Reader
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, bytes.NewReader(b))
	}
	rep, err := entity.VerifyAudit([][]byte{signKey}, files)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, p := range rep.Problems {
		kinds = append(kinds, p.Kind)
	}
	return kinds, rep
}

func wantKinds(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("得到 %q,應為 %q", got, want)
	}
}

func TestSignedAuditFile(t *testing.T) {
	dir := t.TempDir()
	a := signedSink(t, dir)
	e := entity.AuditEvent{Kind: "tool", Run: "9f2c41d07be8a635", Seq: 1, Tool: "quote", Args: map[string]any{"q": "<a>"}}
	if !a.Write(e) || !a.Write(e) {
		t.Fatal("寫入失敗")
	}
	mustClose(t, a)
	ls := logLines(t, dir)
	for i, want := range []string{
		`^\{"ts":"[^"]+","kind":"tool","run":"9f2c41d07be8a635","seq":1,"tool":"quote","args":\{"q":"<a>"\},"chain":"[0-9a-f]{16}","n":1,"after":"new","mac":"[0-9a-f]{128}"\}$`,
		`"chain":"[0-9a-f]{16}","n":2,"mac":"[0-9a-f]{128}"\}$`,
		`^\{"ts":"[^"]+","kind":"audit_close","chain":"[0-9a-f]{16}","n":3,"end":true,"mac":"[0-9a-f]{128}"\}$`,
	} {
		if !regexp.MustCompile(want).MatchString(ls[i]) {
			t.Errorf("%s", ls[i])
		}
	}
	got, rep := problems(t, dir, "audit.log")
	wantKinds(t, got)
	if rep.Records != 3 || perm(t, filepath.Join(dir, "audit.log")) != 0o600 {
		t.Fatal(rep)
	}
	// 不簽章的輸出不變
	dir = t.TempDir()
	NewFileAudit(dir, nil).Write(e)
	if l := logLines(t, dir)[0]; !strings.HasSuffix(l, `"tool":"quote","args":{"q":"<a>"}}`) {
		t.Error(l)
	}
}

// 輪替後同一個 chain 接著編號:改名、copytruncate 都不誤報。
func TestSignedAuditRotation(t *testing.T) {
	for name, rotate := range map[string]func(p string) error{
		"改名": func(p string) error { return os.Rename(p, p+".1") },
		"copytruncate": func(p string) error {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.WriteFile(p+".1", b, 0o600); err != nil {
				return err
			}
			return os.Truncate(p, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a := signedSink(t, dir)
			mustWrite(t, a, 3)
			if err := rotate(filepath.Join(dir, "audit.log")); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, a, 2)
			mustClose(t, a)
			got, rep := problems(t, dir, "audit.log.1", "audit.log")
			wantKinds(t, got)
			if len(rep.Chains) != 1 || rep.Chains[0].Last != 6 {
				t.Fatal(rep.Chains)
			}
			got, _ = problems(t, dir, "audit.log")
			wantKinds(t, got, "missing")
		})
	}
}

func TestSignedAuditRestart(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.log")
	for range 3 {
		a := signedSink(t, dir)
		mustWrite(t, a, 2)
		mustClose(t, a)
	}
	got, rep := problems(t, dir, "audit.log")
	wantKinds(t, got)
	if len(rep.Chains) != 3 {
		t.Fatal(rep.Chains)
	}
	ls := logLines(t, dir)
	// 重啟後才截上一次的尾端:刪第二次執行的最後兩行
	os.WriteFile(p, []byte(strings.Join(slices.Delete(slices.Clone(ls), 4, 6), "\n")+"\n"), 0o600)
	got, _ = problems(t, dir, "audit.log")
	wantKinds(t, got, "missing", "open-end")
	// 上次斷電留下半行:下一次執行先換行
	os.WriteFile(p, []byte(ls[0]+"\n"+ls[1]+"\n"+ls[2]+"\n"+ls[3][:40]), 0o600)
	a := signedSink(t, dir)
	mustWrite(t, a, 1)
	mustClose(t, a)
	got, _ = problems(t, dir, "audit.log")
	wantKinds(t, got, "bad-line")
	// 接在沒有簽章的檔後面
	os.WriteFile(p, []byte(`{"kind":"old"}`+"\n"), 0o600)
	a = signedSink(t, dir)
	mustWrite(t, a, 1)
	mustClose(t, a)
	got, _ = problems(t, dir, "audit.log")
	wantKinds(t, got, "bad-line", "unknown-predecessor")
}

// 執行中檔案被換成檔尾是半行的檔:重新開檔時先換行,這一筆不會黏上去。開檔後第一筆沒寫成,下一筆也一樣。
func TestSignedAuditReopenTorn(t *testing.T) {
	for _, failFirst := range []bool{false, true} {
		reopenTorn(t, failFirst)
	}
}

// 讀不到檔尾時當成半行:先換行,多補的空行驗證時略過。
func TestSignedAuditUnreadableTail(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.log")
	a := signedSink(t, dir)
	mustWrite(t, a, 1)
	a.f.WriteString("half")
	wo, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o600) // 唯寫的 handle:讀檔尾會失敗
	if err != nil {
		t.Fatal(err)
	}
	a.f.Close()
	a.f = wo
	mustWrite(t, a, 1)
	mustClose(t, a)
	got, _ := problems(t, dir, "audit.log")
	wantKinds(t, got, "bad-line")
}

// 另一個 sink 在同一個檔留下半行:自己沒有寫入錯誤也要先換行,紀錄與結尾都驗得過。
func TestSignedAuditOtherSinkTorn(t *testing.T) {
	dir := t.TempDir()
	a, other := signedSink(t, dir), signedSink(t, dir)
	mustWrite(t, a, 1)
	mustWrite(t, other, 1)
	other.f.WriteString("half")
	mustWrite(t, a, 1)
	other.f.WriteString("half")
	mustClose(t, a)
	mustClose(t, other)
	got, _ := problems(t, dir, "audit.log")
	wantKinds(t, got, "bad-line", "bad-line")
}

func reopenTorn(t *testing.T, failFirst bool) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.log")
	a := signedSink(t, dir)
	mustWrite(t, a, 1)
	os.Rename(p, p+".1")
	os.WriteFile(p, []byte("half"), 0o600)
	if failFirst && a.Write(tooLongEvent()) {
		t.Fatal("太長的紀錄應該寫入失敗")
	}
	mustWrite(t, a, 1)
	mustClose(t, a)
	got, _ := problems(t, dir, "audit.log.1", "audit.log")
	wantKinds(t, got, "bad-line")
}

func TestSignedAuditSharedFile(t *testing.T) {
	dir := t.TempDir()
	sinks := []*fileAudit{signedSink(t, dir), signedSink(t, dir)}
	mustWrite(t, sinks[0], 1) // 先後開檔:兩個都看到空檔時也沒關係,但這樣 after 有對象
	mustWrite(t, sinks[1], 1)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 25 {
				if !sinks[i%2].Write(entity.AuditEvent{Kind: "tool"}) {
					t.Error("寫入失敗")
				}
			}
		})
	}
	wg.Wait()
	for _, a := range sinks {
		mustClose(t, a)
	}
	got, rep := problems(t, dir, "audit.log")
	wantKinds(t, got)
	if rep.Records != 204 || len(rep.Chains) != 2 {
		t.Fatal(rep)
	}
}

func TestSignedAuditWriteFailure(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.log")
	outside := filepath.Join(t.TempDir(), "x")
	// 開不了檔(symlink)時一筆都沒寫,恢復後編號從 1 連續
	os.Symlink(outside, p)
	a := signedSink(t, dir)
	for range 3 {
		if a.Write(entity.AuditEvent{Kind: "tool"}) {
			t.Fatal("應該失敗")
		}
	}
	os.Remove(p)
	mustWrite(t, a, 2)
	// 寫入失敗:handle 換成唯讀的同一個檔
	ro, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	rw := a.f
	a.f = ro
	if a.Write(entity.AuditEvent{Kind: "tool"}) || a.sign.n != 2 {
		t.Fatal("唯讀 handle 應該寫不進去", a.sign.n)
	}
	// 寫到一半:檔尾留下半行
	rw.WriteString(`{"ts":"half`)
	a.f = rw
	ro.Close()
	mustWrite(t, a, 2)
	mustClose(t, a)
	got, rep := problems(t, dir, "audit.log")
	wantKinds(t, got, "bad-line")
	if rep.Chains[0].Last != 5 {
		t.Fatal(rep.Chains)
	}
	// 只差換行沒寫:那一行算數,下一筆先補換行,沒有問題
	dir = t.TempDir()
	a = signedSink(t, dir)
	mustWrite(t, a, 2)
	p = filepath.Join(dir, "audit.log")
	st, _ := os.Stat(p)
	os.Truncate(p, st.Size()-1)
	a.sign.n = 1 // 退回第二筆寫入之前,當成那次只寫了 total-1
	a.sign.wrote(99, 100)
	if a.sign.n != 2 {
		t.Fatal(a.sign.n)
	}
	if a.sign.wrote(98, 100); a.sign.n != 2 {
		t.Fatal(a.sign.n)
	}
	mustWrite(t, a, 1)
	mustClose(t, a)
	got, _ = problems(t, dir, "audit.log")
	wantKinds(t, got)
}

// tooLongEvent 的一行超過 entity.AuditLineMax。
func tooLongEvent() entity.AuditEvent {
	many := map[string]any{}
	for i := range 6000 {
		many[string(rune('一'+i))] = strings.Repeat("x", 200)
	}
	return entity.AuditEvent{Kind: "tool", Args: many}
}

// Host 來自工具給的網址,可以有好幾 MB:要截短,照樣寫得進去、驗得過。
func TestSignedAuditLongFields(t *testing.T) {
	dir := t.TempDir()
	a := signedSink(t, dir)
	long := strings.Repeat("a", 2*entity.AuditLineMax)
	num := json.Number(strings.Repeat("9", 2*entity.AuditLineMax))
	if !a.Write(entity.AuditEvent{Kind: "egress_block", Host: long, Reason: long, By: long, Args: map[string]any{"n": num, "m": json.Number("12")}}) {
		t.Fatal("寫入失敗")
	}
	// 直接呼叫 sink、塞很多個參數:超過一行的上限就寫不進去,不用掉編號
	if a.Write(tooLongEvent()) || a.sign.n != 1 {
		t.Fatal("太長的紀錄應該寫入失敗")
	}
	mustClose(t, a)
	got, _ := problems(t, dir, "audit.log")
	wantKinds(t, got)
	l := logLines(t, dir)[0]
	if len(l) > 5000 || !strings.Contains(l, `"m":12`) || !strings.Contains(l, `"n":"`+strings.Repeat("9", 200)+`"`) {
		t.Fatal(len(l), l[:min(len(l), 300)])
	}
}

func TestSignedAuditClose(t *testing.T) {
	// 沒寫過:不建檔
	dir := t.TempDir()
	a := signedSink(t, dir)
	mustClose(t, a)
	if _, err := os.Stat(filepath.Join(dir, "audit.log")); err == nil {
		t.Fatal("不該建檔")
	}
	// 重複關閉不多寫;關閉後寫不進去
	a = signedSink(t, dir)
	mustWrite(t, a, 1)
	mustClose(t, a)
	mustClose(t, a)
	if a.Write(entity.AuditEvent{Kind: "tool"}) || len(logLines(t, dir)) != 2 {
		t.Fatal(logLines(t, dir))
	}
	// 呼叫端自己寫 audit_close 不算關閉
	dir = t.TempDir()
	a = signedSink(t, dir)
	a.Write(entity.AuditEvent{Kind: "audit_close"})
	got, _ := problems(t, dir, "audit.log")
	wantKinds(t, got, "open-end")
	// 結尾寫不進去:回錯,檔照樣關
	p := filepath.Join(dir, "audit.log")
	os.Remove(p)
	os.Symlink(filepath.Join(t.TempDir(), "x"), p)
	if err := a.Close(); err == nil || a.f != nil || !a.closed {
		t.Fatal(err)
	}
}

func TestSignedAuditKey(t *testing.T) {
	if _, err := NewSignedFileAudit(t.TempDir(), signKey[1:], nil); err == nil || err.Error() != "稽核金鑰至少 32 bytes" {
		t.Fatal(err)
	}
	// 金鑰會複製:之後清掉呼叫端的不影響
	dir := t.TempDir()
	k := bytes.Clone(signKey)
	a, err := NewSignedFileAudit(dir, k, nil)
	if err != nil {
		t.Fatal(err)
	}
	clear(k)
	mustWrite(t, a, 1)
	mustClose(t, a.(io.Closer))
	got, _ := problems(t, dir, "audit.log")
	wantKinds(t, got)
}
