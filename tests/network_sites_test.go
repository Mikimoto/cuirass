//go:build test

package cuirass_test

import (
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// framework 內對外連線只在 internal/repository/http.go、internal/repository/sse.go 與 internal/repository/providers/**。
// 用 go/types 型別檢查,所以別名 import、點 import、「沒 import 但透過欄位(或內嵌)呼叫 .Do(...)」、方法值都抓得到。

const modulePath = "github.com/Mikimoto/cuirass"

// repoRoot:本目錄(tests/)到 repo 根目錄。掃原始碼的測試先 t.Chdir 到這裡,路徑照舊以根目錄為準。
const repoRoot = ".."

func allowedNet(rel string) bool {
	return rel == "internal/repository/http.go" || rel == "internal/repository/sse.go" || strings.HasPrefix(rel, "internal/repository/providers/")
}

// allowedUnsafe:可以 import unsafe 的檔(Linux 的 landlock、seccomp,macOS 的 proc_info 系統呼叫)。其他禁用套件照樣檢查。
func allowedUnsafe(rel string) bool {
	return rel == "internal/repository/sandbox/sys_linux.go" || rel == "internal/repository/sandbox/sys_darwin.go"
}

// bannedPkg:能開連線的套件。net/url、net/netip 這類純解析的不算。
// reflect、unsafe 也算:用它們可以繞過型別檢查呼叫連線方法(reflect.ValueOf(c).MethodByName("Do"))。框架目前沒有非測試檔用到。
func bannedPkg(p string) bool {
	return p == "net" || p == "crypto/tls" || p == "net/smtp" || p == "net/http" ||
		strings.HasPrefix(p, "net/http/") || p == "net/rpc" || strings.HasPrefix(p, "net/rpc/") ||
		p == "golang.org/x/net" || strings.HasPrefix(p, "golang.org/x/net/") || p == "reflect" || p == "unsafe"
}

// bannedType:型別(去掉指標與別名)是否定義在連線套件,例如 *http.Client、http.RoundTripper。
func bannedType(t types.Type) bool {
	for {
		t = types.Unalias(t)
		p, ok := t.(*types.Pointer)
		if !ok {
			break
		}
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() != nil && bannedPkg(n.Obj().Pkg().Path())
}

// fileViolations 回一個檔案裡的連線點。info 為 nil = 只看 import(沒進這次建置的檔案)。
func fileViolations(fset *token.FileSet, rel string, f *ast.File, info *types.Info) []string {
	banned := func(p string) bool { return bannedPkg(p) && !(p == "unsafe" && allowedUnsafe(rel)) }
	var out []string
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if banned(p) {
			out = append(out, fset.Position(im.Pos()).String()+": import "+p)
		}
	}
	if info == nil {
		return out
	}
	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj := info.Uses[id]
		if obj == nil || obj.Pkg() == nil || !banned(obj.Pkg().Path()) {
			return true
		}
		out = append(out, fset.Position(id.Pos()).String()+": "+obj.String())
		return true
	})
	in := func(n ast.Node) bool { return n.Pos() >= f.Pos() && n.Pos() < f.End() }
	// 泛型推導:型別參數是連線套件的型別(例如 get(c *http.Client) 經 interface{ Get(string) } 約束呼叫)。
	for id, inst := range info.Instances {
		if !in(id) {
			continue
		}
		for t := range inst.TypeArgs.Types() {
			if bannedType(t) {
				out = append(out, fset.Position(id.Pos()).String()+": 泛型實例化 "+t.String())
			}
		}
	}
	// 任何值的型別是連線套件的型別(例如沒 import 卻取出 d.HTTP 這個 *http.Client):值一出現就算,
	// 之後經泛型、interface、反射怎麼呼叫都抓得到。
	for e, tv := range info.Types {
		if in(e) && tv.IsValue() && bannedType(tv.Type) {
			out = append(out, fset.Position(e.Pos()).String()+": 值的型別是 "+tv.Type.String())
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// typeCheck 型別檢查一個套件,回所有型別錯誤(出錯後照樣檢查下去,其他檔的 Info 仍可用)。
func typeCheck(imp types.Importer, fset *token.FileSet, importPath string, files []*ast.File) (*types.Info, []types.Error) {
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}, Instances: map[*ast.Ident]types.Instance{}}
	var errs []types.Error
	conf := types.Config{Importer: imp, Error: func(err error) { errs = append(errs, err.(types.Error)) }}
	_, _ = conf.Check(importPath, fset, files, info)
	return info, errs
}

