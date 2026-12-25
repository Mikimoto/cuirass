//go:build test

package entity

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

var (
	auditK1 = bytes.Repeat([]byte{1}, AuditKeyMin)
	auditK2 = bytes.Repeat([]byte{2}, AuditKeyMin)
)

const chainA, chainB = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"

// sealed 造一行。after 只在 n = 1 時寫。
func sealed(key []byte, chain string, n int, after string, end bool) string {
	s := fmt.Sprintf(`{"kind":"tool","args":{"x":",\"mac\":\""},"chain":%q,"n":%d`, chain, n)
	if n == 1 {
		s += fmt.Sprintf(`,"after":%q`, after)
	}
	if end {
		s += `,"end":true`
	}
	return string(SealAuditLine(key, []byte(s+"}")))
}

// chainLines 造一個 n 筆、正常關閉的 chain。
func chainLines(key []byte, chain, after string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, sealed(key, chain, i, after, i == n))
	}
	return out
}

func auditFile(lines []string) io.Reader { return strings.NewReader(strings.Join(lines, "\n") + "\n") }

func verify(t *testing.T, keys [][]byte, files ...[]string) AuditReport {
	t.Helper()
	var rs []io.Reader
	for _, f := range files {
		rs = append(rs, auditFile(f))
	}
	rep, err := VerifyAudit(keys, rs)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// brief 把問題寫成「種類@檔:行-行 chain 前兩字 From-To」。
func brief(rep AuditReport) []string {
	var out []string
	for _, p := range rep.Problems {
		s := fmt.Sprintf("%s@%d:%d-%d", p.Kind, p.File, p.Line, p.LastLine)
		if p.Chain != "" {
			s += fmt.Sprintf(" %s %d-%d", p.Chain[:2], p.From, p.To)
		}
		out = append(out, s)
	}
	return out
}

func wantProblems(t *testing.T, rep AuditReport, want ...string) {
	t.Helper()
	if got := brief(rep); !slices.Equal(got, want) {
		t.Errorf("得到 %q\n應為 %q", got, want)
	}
}

func TestSealAuditLine(t *testing.T) {
	line := sealed(auditK1, chainA, 1, AuditAfterNew, false)
	if !strings.HasPrefix(line, `{"kind":"tool"`) || len(line)-strings.LastIndex(line, `,"mac":"`) != auditSuffixLen {
		t.Fatal(line)
	}
	if s, ok := openAuditLine([][]byte{auditK1}, []byte(line)); !ok || s.Chain != chainA || s.N != 1 || s.After != "new" || s.End {
		t.Fatal(s, ok)
	}
	// 固定的格式:HMAC-SHA512(key, "cuirass-audit\x00" + 本文),值由 Python hmac 算出。改了就驗不了舊檔
	if got, want := string(SealAuditLine(auditK1, []byte(`{"a":1}`))), `{"a":1,"mac":"aaefb5aea6e4287c54532de24a9062f093e685edce9b2f18ee6cca82affde18062d2271cdbe140f45ae869285613e0b9628e18455ccc7c6f1adced8c9dad1684"}`; got != want {
		t.Fatal(got)
	}
	// 簽章對但欄位不合格式,一律不收
	for _, obj := range []string{
		`{"a":1}`, `{"chain":"x","n":1,"after":"new"}`, `{"chain":"` + chainA + `","n":0}`, `{"chain":"` + chainA + `","n":-1}`,
		`{"chain":"` + chainA + `","n":1}`, `{"chain":"` + chainA + `","n":1,"after":"` + chainB + `:0"}`,
		`{"chain":"` + chainA + `","n":1,"after":"` + chainB + `:99999999999999999999"}`, `{oops}`,
	} {
		if _, ok := openAuditLine([][]byte{auditK1}, SealAuditLine(auditK1, []byte(obj))); ok {
			t.Error("收下了", obj)
		}
	}
}

func TestVerifyAuditClean(t *testing.T) {
	a := chainLines(auditK1, chainA, "new", 4)
	b := chainLines(auditK1, chainB, chainA+":4", 3)
	keys := [][]byte{auditK1}
	rep := verify(t, keys, append(slices.Clone(a), b...))
	wantProblems(t, rep)
	if rep.Records != 7 || rep.Truncated || !slices.Equal(rep.Chains, []AuditChain{{chainA, 0, 4, true}, {chainB, 0, 3, true}}) {
		t.Fatalf("%+v", rep)
	}
	// 同一個 chain 跨檔(輪替)
	wantProblems(t, verify(t, keys, a[:2], append(slices.Clone(a[2:]), b...)))
	// 兩個 sink 交錯:B 開始時 A 寫到 2,之後 A 還在寫
	b = chainLines(auditK1, chainB, chainA+":2", 3)
	wantProblems(t, verify(t, keys, []string{a[0], a[1], b[0], a[2], b[1], b[2], a[3]}))
	// 最後一行沒有換行也收
	rep, err := VerifyAudit(keys, []io.Reader{strings.NewReader(strings.Join(a, "\n"))})
	if err != nil || len(rep.Problems) != 0 || rep.Records != 4 {
		t.Fatal(rep, err)
	}
	// 空檔沒有問題也沒有紀錄:要看 Records
	if rep := verify(t, keys, nil); rep.Records != 0 {
		t.Fatal(rep)
	}
}

func TestVerifyAuditTamper(t *testing.T) {
	keys := [][]byte{auditK1}
	base := chainLines(auditK1, chainA, "new", 6)
	for _, c := range []struct {
		name string
		edit func(l []string) []string
		want []string
	}{
		{"改內容", func(l []string) []string { l[2] = strings.Replace(l[2], "tool", "fool", 1); return l }, []string{"bad-line@0:3-3", "missing@0:4-4 aa 3-3"}},
		{"改編號", func(l []string) []string { l[2] = strings.Replace(l[2], `"n":3`, `"n":9`, 1); return l }, []string{"bad-line@0:3-3", "missing@0:4-4 aa 3-3"}},
		{"mac 改成大寫", func(l []string) []string {
			i := strings.LastIndex(l[2], ":")
			l[2] = l[2][:i] + strings.ToUpper(l[2][i:])
			return l
		}, []string{"bad-line@0:3-3", "missing@0:4-4 aa 3-3"}},
		{"行尾多空白", func(l []string) []string { l[2] += " "; return l }, []string{"bad-line@0:3-3", "missing@0:4-4 aa 3-3"}},
		{"拿掉 mac", func(l []string) []string {
			l[2] = l[2][:strings.LastIndex(l[2], `,"mac"`)] + "}"
			return l
		}, []string{"bad-line@0:3-3", "missing@0:4-4 aa 3-3"}},
		{"刪一行", func(l []string) []string { return slices.Delete(l, 2, 3) }, []string{"missing@0:3-3 aa 3-3"}},
		{"刪一段", func(l []string) []string { return slices.Delete(l, 1, 4) }, []string{"missing@0:2-2 aa 2-4"}},
		{"刪開頭", func(l []string) []string { return l[2:] }, []string{"missing@0:1-1 aa 1-2"}},
		{"插假的兩行", func(l []string) []string { return slices.Insert(l, 2, `{"kind":"tool"}`, "x") }, []string{"bad-line@0:3-4"}},
		{"插空行", func(l []string) []string { return slices.Insert(l, 2, "", "") }, nil},
		{"複製一行", func(l []string) []string { return slices.Insert(l, 3, l[1]) }, []string{"out-of-order@0:4-4 aa 2-2"}},
		{"複製最後一行", func(l []string) []string { return append(l, l[5]) }, []string{"out-of-order@0:7-7 aa 6-6"}},
		{"對調兩行", func(l []string) []string { l[2], l[3] = l[3], l[2]; return l }, []string{"missing@0:3-3 aa 3-3", "out-of-order@0:4-4 aa 3-3"}},
		{"截尾", func(l []string) []string { return l[:4] }, []string{"open-end@0:4-4 aa 4-4"}},
		{"搬進別的 chain 的一行", func(l []string) []string {
			return slices.Insert(l, 2, sealed(auditK1, chainB, 5, "", true))
		}, []string{"missing@0:3-3 bb 1-4"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			wantProblems(t, verify(t, keys, c.edit(slices.Clone(base))), c.want...)
		})
	}
	// 檔案順序給反、同一個檔給兩次
	wantProblems(t, verify(t, keys, base[3:], base[:3]), "missing@0:1-1 aa 1-3", "out-of-order@1:1-1 aa 1-1", "out-of-order@1:2-2 aa 2-2", "out-of-order@1:3-3 aa 3-3")
	// 壞行不跨檔合併
	wantProblems(t, verify(t, keys, []string{"x"}, slices.Insert(slices.Clone(base), 1, "y")), "bad-line@0:1-1", "bad-line@1:2-2")
}

func TestVerifyAuditPredecessor(t *testing.T) {
	keys := [][]byte{auditK1}
	a := chainLines(auditK1, chainA, "new", 4)
	b := chainLines(auditK1, chainB, chainA+":4", 2)
	// 整段執行被刪、重啟後才截上一次的尾端
	wantProblems(t, verify(t, keys, b), "no-predecessor@0:1-1 bb 1-1")
	wantProblems(t, verify(t, keys, append(a[:2:2], b...)), "missing@0:3-3 aa 3-4", "open-end@0:2-2 aa 2-2")
	wantProblems(t, verify(t, keys, chainLines(auditK1, chainB, "unknown", 2)), "unknown-predecessor@0:1-1 bb 1-1")
}

func TestVerifyAuditKeys(t *testing.T) {
	a := chainLines(auditK1, chainA, "new", 3)
	b := chainLines(auditK2, chainB, "unknown", 3)
	both := append(slices.Clone(a), b...)
	rep := verify(t, [][]byte{auditK2, auditK1}, both)
	wantProblems(t, rep, "unknown-predecessor@0:4-4 bb 1-1")
	if rep.Chains[0].Key != 1 || rep.Chains[1].Key != 0 {
		t.Fatalf("%+v", rep.Chains)
	}
	wantProblems(t, verify(t, [][]byte{auditK2}, both), "bad-line@0:1-3", "unknown-predecessor@0:4-4 bb 1-1")
	// 拿到舊金鑰的人補不進新金鑰的 chain
	b[1] = sealed(auditK1, chainB, 2, "", false)
	wantProblems(t, verify(t, [][]byte{auditK1, auditK2}, b), "unknown-predecessor@0:1-1 bb 1-1", "bad-line@0:2-2", "missing@0:3-3 bb 2-2")
}

func TestVerifyAuditLimits(t *testing.T) {
	keys := [][]byte{auditK1}
	// 剛好 1 MiB 的行收,多一個 byte 不收;過長的行不影響下一行
	exact := func(size int) string {
		obj := `{"chain":"` + chainA + `","n":1,"after":"new","host":"`
		return string(SealAuditLine(auditK1, []byte(obj+strings.Repeat("a", size-len(obj)-1-auditSuffixLen)+`"}`)))
	}
	if l := exact(AuditLineMax); len(l) != AuditLineMax {
		t.Fatal(len(l))
	}
	rest := chainLines(auditK1, chainA, "new", 3)[1:]
	wantProblems(t, verify(t, keys, append([]string{exact(AuditLineMax)}, rest...)))
	for _, size := range []int{AuditLineMax + 1, 3 * AuditLineMax} {
		wantProblems(t, verify(t, keys, append([]string{exact(size)}, rest...)), "bad-line@0:1-1", "missing@0:2-2 aa 1-1")
	}
	// 一大段壞行併成一筆;問題最多 1000 筆
	rep := verify(t, keys, slices.Repeat([]string{"x"}, 5000))
	wantProblems(t, rep, "bad-line@0:1-5000")
	var many []string
	for range auditMaxProblems + 5 {
		many = append(many, rest[0], "x")
	}
	if rep := verify(t, keys, many); len(rep.Problems) != auditMaxProblems || !rep.Truncated {
		t.Fatal(len(rep.Problems), rep.Truncated)
	}
}

func TestVerifyAuditInput(t *testing.T) {
	ok := []io.Reader{strings.NewReader("")}
	boom := errors.New("boom")
	for name, c := range map[string]struct {
		keys  [][]byte
		files []io.Reader
		want  string
	}{
		"沒金鑰":    {nil, ok, "至少要一把金鑰"},
		"金鑰太短":   {[][]byte{auditK1, auditK1[1:]}, ok, "第 2 把稽核金鑰短於 32 bytes"},
		"沒檔案":    {[][]byte{auditK1}, nil, "至少要一個檔案"},
		"檔案 nil": {[][]byte{auditK1}, []io.Reader{nil}, "第 1 個稽核檔是 nil"},
		"讀檔失敗":   {[][]byte{auditK1}, []io.Reader{iotest.ErrReader(boom)}, "第 1 個稽核檔讀取失敗:boom"},
	} {
		if _, err := VerifyAudit(c.keys, c.files); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s:%v", name, err)
		}
	}
}

