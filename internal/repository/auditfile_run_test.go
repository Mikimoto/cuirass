//go:build test && unix

package repository

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// run、seq、turn 寫在 kind 之後;零值不寫。
func TestAuditFileRunFields(t *testing.T) {
	dir := t.TempDir()
	a := NewFileAudit(dir, nil)
	a.Write(entity.AuditEvent{Kind: "k", Run: "9f2c41d07be8a635", Seq: 12, Turn: 3, Agent: "g"})
	a.Write(entity.AuditEvent{Kind: "k", Run: "9f2c41d07be8a635", Seq: 13})
	ls := logLines(t, dir)
	for i, want := range []string{
		`"kind":"k","run":"9f2c41d07be8a635","seq":12,"turn":3,"agent":"g"\}$`,
		`"kind":"k","run":"9f2c41d07be8a635","seq":13\}$`,
	} {
		if !regexp.MustCompile(want).MatchString(ls[i]) {
			t.Errorf("%s", ls[i])
		}
	}
}

// 識別名稱含 authorization 要留得住(查得到是哪個工具);長得像金鑰的照樣遮,其他欄位照樣整行遮。
func TestAuditFileKeepsNames(t *testing.T) {
	dir := t.TempDir()
	a := NewFileAudit(dir, nil)
	key := "ghp_" + strings.Repeat("a1B2", 9)
	a.Write(entity.AuditEvent{Kind: "tool", Tool: "check_authorization", Agent: "authorization-agent", Name: "authorization", Reason: "authorization hunter2", Host: "h"})
	a.Write(entity.AuditEvent{Kind: "tool", Tool: key, Agent: key, Name: key})
	// 直接寫 sink 的人可能把別的東西放進名稱欄位:不像名稱的值照樣整行遮
	leak := "authorization Basic dXNlcjpwYXNz"
	a.Write(entity.AuditEvent{Kind: leak, Run: leak, Tool: leak, Agent: leak, Name: leak})
	ls := logLines(t, dir)
	if strings.Contains(ls[2], "dXNlcjpwYXNz") {
		t.Error(ls[2])
	}
	for _, want := range []string{`"tool":"check_authorization"`, `"agent":"authorization-agent"`, `"name":"authorization"`, `"reason":"[REDACTED:auth-line]"`} {
		if !strings.Contains(ls[0], want) {
			t.Errorf("缺 %s:%s", want, ls[0])
		}
	}
	if strings.Contains(ls[1], key) {
		t.Error(ls[1])
	}
}

// 核准者寫在 by。直接寫 sink 的人放了別的東西,寫入端照樣遮、壓單行。
func TestAuditFileWritesBy(t *testing.T) {
	dir := t.TempDir()
	a := NewFileAudit(dir, nil)
	for _, by := range []string{"王小明", `CORP\alice`, "", "a\nb", "alice@example.com"} {
		a.Write(entity.AuditEvent{Kind: "consent_granted", Agent: "g", By: by})
	}
	for i, want := range []string{`,"by":"王小明"}`, `,"by":"CORP\\alice"}`, ``, `,"by":"a b"}`, `,"by":"[REDACTED:email]"}`} {
		if l := logLines(t, dir)[i]; !strings.HasSuffix(l, `"agent":"g"`+strings.TrimSuffix(want, "}")+"}") {
			t.Errorf("%s", l)
		}
	}
}
