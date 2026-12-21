package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/modelprovider"
)

var (
	draftSecretPattern = regexp.MustCompile(`(?i)((?:api[_-]?key|authorization|bearer|token|secret|password)\s*[:=]\s*)\S+`)
	draftKeyPattern    = regexp.MustCompile(`(?i)\b(?:sk|rk|key)-[A-Za-z0-9_\-]{8,}\b`)
)

func aegissDraftError(w http.ResponseWriter, status int, code string, err error) {
	reason := draftFailureReason(err)
	if reason == "" {
		aegissError(w, status, code)
		return
	}
	aegissJSON(w, status, map[string]string{"code": code, "message": http.StatusText(status), "reason": reason})
}

func draftFailureReason(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Request timed out"
	case errors.Is(err, context.Canceled):
		return "Request canceled"
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "invalid memory agent response"):
		return "The model returned an invalid memory draft"
	case strings.Contains(text, "invalid research proposal"):
		return "The model returned an invalid research draft"
	case strings.Contains(text, "invalid memory audit response"):
		return "The model returned an invalid memory audit"
	}
	if status, detail := providerStatusDetail(text); status != 0 {
		if message := providerErrorMessage(detail); message != "" {
			return clipDraftReason("HTTP " + strconv.Itoa(status) + ": " + message)
		}
		_, message := modelprovider.TestFailure(err, "")
		if message != "" {
			return clipDraftReason(message)
		}
		return "HTTP " + strconv.Itoa(status)
	}
	_, message := modelprovider.TestFailure(err, "")
	if message == "" || message == "The model service returned an error" {
		return clipDraftReason(text)
	}
	return clipDraftReason(message)
}

func providerStatusDetail(text string) (int, string) {
	_, rest, ok := strings.Cut(text, "status ")
	if !ok {
		return 0, ""
	}
	number, detail, found := strings.Cut(rest, ":")
	code, err := strconv.Atoi(strings.TrimSpace(number))
	if !found || err != nil || code < 100 || code > 599 {
		return 0, ""
	}
	return code, strings.TrimSpace(detail)
}

func providerErrorMessage(detail string) string {
	start := strings.Index(detail, "{")
	if start < 0 {
		return sanitizeDraftReason(detail)
	}
	var payload any
	if json.Unmarshal([]byte(detail[start:]), &payload) != nil {
		return sanitizeDraftReason(detail)
	}
	if message := jsonErrorMessage(payload); message != "" {
		return sanitizeDraftReason(message)
	}
	return sanitizeDraftReason(detail)
}

func jsonErrorMessage(value any) string {
	switch item := value.(type) {
	case string:
		return strings.TrimSpace(item)
	case map[string]any:
		for _, key := range []string{"message", "error", "detail", "msg"} {
			if nested, ok := item[key]; ok {
				if message := jsonErrorMessage(nested); message != "" {
					return message
				}
			}
		}
	}
	return ""
}

func sanitizeDraftReason(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	text = draftSecretPattern.ReplaceAllString(text, "${1}***")
	text = draftKeyPattern.ReplaceAllString(text, "***")
	return strings.TrimSpace(text)
}

func clipDraftReason(text string) string {
	text = sanitizeDraftReason(text)
	if utf8.RuneCountInString(text) <= 240 {
		return text
	}
	runes := []rune(text)
	return string(runes[:240]) + "…"
}
