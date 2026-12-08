package sandbox

import (
	"fmt"
	"strings"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// selfCheckPath 是子 process 自我檢查要讀的路徑:每台 macOS 都有、一般使用者沒上鎖時讀得到。
// profile 最後明確拒絕讀它(後面的規則優先),所以不管 ReadDirs 給了什麼,鎖住時一定讀不到。
const selfCheckPath = "/Users"

// sbpl 收集 profile 的規則與 -D 參數。路徑只用 (param "X") 引用,不拼進 profile 文字。
type sbpl struct{ rules, defs []string }

// params 把每個路徑登記成參數 <prefix><i>(R0、W0、X0…),回對應的 filter。
func (s *sbpl) params(prefix, kind string, paths ...string) []string {
	var f []string
	for i, p := range paths {
		f = append(f, s.param(fmt.Sprintf("%s%d", prefix, i), kind, p)...)
	}
	return f
}

// param 登記一個參數 name,回對應的 filter。
func (s *sbpl) param(name, kind, path string) []string {
	s.defs = append(s.defs, "-D", name+"="+path)
	return []string{fmt.Sprintf(`(%s (param "%s"))`, kind, name)}
}

// allow 加一條允許規則。沒有 filter 就不加:SBPL 裡不帶 filter 的 allow 是全部允許。
func (s *sbpl) allow(op string, filters ...string) {
	if len(filters) > 0 {
		s.rules = append(s.rules, "(allow "+op+" "+strings.Join(filters, " ")+")")
	}
}

// profile 組出 sandbox-exec 的 profile 與 -D 參數(契約 sandbox-fs-exec 的表)。plan 的路徑都已 EvalSymlinks。
func profile(p lockPlan) (string, []string) {
	s := &sbpl{rules: []string{"(version 1)", "(deny default)"}}
	self := s.param("SELF", "literal", p.Self)
	// 所有工具:Go runtime 要讀根目錄本身與 sysctl(-race 的 binary 少了 sysctl-read 會什麼都沒跑就 exit 0)。
	// 系統函式庫在 dyld shared cache 裡,動態連結的執行檔(-race、cgo)不用另外開檔案讀取權
	s.rules = append(s.rules, "(allow sysctl-read)")
	s.allow("file-read*", append([]string{`(literal "/")`}, self...)...)
	s.allow("process-exec", self...)
	if p.Effects == entity.EffectsFS || p.Effects == entity.EffectsExec {
		tmp := s.param("TMP", "subpath", p.Temp)
		w := append(s.params("W", "subpath", p.Write...), tmp...)
		s.allow("file-read*", append(s.params("R", "subpath", p.Read...), w...)...)
		s.allow("file-write*", w...)
		// 經過根目錄的系統符號連結(/tmp、/var、/etc → /private/...)要讀連結本身;
		// 少了這條,工具用 /var/folders/... 這種沒解析的路徑就打不開
		s.rules = append(s.rules, `(allow file-read-metadata (literal "/etc") (literal "/tmp") (literal "/var"))`)
	}
	if p.Effects == entity.EffectsExec {
		x := s.params("X", "literal", p.Exec...)
		s.allow("process-exec", x...)
		// os/exec 把沒接的 stdin、stdout、stderr 接到 /dev/null
		s.rules = append(s.rules, "(allow process-fork)", `(allow file-read* file-write-data (literal "/dev/null"))`)
		// 被執行的程式常用的系統路徑(函式庫與 framework 的資源、locale、/etc、時區);
		// /bin/sh 讀 /private/var/select/sh 決定要 exec 哪個 shell
		// Policy.Exec 的檔本身也要讀得到:shell 照 PATH 找程式要 stat,腳本要被直譯器讀
		s.allow("file-read*", append([]string{
			`(subpath "/usr/lib")`, `(subpath "/System/Library")`, `(subpath "/usr/share")`, `(subpath "/private/etc")`,
			`(subpath "/private/var/select")`, `(subpath "/private/var/db/timezone")`,
		}, x...)...)
	}
	if p.CovDir != "" { // 只有 test build 填
		cov := s.param("COV", "subpath", p.CovDir)
		s.allow("file-read*", cov...)
		s.allow("file-write*", cov...)
	}
	s.rules = append(s.rules, "(deny network*)", `(deny file-read* (literal "`+selfCheckPath+`"))`)
	return strings.Join(s.rules, "\n"), s.defs
}
