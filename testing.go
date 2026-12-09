//go:build cuirass_internal_test

package cuirass

import "github.com/Mikimoto/cuirass/internal/usecase"

// 給 tests/internal/root 的外部測試用的未匯出成員。只在專案自己的 cuirass_internal_test tag 下存在,不算公開 API
// (tests/api_test.go、nodatataps_test.go 用不帶 tag 的建置檢查根套件)。
// 不用通用的 test tag:下游專案常用 -tags test 跑自己的測試,這些不經送出管線的旁路不能跟著匯出(審查 M-k)。

// ToInternal 是 toInternal。
func (o AgentOptions) ToInternal() usecase.AgentOptions { return o.toInternal() }

// WrapProvider 把 internal provider 包成 *Provider(e2e 對照要包斷流 provider)。
func WrapProvider(p usecase.LLMProvider) *Provider { return &Provider{p} }
