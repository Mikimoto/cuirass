package entity

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
)

// 簽章的稽核檔(契約 audit-log):每行是 {…,"mac":"<128 個十六進位字元>"},mac 簽的是 ,"mac":" 之前的原始位元組。
// 每行帶 chain(每個 sink 一個)與 n(從 1 遞增),都在簽章範圍內;沒有金鑰造不出任何一行,刪掉的會跳號。

const (
	// AuditKeyMin 是稽核簽章金鑰的最短長度(bytes)。
	AuditKeyMin = 32
	// AuditLineMax 是一行的上限(bytes,不含換行);寫入端與驗證端用同一個值。
	AuditLineMax = 1 << 20

	auditPrefix      = "cuirass-audit\x00" // 只進 HMAC 輸入,隔開用途
	auditMACOpen     = `,"mac":"`
	auditMACClose    = `"}`
	auditSuffixLen   = len(auditMACOpen) + 2*sha512.Size + len(auditMACClose)
	auditMaxProblems = 1000
)

// AuditAfterNew、AuditAfterUnknown 是 after 欄位的兩個特殊值:檔案是空的;檔尾找不到簽章正確的紀錄。
const (
	AuditAfterNew     = "new"
	AuditAfterUnknown = "unknown"
)

// AuditReport 是 VerifyAudit 的結果。Problems 是空的而且 Records 大於 0,才算沒看到刪改。
type AuditReport struct {
	Records   int            // 簽章正確的行數
	Chains    []AuditChain   // 照第一次出現的順序
	Problems  []AuditProblem // 最多 1000 筆
	Truncated bool           // 問題超過 1000 筆,後面的沒列
}

// AuditChain 是一個 sink 寫的紀錄。定期存到別台機器比對:Last 變小或整個不見,就是被刪。
type AuditChain struct {
	ID     string
	Key    int    // 用 keys 的第幾把驗過,從 0 開始
	Last   uint64 // 看到的最大編號
	Closed bool   // 最後一筆是 Close 寫的
}

// AuditProblem 是一個問題。Kind 是下面其中一個;每一種都可能有無辜的原因(契約 audit-log),由人判斷:
//
//   - "bad-line":Line 到 LastLine 的簽章不符、格式不對或沒有簽章,內容不可信
//   - "missing":Chain 的編號 From 到 To 不見了
//   - "out-of-order":Chain 的編號 From 重複或倒退
//   - "no-predecessor":Chain 開始前的那個 chain 不在前面的內容裡
//   - "unknown-predecessor":Chain 開始時,檔尾找不到簽章正確的紀錄
//   - "open-end":Chain 的最後一筆不是 Close 寫的
type AuditProblem struct {
	Kind           string
	File           int // files 的第幾個,從 0 開始
	Line, LastLine int // 行號,從 1 開始
	Chain          string
	From, To       uint64
}

func auditMAC(key, body []byte) []byte {
	h := hmac.New(sha512.New, key)
	h.Write([]byte(auditPrefix))
	h.Write(body)
	return h.Sum(nil)
}

// SealAuditLine 把 JSON 物件 obj(非空、以 } 結尾)簽章,回不含換行的一行。
func SealAuditLine(key, obj []byte) []byte {
	body := obj[:len(obj)-1]
	out := make([]byte, 0, len(body)+auditSuffixLen)
	out = append(out, body...)
	out = append(out, auditMACOpen...)
	out = hex.AppendEncode(out, auditMAC(key, body))
	return append(out, auditMACClose...)
}

// auditSeal 是一行裡 sink 填的欄位。
type auditSeal struct {
	Chain string `json:"chain"`
	N     uint64 `json:"n"`
	After string `json:"after"`
	End   bool   `json:"end"`
	key   int
}

var (
	auditChainID = regexp.MustCompile(`^[0-9a-f]{16}$`)
	auditRef     = regexp.MustCompile(`^([0-9a-f]{16}):([1-9][0-9]*)$`)
)

// parseAuditRef 解析 chain:n。
func parseAuditRef(s string) (chain string, n uint64, ok bool) {
	m := auditRef.FindStringSubmatch(s)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseUint(m[2], 10, 64)
	return m[1], n, err == nil
}

// openAuditLine 驗一行(不含換行)。先驗簽章再解析;任何不對都回 false。
func openAuditLine(keys [][]byte, line []byte) (auditSeal, bool) {
	cut := len(line) - auditSuffixLen
	if cut < 1 || len(line) > AuditLineMax {
		return auditSeal{}, false
	}
	body, tail := line[:cut], line[cut:]
	if !bytes.HasPrefix(tail, []byte(auditMACOpen)) || !bytes.HasSuffix(tail, []byte(auditMACClose)) {
		return auditSeal{}, false
	}
	text := tail[len(auditMACOpen) : len(tail)-len(auditMACClose)]
	for i, key := range keys {
		// 比十六進位文字,不解碼:大寫寫法也算被改過
		if !hmac.Equal(text, hex.AppendEncode(nil, auditMAC(key, body))) {
			continue
		}
		s := auditSeal{}
		if json.Unmarshal(line, &s) != nil || !auditChainID.MatchString(s.Chain) || s.N == 0 {
			return auditSeal{}, false
		}
		if _, _, ref := parseAuditRef(s.After); s.N == 1 && !ref && s.After != AuditAfterNew && s.After != AuditAfterUnknown {
			return auditSeal{}, false
		}
		s.key = i
		return s, true
	}
	return auditSeal{}, false
}

