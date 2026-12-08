package sandbox

import "errors"

// lockAndExec:macOS 由 sandbox-exec 從第一個指令就鎖住,沒有第一段。
func lockAndExec(lockPlan) error { return errors.New("macOS 沒有第一段") }

// lockStage2:macOS 沒有 /proc,被執行的程式重開不了這個 process 的 fd,不用另外處理。
func lockStage2() error { return nil }
