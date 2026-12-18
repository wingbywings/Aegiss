package runtimeapi

import (
	"crypto/sha256"

	"fmt"

	"strings"
	"unicode/utf8"
)

var appDimensions = []string{"feature", "code", "website", "experience", "privacy", "promotion"}

func appDigest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func boundedText(value string, max int) bool {
	return value != "" && len(value) <= max && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
