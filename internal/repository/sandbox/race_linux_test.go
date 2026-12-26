//go:build test && cuirass_internal_test && race

package sandbox

// -race 下工具自己就會用到約 870 與 1900 MiB(實測)。
func init() { execLoopMB = map[string]int{"execloop": 1400, "loadexec": 3000} }
