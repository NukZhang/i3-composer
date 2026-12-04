package bff

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

func normalizeBacklogOpinion(value *string) (string, error) {
	// 旧客户端没有意见字段。有字段的工作台请求必须留下可阅读的意见。
	if value == nil {
		return "", nil
	}
	text := strings.TrimSpace(*value)
	if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 1000 ||
		strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
		}) {
		return "", fmt.Errorf("%w：请输入 1 至 1000 字的操作意见", errBadRequest)
	}
	return text, nil
}