// checkFiles 型別檢查一個套件;型別錯誤就失敗(否則 Uses 是空的,掃描會默默通過)。
func checkFiles(t *testing.T, imp types.Importer, fset *token.FileSet, importPath string, files []*ast.File) *types.Info {
	t.Helper()
	info, errs := typeCheck(imp, fset, importPath, files)
	if len(errs) > 0 {
		t.Fatalf("型別檢查 %s 失敗:%v", importPath, errs[0])
	}
	return info
}

// importOnlyFallback:只在別的 GOOS 編、用本機標準函式庫型別檢查會失敗(例如用到那個 GOOS 才有的 syscall 常數)的檔 → 那個 GOOS。
// 只有在那個 GOOS 的 context 型別檢查失敗、而且錯誤都出在清單裡的檔時,這些檔才退回只檢查 import 清單;
// 其他檔照常型別檢查。清單寫死:新加的檔不會默默被放過。
var importOnlyFallback = map[string]string{
	"internal/repository/sandbox/lock_darwin.go":    "darwin",
	"internal/repository/sandbox/profile_darwin.go": "darwin",
	"internal/repository/sandbox/stage1_darwin.go":  "darwin",
	"internal/repository/sandbox/stage1_linux.go":   "linux",
	"internal/repository/sandbox/sys_linux.go":      "linux",
	"internal/repository/sandbox/sys_darwin.go":     "darwin",
}

// 兩個測試共用一個 importer:標準函式庫只從原始碼型別檢查一次。
var (
	sharedFset = token.NewFileSet()
	sharedImp  = importer.ForCompiler(sharedFset, "source", nil)
)

func newImporter() (*token.FileSet, types.Importer) { return sharedFset, sharedImp }