func TestLastAuditRef(t *testing.T) {
	l := chainLines(auditK1, chainA, "new", 3)
	for tail, want := range map[string]string{
		"":                                 "unknown",
		"\n\n":                             "unknown",
		"garbage":                          "unknown",
		l[0] + "\n" + l[1] + "\n":          chainA + ":2",
		l[0] + "\n" + l[1]:                 chainA + ":2",
		l[0] + "\n" + l[1][:50]:            chainA + ":1",
		l[0][9:] + "\n" + l[1] + "\n\nx\n": chainA + ":2",
	} {
		if got := LastAuditRef(auditK1, []byte(tail)); got != want {
			t.Errorf("%.30q…:%s,應為 %s", tail, got, want)
		}
	}
	if got := LastAuditRef(auditK2, []byte(l[0])); got != "unknown" {
		t.Error(got)
	}
}

// 對一份已關閉的單一 chain 隨機改:只要內容跟原本不同、還有剩紀錄,就一定有問題。
func FuzzVerifyAudit(f *testing.F) {
	orig := chainLines(auditK1, chainA, "new", 6)
	f.Add([]byte{0, 2, 0, 0}, []byte("x"))
	f.Add([]byte{1, 2, 4, 0, 2, 1, 3, 0}, []byte("\n"))
	f.Add([]byte{3, 40, 7, 9}, []byte("}"))
	f.Fuzz(func(t *testing.T, ops, junk []byte) {
		lines := slices.Clone(orig)
		for ; len(ops) >= 4 && len(lines) > 0; ops = ops[4:] {
			i, j := int(ops[1])%len(lines), int(ops[2])%len(lines)
			switch ops[0] % 5 {
			case 0:
				lines = slices.Delete(lines, i, i+1)
			case 1:
				lines[i], lines[j] = lines[j], lines[i]
			case 2:
				lines = slices.Insert(lines, i, lines[j])
			case 3:
				at := (int(ops[2])<<8 | int(ops[3])) % (len(lines[i]) + 1)
				lines[i] = lines[i][:at] + string(junk) + lines[i][at:]
			case 4:
				at := (int(ops[2])<<8 | int(ops[3])) % (len(lines[i]) + 1)
				lines[i] = lines[i][:at]
			}
		}
		text := strings.Join(lines, "\n") + "\n"
		rep, err := VerifyAudit([][]byte{auditK1}, []io.Reader{strings.NewReader(text)})
		if err != nil {
			t.Fatal(err)
		}
		// 空行沒有內容,不算改過
		kept := slices.DeleteFunc(strings.Split(text, "\n"), func(l string) bool { return l == "" })
		if changed := !slices.Equal(kept, orig); changed && len(rep.Problems) == 0 && rep.Records > 0 {
			t.Fatalf("改過卻沒有問題:%q", text)
		} else if !changed && len(rep.Problems) > 0 {
			t.Fatalf("沒改卻有問題:%q", brief(rep))
		}
	})
}