// LastAuditRef 從檔尾 tail 找最後一筆簽章正確的紀錄,回 chain:n;沒有就回 AuditAfterUnknown。
func LastAuditRef(key, tail []byte) string {
	for len(tail) > 0 {
		i := bytes.LastIndexByte(tail, '\n')
		if s, ok := openAuditLine([][]byte{key}, tail[i+1:]); ok {
			return fmt.Sprintf("%s:%d", s.Chain, s.N)
		}
		tail = tail[:max(i, 0)]
	}
	return AuditAfterUnknown
}

// auditLink 是一筆 after:寫這行的 sink 開檔時,chain 已經寫到 n。
type auditLink struct {
	chain      string
	n          uint64
	file, line int
}

type auditVerifier struct {
	keys  [][]byte
	rep   AuditReport
	index map[string]int // chain → rep.Chains 的位置
	last  []AuditProblem // 與 rep.Chains 對齊:最後一筆的位置,給 open-end 用
	links []auditLink
}

// VerifyAudit 依序檢查 files(舊的在前)。只在輸入不對或讀檔失敗時回錯;內容的問題都在 AuditReport.Problems。
func VerifyAudit(keys [][]byte, files []io.Reader) (AuditReport, error) {
	if len(keys) == 0 {
		return AuditReport{}, errors.New("VerifyAudit 至少要一把金鑰")
	}
	for i, k := range keys {
		if len(k) < AuditKeyMin {
			return AuditReport{}, fmt.Errorf("第 %d 把稽核金鑰短於 %d bytes", i+1, AuditKeyMin)
		}
	}
	if len(files) == 0 {
		return AuditReport{}, errors.New("VerifyAudit 至少要一個檔案")
	}
	v := &auditVerifier{keys: keys, index: map[string]int{}}
	for i, f := range files {
		if f == nil {
			return AuditReport{}, fmt.Errorf("第 %d 個稽核檔是 nil", i+1)
		}
		if err := v.file(i, f); err != nil {
			return AuditReport{}, fmt.Errorf("第 %d 個稽核檔讀取失敗:%w", i+1, err)
		}
	}
	// after 指到的編號留到最後才比:別的 sink 可能還在寫那個 chain,中間少的由跳號報
	for _, l := range v.links {
		if c := v.rep.Chains[v.index[l.chain]]; l.n > c.Last {
			v.add(AuditProblem{Kind: "missing", File: l.file, Line: l.line, LastLine: l.line, Chain: l.chain, From: c.Last + 1, To: l.n})
		}
	}
	for i, c := range v.rep.Chains {
		if !c.Closed {
			v.add(v.last[i])
		}
	}
	return v.rep, nil
}

func (v *auditVerifier) add(p AuditProblem) {
	if len(v.rep.Problems) >= auditMaxProblems {
		v.rep.Truncated = true
		return
	}
	v.rep.Problems = append(v.rep.Problems, p)
}

func (v *auditVerifier) bad(file, line int) {
	if n := len(v.rep.Problems); n > 0 {
		if p := &v.rep.Problems[n-1]; p.Kind == "bad-line" && p.File == file && p.LastLine == line-1 {
			p.LastLine = line
			return
		}
	}
	v.add(AuditProblem{Kind: "bad-line", File: file, Line: line, LastLine: line})
}

func (v *auditVerifier) file(file int, f io.Reader) error {
	r := bufio.NewReaderSize(f, AuditLineMax+1) // 放得下最長的一行加換行
	for no := 1; ; no++ {
		line, err := r.ReadSlice('\n')
		tooLong := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull { // 丟掉過長的行,不累積
			_, err = r.ReadSlice('\n')
		}
		if err != nil && err != io.EOF {
			return err
		}
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if tooLong {
			v.bad(file, no)
		} else {
			v.line(file, no, bytes.TrimSuffix(line, []byte("\n")))
		}
		if err == io.EOF {
			return nil
		}
	}
}

func (v *auditVerifier) line(file, no int, line []byte) {
	if len(line) == 0 { // 沒有內容:寫入端接在半行後面時可能多補一個
		return
	}
	s, ok := openAuditLine(v.keys, line)
	i, seen := v.index[s.Chain]
	if !ok || seen && v.rep.Chains[i].Key != s.key {
		v.bad(file, no)
		return
	}
	v.rep.Records++
	at := AuditProblem{File: file, Line: no, LastLine: no, Chain: s.Chain, From: s.N, To: s.N}
	if s.N == 1 && !seen {
		if chain, n, ref := parseAuditRef(s.After); s.After == AuditAfterUnknown {
			p := at
			p.Kind = "unknown-predecessor"
			v.add(p)
		} else if _, known := v.index[chain]; ref && known {
			v.links = append(v.links, auditLink{chain, n, file, no})
		} else if ref {
			p := at
			p.Kind = "no-predecessor"
			v.add(p)
		}
	}
	if !seen {
		i = len(v.rep.Chains)
		v.index[s.Chain] = i
		v.rep.Chains = append(v.rep.Chains, AuditChain{ID: s.Chain, Key: s.key})
		v.last = append(v.last, AuditProblem{})
	}
	c := &v.rep.Chains[i]
	if s.N <= c.Last {
		at.Kind = "out-of-order"
		v.add(at)
		return
	}
	if s.N > c.Last+1 {
		p := at
		p.Kind, p.From, p.To = "missing", c.Last+1, s.N-1
		v.add(p)
	}
	c.Last, c.Closed = s.N, s.End
	at.Kind = "open-end"
	v.last[i] = at
}
