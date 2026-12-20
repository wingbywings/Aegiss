package runstore

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ResearchWeek is a suggestion for the weekly form. It cannot activate a plan.
type ResearchWeek struct {
	Weekday int    `json:"weekday"`
	At      string `json:"at"`
}

// ResearchBrief is the editable first-period form. Model responses and manual
// input go through the same conversion. Only the server chooses stable IDs.
type ResearchBrief struct {
	Interval     *ResearchInterval `json:"interval,omitempty"`
	Title        string            `json:"title"`
	Subjects     []string          `json:"subjects"`
	Metrics      []string          `json:"metrics"`
	Sources      []string          `json:"sources"`
	Instructions string            `json:"instructions"`
	Weekly       *ResearchWeek     `json:"weekly,omitempty"`
}

func (b *ResearchBrief) Scope() (ResearchScope, error) {
	var scope ResearchScope
	b.Title = strings.TrimSpace(b.Title)
	b.Instructions = strings.TrimSpace(b.Instructions)
	if b.Title == "" || utf8.RuneCountInString(b.Title) > 160 || strings.IndexFunc(b.Title, unicode.IsControl) >= 0 ||
		utf8.RuneCountInString(b.Instructions) > 2000 || strings.ContainsRune(b.Instructions, 0) ||
		len(b.Subjects) == 0 || len(b.Subjects) > maxResearchProducts || len(b.Metrics) == 0 || len(b.Metrics) > maxResearchMetrics || len(b.Sources) > maxResearchSources {
		return scope, ErrResearch
	}
	if b.Interval != nil && (b.Weekly != nil || !b.Interval.valid()) {
		return scope, ErrResearch
	}
	if w := b.Weekly; w != nil {
		if _, err := time.Parse("15:04", w.At); err != nil || len(w.At) != 5 || w.Weekday < 1 || w.Weekday > 7 {
			return scope, ErrResearch
		}
	}
	for group, items := range [][]string{b.Subjects, b.Metrics, b.Sources} {
		seen := make(map[string]bool, len(items))
		for i, raw := range items {
			v := strings.TrimSpace(raw)
			key := strings.ToLower(v)
			limit := 96
			if group == 2 {
				limit = maxResearchText
				key = v
			}
			if v == "" || seen[key] || strings.IndexFunc(v, unicode.IsControl) >= 0 || !boundedResearchText(v, limit) {
				return scope, ErrResearch
			}
			seen[key] = true
			items[i] = v
			switch group {
			case 0:
				scope.Products = append(scope.Products, ResearchProductRef{ID: fmt.Sprintf("p%d", i+1), Name: v})
			case 1:
				scope.Metrics = append(scope.Metrics, ResearchMetricRef{ID: fmt.Sprintf("m%d", i+1), Name: v})
			case 2:
				u, err := url.Parse(v)
				if err != nil || u.Hostname() == "" || strings.ContainsAny(v, "?#\\") || strings.IndexFunc(v, unicode.IsSpace) >= 0 {
					return scope, ErrResearch
				}
				scope.Sources = append(scope.Sources, ResearchSourceRef{ID: fmt.Sprintf("s%d", i+1), URL: v, Required: true})
			}
		}
	}
	if b.Sources == nil {
		b.Sources = []string{}
	}
	return scope, validateScope(scope)
}
