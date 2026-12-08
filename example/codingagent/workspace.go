package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxPathLen  = 200
	maxFileSize = 8 << 10 // 單檔上限 8 KiB
)

// demoFiles 是放進暫存工作區的範例檔;add.go 有個 bug。
var demoFiles = map[string]string{
	"main.go": "package main\n\nfunc main() {\n\tprintln(Add(1, 2))\n}\n",
	"add.go":  "package main\n\n// Add 回傳兩數之和。\nfunc Add(a, b int) int {\n\treturn a - b // BUG: 應該是加法\n}\n",
}

// SeedWorkspace 把範例檔寫進 dir(工作區,也就是 Policy.WriteDirs[0])。
func SeedWorkspace(dir string) error {
	for name, c := range demoFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(c), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// validPath:模型給的路徑只能是工作區內的相對路徑。filepath.IsLocal 擋掉空字串、絕對路徑、
// 跳出工作區的 ..(只看字面,不解析符號連結;工作區內的連結指到外面時,由沙箱擋住)。
func validPath(p string) error {
	if len(p) > maxPathLen || !filepath.IsLocal(p) {
		return fmt.Errorf("路徑只能是工作區內的相對路徑(1 到 %d 字):%q", maxPathLen, p)
	}
	return nil
}

// workspaceDir 是工作區:沙箱只讓 fs 工具寫 Policy.WriteDirs,這個 agent 只給一個。
func workspaceDir(writeDirs []string) (string, error) {
	if len(writeDirs) == 0 {
		return "", errors.New("沒有工作區")
	}
	return writeDirs[0], nil
}

// listFiles 回工作區內所有一般檔的相對路徑(排序過)。
func listFiles(dir string) ([]string, error) {
	var names []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(dir, p) // p 在 dir 底下,不會失敗
			names = append(names, rel)
		}
		return nil
	})
	sort.Strings(names)
	return names, err
}

// search 逐行找子字串,回 "path:行號: 內容"。
func search(dir, query string) ([]string, error) {
	names, err := listFiles(dir)
	if err != nil {
		return nil, err
	}
	var hits []string
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, query) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", name, i+1, line))
			}
		}
	}
	return hits, nil
}
