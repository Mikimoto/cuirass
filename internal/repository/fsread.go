package repository

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf8"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// FSReadMaxBytes 是 ToolCtx.FS 一次最多讀的大小(2 MiB);剛好放行,多 1 byte 回錯。
const FSReadMaxBytes = 2 << 20

var errBlockedPath = errors.New("blocked path")

// NewFSReader 建 ToolCtx.FS 用的唯讀 reader:每個 dir 在這裡 os.OpenRoot 釘住,closeAll 關閉(agent Dispose 時)。
// dir 必須是絕對路徑、Clean 過、不是根目錄、存在的資料夾;任一項不合法就關掉已開的並回錯(訊息含 dir,dir 是開發者設定)。
// 擋下(不在任何 dir、被 os.Root 擋、不是一般檔案)回 "blocked path" 並寫 fs_block 稽核(不記路徑);audit nil 不記。
// 不是沙箱:工具自己用 os 讀檔擋不到。
func NewFSReader(dirs []string, audit entity.AuditSink) (read entity.FSReader, closeAll func() error, err error) {
	if audit == nil {
		audit = entity.NullAudit()
	}
	roots, closeAll, err := openRoots("policy.readDirs", dirs)
	if err != nil {
		return nil, nil, err
	}
	dirs = append([]string(nil), dirs...)

	blocked := func(ctx context.Context) (string, error) {
		agent, tool := entity.CallerFrom(ctx)
		safeWrite(audit, entity.AuditEvent{Kind: "fs_block", Tool: tool, Agent: agent})
		return "", errBlockedPath
	}
	read = func(ctx context.Context, path string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		root, rel := pickRoot(dirs, roots, path)
		if root == nil {
			return blocked(ctx)
		}
		f, err := root.OpenFile(rel, openFlags, 0)
		if err != nil {
			// 不存在、已關閉(Dispose 之後)不是擋下;訊息不含路徑(由模型控制,可能帶機密)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrClosed) {
				return "", errors.New("讀檔失敗")
			}
			return blocked(ctx)
		}
		defer f.Close()
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			return blocked(ctx)
		}
		// 不信 Stat 的大小(/proc 類報 0、log 會長):多讀 1 byte 判斷是否超過
		b, err := io.ReadAll(io.LimitReader(f, FSReadMaxBytes+1))
		if err != nil {
			return "", errors.New("讀檔失敗")
		}
		if len(b) > FSReadMaxBytes {
			return "", fmt.Errorf("檔案超過 %d bytes", FSReadMaxBytes)
		}
		if !utf8.Valid(b) {
			return "", errors.New("檔案不是合法的 UTF-8")
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return string(b), nil
	}
	return read, closeAll, nil
}

// openRoots 檢查每個 dir(Clean 過的絕對路徑、不是根目錄、存在的資料夾)並 os.OpenRoot 釘住;
// 任一項不合法就關掉已開的並回錯,訊息以 field 開頭(dir 是開發者設定,可以放進訊息)。
func openRoots(field string, dirs []string) (roots []*os.Root, closeAll func() error, err error) {
	roots = make([]*os.Root, 0, len(dirs))
	closeAll = func() error {
		var errs []error
		for _, r := range roots {
			errs = append(errs, r.Close())
		}
		return errors.Join(errs...)
	}
	// js、plan9 的 os.Root 依名稱追蹤資料夾(Go 文件),改名或掉包會改變讀寫到的東西
	if (runtime.GOOS == "js" || runtime.GOOS == "plan9") && len(dirs) > 0 {
		return nil, nil, fmt.Errorf("%s:這個平台的 os.Root 依名稱追蹤資料夾,釘不住,不支援", field)
	}
	for _, d := range dirs {
		if !filepath.IsAbs(d) || filepath.Clean(d) != d || filepath.Dir(d) == d {
			_ = closeAll()
			return nil, nil, fmt.Errorf("%s:必須是 Clean 過的絕對路徑且不是根目錄:%q", field, d)
		}
		// 先確認是資料夾:os.OpenRoot 遇到沒有寫入端的 FIFO 會卡住。
		// ponytail: Stat 與 OpenRoot 之間被換成 FIFO 仍會卡住(OpenRoot 只能用名稱開);要改得等 Go 有用 handle 開 Root 的 API
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			_ = closeAll()
			return nil, nil, fmt.Errorf("%s:不是存在的資料夾:%q", field, d)
		}
		r, err := os.OpenRoot(d)
		if err != nil {
			_ = closeAll()
			return nil, nil, fmt.Errorf("%s:無法開啟資料夾:%w", field, err)
		}
		roots = append(roots, r)
	}
	return roots, closeAll, nil
}

// pickRoot 用字面比對挑出 path 所屬的資料夾;擋跳出(..、symlink)的是 os.Root。不解請求路徑的 symlink:對不上回 nil。
func pickRoot(dirs []string, roots []*os.Root, path string) (*os.Root, string) {
	for i, d := range dirs {
		if r, err := filepath.Rel(d, path); err == nil && r != "." && filepath.IsLocal(r) {
			return roots[i], r
		}
	}
	return nil, ""
}
