package execution

import (
	"strings"
	"unicode/utf8"
)

func clipToolError(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	if limit < 2 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}

func toolError(prefix string, err error) string {
	if err == nil {
		return prefix
	}
	detail := clipToolError(err.Error(), 160)
	if detail == "" {
		return prefix
	}
	if prefix == "" {
		return detail
	}
	return prefix + ": " + detail
}