func TestNetworkSitesRules(t *testing.T) {
	src := map[string]string{
		"a.go": `package p
import h "net/http"
type S struct{ C *h.Client; T h.RoundTripper }
type Em struct{ *h.Client }
func A(s S) { s.C.Get("u") }`,
		// 沒 import:透過欄位、內嵌、方法值呼叫
		"field.go":     `package p; func B(s S) { s.C.Do(nil) }`,
		"embed.go":     `package p; func B2(e Em) { e.Get("u") }`,
		"methodval.go": `package p; func C(s S) { f := s.T.RoundTrip; _ = f }`,
		"dial.go": `package p
import ("net"; "crypto/tls")
func D() { net.Dial("tcp", "x"); tls.Dial("tcp", "x", nil) }`,
		"dot.go": `package p
import . "net/http"
func E() { Get("u") }`,
		// 注入的白名單 client:不算
		"inject.go": `package p
import "github.com/Mikimoto/cuirass/internal/entity"
func F(tc entity.ToolCtx) { tc.HTTP(nil, "u", entity.HTTPOptions{}) }`,
		// 只往下傳 RoundTripper 也算(usecase 不得 import net/http)
		"pass.go": `package p
import "net/http"
type G struct{ T http.RoundTripper }
func NewG(t http.RoundTripper) *http.Client { return &http.Client{Transport: t} }`,
		// 沒 import:泛型推導經 interface 約束呼叫 Get(呼叫到的 Get 是約束的方法,不是 net/http 的)
		"generic.go": `package p
func get[R any, C interface{ Get(string) (R, error) }](c C, u string) (R, error) { return c.Get(u) }
func GenCall(s S) { _, _ = get(s.C, "u") }`,
		// 反射
		"reflect.go": `package p
import "reflect"
func R(s S) { reflect.ValueOf(s.C).MethodByName("Get").Call(nil) }`,
		// golang.org/x/net(go.mod 沒有,只看 import;不進型別檢查)
		"passcall.go": `package p
import "net/http"
func H(t http.RoundTripper, r *http.Request) { t.RoundTrip(r) }`,
	}
	fset, imp := newImporter()
	var files []*ast.File
	byName := map[string]*ast.File{}
	for _, name := range slices.Sorted(maps.Keys(src)) {
		f, err := parser.ParseFile(fset, name, src[name], 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		byName[name] = f
	}
	info := checkFiles(t, imp, fset, modulePath+"/zz_rules", files)

	hit := func(name, rel string) bool { return len(fileViolations(fset, rel, byName[name], info)) > 0 }
	for _, name := range []string{"a.go", "field.go", "embed.go", "methodval.go", "dial.go", "dot.go", "pass.go", "passcall.go", "generic.go", "reflect.go"} {
		if !hit(name, "usecase/x.go") {
			t.Errorf("%s 在一般檔案應該被抓到", name)
		}
	}
	if v := fileViolations(fset, "usecase/x.go", byName["inject.go"], info); len(v) != 0 {
		t.Errorf("注入的白名單 client 不該算:%v", v)
	}
	// 被抓到的是那個呼叫,不只是 import
	if v := fileViolations(fset, "usecase/x.go", byName["field.go"], info); !slices.ContainsFunc(v, func(s string) bool { return strings.Contains(s, "Do") }) {
		t.Errorf("field.go:%v", v)
	}
	// unsafe:只有 sys_linux.go、sys_darwin.go 例外,reflect 不例外
	uf, err := parser.ParseFile(fset, "u.go", `package p; import ("reflect"; "unsafe"); var _ = unsafe.Sizeof(0); var _ = reflect.TypeOf(0)`, 0)
	if err != nil {
		t.Fatal(err)
	}
	uinfo := checkFiles(t, imp, fset, modulePath+"/zz_unsafe", []*ast.File{uf})
	if v := fileViolations(fset, "usecase/x.go", uf, uinfo); !slices.ContainsFunc(v, func(s string) bool { return strings.Contains(s, "unsafe") }) {
		t.Errorf("一般檔案的 unsafe 要被抓到:%v", v)
	}
	for _, info := range []*types.Info{uinfo, nil} {
		v := fileViolations(fset, "internal/repository/sandbox/sys_linux.go", uf, info)
		if slices.ContainsFunc(v, func(s string) bool { return strings.Contains(s, "unsafe") }) || !slices.ContainsFunc(v, func(s string) bool { return strings.Contains(s, "reflect") }) {
			t.Errorf("sys_linux.go 只放行 unsafe(info nil = %v):%v", info == nil, v)
		}
	}
	if allowedUnsafe("internal/repository/sandbox/lock_linux.go") || allowedUnsafe("internal/repository/sandbox/lock_darwin.go") || allowedNet("internal/repository/sandbox/sys_linux.go") {
		t.Error("unsafe 例外只給 sys_linux.go、sys_darwin.go,也不放行網路")
	}

	// golang.org/x/net 的 import(只做語法檢查:go.mod 沒有這個依賴)
	xf, err := parser.ParseFile(fset, "xnet.go", `package p; import _ "golang.org/x/net/proxy"`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fileViolations(fset, "usecase/x.go", xf, nil)) == 0 {
		t.Error("golang.org/x/net 的 import 應該被抓到")
	}
}

func TestNetworkSites(t *testing.T) {
	t.Chdir(repoRoot)
	fset, imp := newImporter()
	dirs := map[string][]string{} // rel dir → 非測試 .go 檔
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			dir := filepath.ToSlash(filepath.Dir(p))
			dirs[dir] = append(dirs[dir], filepath.ToSlash(p))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 每種建置設定各型別檢查一次:本機、windows,再加 linux/darwin 中本機以外的那一個。build tag 排除的檔
	// (例如 auditfile_other.go、stage1_linux.go)也要過型別檢查;都沒選到的檔直接失敗,新加的 tag 檔不會默默只剩 import 檢查。
	// 別的 GOOS 的檔用本機的標準函式庫型別檢查;因此失敗的只有 importOnlyFallback 列的檔能退回只檢查 import。
	// 所有設定都帶 test 與 cuirass_internal_test tag,否則 testing.go 這類只在測試建置才編的檔都選不到。
	cur := build.Default
	cur.BuildTags = append(slices.Clone(cur.BuildTags), "test", "cuirass_internal_test")
	contexts := []*build.Context{&cur}
	var goos []string
	for _, g := range []string{"windows", "linux", "darwin"} {
		if g != cur.GOOS {
			c := cur
			c.GOOS = g
			contexts = append(contexts, &c)
			goos = append(goos, g)
		}
	}
	for rel := range importOnlyFallback {
		if !slices.Contains(dirs[path.Dir(rel)], rel) {
			t.Errorf("importOnlyFallback 的 %s 不存在,從清單拿掉", rel)
		}
	}

	var hits, bad []string
	nfiles := 0
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		parsed := map[string]*ast.File{}
		for _, rel := range dirs[dir] {
			f, err := parser.ParseFile(fset, rel, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			parsed[rel] = f
		}
		importPath := modulePath
		if dir != "." {
			importPath += "/" + dir
		}
		found := map[string]map[string]bool{} // rel → 違規(兩種設定的聯集)
		for _, ctx := range contexts {
			var rels []string
			var files []*ast.File
			for _, rel := range dirs[dir] {
				ok, err := ctx.MatchFile(dir, path.Base(rel))
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					rels = append(rels, rel)
					files = append(files, parsed[rel])
				}
			}
			if len(files) == 0 {
				continue
			}
			info, errs := typeCheck(imp, fset, importPath+" ("+ctx.GOOS+")", files)
			importOnly := map[string]bool{}
			for _, e := range errs {
				rel := filepath.ToSlash(e.Fset.Position(e.Pos).Filename)
				if ctx == &cur || importOnlyFallback[rel] != ctx.GOOS {
					t.Fatalf("型別檢查 %s (%s) 失敗:%v", importPath, ctx.GOOS, e)
				}
				importOnly[rel] = true
			}
			for _, rel := range rels {
				if found[rel] == nil {
					found[rel] = map[string]bool{}
				}
				fi := info
				if importOnly[rel] {
					fi = nil
				}
				for _, v := range fileViolations(fset, rel, parsed[rel], fi) {
					found[rel][v] = true
				}
			}
		}
		for _, rel := range dirs[dir] {
			nfiles++
			vs, checked := found[rel]
			if !checked {
				t.Errorf("%s 在 %s/%v 都沒進建置,沒做型別檢查", rel, cur.GOOS, goos)
				continue
			}
			if len(vs) == 0 {
				continue
			}
			hits = append(hits, rel)
			if !allowedNet(rel) {
				bad = append(bad, slices.Sorted(maps.Keys(vs))...)
			}
		}
	}
	if len(bad) != 0 {
		t.Errorf("允許範圍外有對外連線:\n%s", strings.Join(bad, "\n"))
	}
	// 掃描本身有效:已知的連線點要掃得到
	for _, want := range []string{"internal/repository/http.go", "internal/repository/sse.go", "internal/repository/providers/openai/openai.go", "internal/repository/providers/providers.go"} {
		if !slices.Contains(hits, want) {
			t.Errorf("掃描沒抓到已知連線點 %s(hits=%v)", want, hits)
		}
	}
	if !slices.Contains(dirs["internal/usecase"], "internal/usecase/agent.go") || nfiles < 30 {
		t.Errorf("掃描範圍不對:%d 個檔,usecase=%v", nfiles, dirs["internal/usecase"])
	}
}
