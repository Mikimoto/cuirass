package entity

import (
	"math"
	"regexp"
)

var tokenRun = regexp.MustCompile(`[A-Za-z0-9_\-+/=%.]{16,}`)

// EstimateTokens:依 fm serve 實測的粗估:URL / base64 類長串 1.5 字元/token;其餘 ASCII 字母與空白
// 4 字元/token;ASCII 數字與標點、非 ASCII(中文)各 1 token。寧可高估:低估會讓 fm 回 400。
func EstimateTokens(text string) int {
	n := 0
	rest := tokenRun.ReplaceAllStringFunc(text, func(run string) string {
		n += int(math.Ceil(float64(len(run)) / 1.5))
		return ""
	})
	words := 0
	for _, r := range rest {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == ' ' {
			words++
		} else {
			n++
		}
	}
	return n + int(math.Ceil(float64(words)/4))
}
