package sandbox

import (
	"errors"
	"slices"
	"sync"

	"github.com/Mikimoto/cuirass/internal/entity"
)

// 登記表:cuirass.SandboxMain 傳入的工具。子 process 照名稱在這裡找到真正執行的 ToolDef。
var reg struct {
	mu     sync.Mutex
	called bool
	err    error // 第一個錯誤;New 時回
	tools  map[string]entity.ToolDef
}

// Register 記下工具集合。第二次呼叫、名稱重複都回錯,第一個錯誤留著給 Err。
func Register(tools []entity.ToolDef) error {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	var err error
	if reg.called {
		err = errors.New("SandboxMain 只能呼叫一次")
	} else {
		reg.called = true
		m := make(map[string]entity.ToolDef, len(tools))
		for _, t := range tools {
			if _, dup := m[t.Name]; dup {
				err = errors.New("SandboxMain 的工具名重複:" + t.Name)
				break
			}
			t.HostCalls, t.HTTPAuth = slices.Clone(t.HostCalls), slices.Clone(t.HTTPAuth)
			m[t.Name] = t
		}
		if err == nil {
			reg.tools = m
		}
	}
	if reg.err == nil {
		reg.err = err
	}
	return err
}

// Lookup 依名稱找登記的工具。
func Lookup(name string) (entity.ToolDef, bool) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	t, ok := reg.tools[name]
	return t, ok
}

// Registered 回報是否呼叫過 Register。
func Registered() bool {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return reg.called
}

// Err 回 Register 記下的第一個錯誤。
func Err() error {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return reg.err
}
