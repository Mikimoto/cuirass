//go:build test

package sandbox

// ResetForTest 清空登記表,連記下的錯誤與「已呼叫過」旗標一起清。
func ResetForTest() {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.called, reg.err, reg.tools = false, nil, nil
}
