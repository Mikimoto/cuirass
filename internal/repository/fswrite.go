package repository

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/Mikimoto/cuirass/internal/entity"
)

var errWriteFailed = errors.New("寫檔失敗")

// NewFSWriter 建 ToolCtx.Write 用的 writer:每個 dir 在這裡開成 os.Root 釘住,closeAll 關閉(agent Dispose 時)。
// dir 規則同 NewFSReader,錯誤訊息以 policy.writeDirs 開頭。
// 寫入是原子的:同資料夾建 .cuirass-tmp- 暫存檔,寫完 Rename 蓋過目標;失敗刪暫存檔,目標不動。
// 擋下回 "blocked path" 並寫 fs_block(Reason "write");ctx 帶的 WithValidity 回 ErrRevoked 時寫 fs_block(Reason "revoked")。
// 成功寫 fs_write。稽核都不記路徑;audit nil 不記。不是沙箱:工具自己用 os 寫檔擋不到。
func NewFSWriter(dirs []string, audit entity.AuditSink) (write entity.FSWriter, closeAll func() error, err error) {
	if audit == nil {
		audit = entity.NullAudit()
	}
	roots, closeAll, err := openRoots("policy.writeDirs", dirs)
	if err != nil {
		return nil, nil, err
	}
	dirs = append([]string(nil), dirs...)

	record := func(ctx context.Context, kind, reason string) {
		agent, tool, turn := entity.CallerFrom(ctx)
		safeWrite(audit, entity.AuditEvent{Kind: kind, Tool: tool, Agent: agent, Turn: turn, Reason: reason})
	}
	blocked := func(ctx context.Context) error {
		record(ctx, "fs_block", "write")
		return errBlockedPath
	}
	// live:這次寫入是否仍有效(未撤銷、turn 未中止、工具的 ctx 未取消)
	live := func(ctx context.Context) error {
		if err := entity.ValidityFrom(ctx); err != nil {
			if errors.Is(err, entity.ErrRevoked) {
				record(ctx, "fs_block", "revoked")
				return errWriteFailed
			}
			return err
		}
		return ctx.Err()
	}
	write = func(ctx context.Context, path, content string) error {
		if err := live(ctx); err != nil {
			return err
		}
		if len(content) > FSReadMaxBytes {
			return fmt.Errorf("檔案超過 %d bytes", FSReadMaxBytes)
		}
		if !utf8.ValidString(content) {
			return errors.New("內容不是合法的 UTF-8")
		}
		top, rel := pickRoot(dirs, roots, path)
		if top == nil {
			return blocked(ctx)
		}
		// 上層資料夾也釘住:暫存檔、改名、清理都對著同一個資料夾,途中被換掉也不會留下刪不到的暫存檔
		// 資料夾不存在(或釘住後才被刪掉)、writer 已關 → 寫檔失敗;其他分不出原因的錯誤當擋下
		openFailed := func(err error) error {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrClosed) {
				return errWriteFailed
			}
			return blocked(ctx)
		}
		// 先確認是資料夾再開;確認之後才被換成 FIFO 的,由 openDirRootIn 擋(回錯,不會卡住)
		parent := filepath.Dir(rel)
		if st, err := top.Stat(parent); err != nil {
			return openFailed(err)
		} else if !st.IsDir() {
			return blocked(ctx)
		}
		root, err := openDirRootIn(top, parent)
		if err != nil {
			return openFailed(err)
		}
		defer root.Close()
		rel = filepath.Base(rel)
		perm, overwrite := os.FileMode(0o644), false
		st, err := root.Lstat(rel)
		switch {
		case err == nil:
			if !st.Mode().IsRegular() {
				return blocked(ctx)
			}
			// 擁有者寫入位元不代表這個行程能寫(例如別人的 0644 檔放在可寫的資料夾,Rename 照樣蓋得掉):
			// 先用不截斷的方式開來寫試試,開不了就不蓋。root 無視權限,所以位元也照樣檢查
			probe, err := root.OpenFile(rel, probeFlags, 0)
			if errors.Is(err, fs.ErrPermission) {
				return errors.New("目標檔唯讀")
			}
			if err != nil {
				return blocked(ctx)
			}
			_ = probe.Close()
			if st.Mode().Perm()&0o200 == 0 {
				return errors.New("目標檔唯讀")
			}
			perm, overwrite = st.Mode().Perm(), true
		case errors.Is(err, fs.ErrNotExist):
		default:
			return blocked(ctx)
		}
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		tmp := ".cuirass-tmp-" + hex.EncodeToString(rnd[:])
		if !overwrite {
			perm = newFilePerm(root, tmp+"-m")
		}
		// 暫存檔一律 0600:改名前(含被取消、刪掉前)不讓別人讀到內容;改名前才改成最終權限
		f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return openFailed(err)
		}
		done := false
		defer func() {
			if !done {
				_ = f.Close()
				_ = root.Remove(tmp)
			}
		}()
		if _, err := f.WriteString(content); err != nil {
			return errWriteFailed
		}
		if err := f.Sync(); err != nil {
			return errWriteFailed
		}
		if err := live(ctx); err != nil {
			return err
		}
		if err := f.Chmod(perm); err != nil {
			return errWriteFailed
		}
		if err := f.Close(); err != nil {
			return errWriteFailed
		}
		// ponytail: 這次檢查之後到 Rename 完成之間才撤銷,這次寫入仍會完成(契約已寫明)
		if err := root.Rename(tmp, rel); err != nil {
			return errWriteFailed
		}
		done = true
		record(ctx, "fs_write", "")
		return nil
	}
	return write, closeAll, nil
}

// newFilePerm 回新檔該有的權限:0644 套用這個行程的 umask。
// 建一個空的探測檔問系統再刪掉,不用 syscall.Umask(會短暫改到整個行程的 umask)。
// 問不到就回最嚴格的 0600;建不了探測檔時,接著建暫存檔也會失敗,由那一步回錯。
func newFilePerm(root *os.Root, name string) os.FileMode {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0o600
	}
	defer func() { _ = root.Remove(name) }()
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err == nil {
		return st.Mode().Perm()
	}
	return 0o600
}
