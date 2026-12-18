// Package memory defines versioned observations and bounded recall helpers.
package memory

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid memory")

var stableKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,95}$`)

type Content struct {
	Title      string     `json:"title"`
	Text       string     `json:"text"`
	Class      string     `json:"classification"`
	Conditions string     `json:"conditions"`
	Entity     *int64     `json:"source_entity,omitempty,string"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	Retired    bool       `json:"retired"`
}

func ValidKey(value string) bool { return stableKey.MatchString(value) }

func BoundedText(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (c *Content) Validate() error {
	c.Title, c.Text, c.Conditions = strings.TrimSpace(c.Title), strings.TrimSpace(c.Text), strings.TrimSpace(c.Conditions)
	if !BoundedText(c.Title, 200) || !BoundedText(c.Text, 4000) ||
		(c.Conditions != "" && !BoundedText(c.Conditions, 1000)) ||
		!slices.Contains([]string{"fact", "preference", "decision", "counterexample"}, c.Class) ||
		(c.Class == "counterexample" && c.Conditions == "") ||
		(c.Entity != nil && *c.Entity <= 0) || (c.ValidUntil != nil && c.ValidUntil.IsZero()) {
		return ErrInvalid
	}
	if c.ValidUntil != nil {
		clean := c.ValidUntil.UTC().Truncate(time.Microsecond)
		c.ValidUntil = &clean
	}
	return nil
}

// HanTerms supplies bounded character bigrams for text without word separators.
func HanTerms(text string) []string {
	return HanTermsLimit(text, 12)
}

// HanTermsLimit lets local ranking consider longer descriptions without
// growing the term list passed to the database memory search.
func HanTermsLimit(text string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	var terms []string
	var previous rune
	for _, r := range text {
		if !unicode.Is(unicode.Han, r) {
			previous = 0
			continue
		}
		if previous != 0 {
			part := string([]rune{previous, r})
			if !slices.Contains(terms, part) {
				terms = append(terms, part)
			}
		}
		previous = r
		if len(terms) == limit {
			break
		}
	}
	return terms
}

func Chunks(content Content) []string {
	const chunkSize = 600
	text := []rune(content.Title + "\n" + content.Text + "\n" + content.Conditions)
	items := make([]string, 0, (len(text)+chunkSize-1)/chunkSize)
	for len(text) > 0 {
		size := min(len(text), chunkSize)
		items = append(items, string(text[:size]))
		text = text[size:]
	}
	return items
}
