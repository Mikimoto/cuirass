//go:build linux || darwin

package cuirass

import "github.com/Mikimoto/cuirass/internal/repository/sandbox"

// childMain 永不返回:上鎖、跑工具、結束;任何一步失敗都以非 0 結束。
func childMain() { sandbox.ChildMain() }
