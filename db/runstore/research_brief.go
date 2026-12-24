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

// ResearchBriefValidationError carries field-level validation issues while
// matching ErrResearch via errors.Is.
type ResearchBriefValidationError struct {
	Issues []ResearchIssue `json:"issues"`
}

func (e *ResearchBriefValidationError) Error() string {
	if len(e.Issues) == 0 {
		return ErrResearch.Error()
	}
	msgs := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		if issue.Path != "" {
			msgs = append(msgs, fmt.Sprintf("%s: %s", issue.Path, issue.Message))
		} else {
			msgs = append(msgs, issue.Message)
		}
	}
	return ErrResearch.Error() + ": " + strings.Join(msgs, "; ")
}

func (e *ResearchBriefValidationError) Unwrap() error {
	return ErrResearch
}

func (b *ResearchBrief) Scope() (ResearchScope, error) {
	var scope ResearchScope
	var issues []ResearchIssue
	add := func(path, code, message string) {
		issues = append(issues, ResearchIssue{Path: path, Code: code, Message: message})
	}

	b.Title = strings.TrimSpace(b.Title)
	b.Instructions = strings.TrimSpace(b.Instructions)

	if b.Title == "" {
		add("title", "required", "title is required")
	} else {
		if n := utf8.RuneCountInString(b.Title); n > MaxResearchTitle {
			add("title", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchTitle))
		}
		if strings.IndexFunc(b.Title, unicode.IsControl) >= 0 {
			add("title", "invalid_chars", "must not contain control characters")
		}
	}

	if n := utf8.RuneCountInString(b.Instructions); n > MaxResearchInstructions {
		add("instructions", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchInstructions))
	}
	if strings.ContainsRune(b.Instructions, 0) {
		add("instructions", "invalid_chars", "must not contain NUL bytes")
	}

	if len(b.Subjects) == 0 || len(b.Subjects) > MaxResearchProducts {
		add("subjects", "invalid_count", fmt.Sprintf("must contain 1 to %d items (got %d)", MaxResearchProducts, len(b.Subjects)))
	}
	if len(b.Metrics) == 0 || len(b.Metrics) > MaxResearchMetrics {
		add("metrics", "invalid_count", fmt.Sprintf("must contain 1 to %d items (got %d)", MaxResearchMetrics, len(b.Metrics)))
	}
	if len(b.Sources) > MaxResearchSources {
		add("sources", "invalid_count", fmt.Sprintf("must contain at most %d items (got %d)", MaxResearchSources, len(b.Sources)))
	}

	if b.Interval != nil && b.Weekly != nil {
		add("schedule", "schedule_conflict", "weekly and interval are mutually exclusive; specify at most one")
	}
	if b.Interval != nil && !b.Interval.valid() {
		iv := b.Interval
		switch {
		case iv.Unit != "days" && iv.Unit != "hours":
			add("interval.unit", "invalid_unit", `must be "days" or "hours"`)
		case iv.Unit == "days":
			if iv.Every < 1 || iv.Every > 3650 {
				add("interval.every", "invalid_range", fmt.Sprintf("must be between 1 and 3650 days (got %d)", iv.Every))
			}
			if _, err := time.Parse("15:04", iv.At); err != nil || len(iv.At) != 5 {
				add("interval.at", "invalid_time", `must be 24-hour "HH:MM" for days interval`)
			}
		case iv.Unit == "hours":
			if iv.Every < 1 || iv.Every > 87600 {
				add("interval.every", "invalid_range", fmt.Sprintf("must be between 1 and 87600 hours (got %d)", iv.Every))
			}
			if iv.At != "" {
				add("interval.at", "unexpected_field", `must be omitted for hours interval`)
			}
		}
	}
	if w := b.Weekly; w != nil {
		if w.Weekday < 1 || w.Weekday > 7 {
			add("weekly.weekday", "invalid_range", fmt.Sprintf("must be between 1 (Monday) and 7 (Sunday) (got %d)", w.Weekday))
		}
		if _, err := time.Parse("15:04", w.At); err != nil || len(w.At) != 5 {
			add("weekly.at", "invalid_time", `must be 24-hour "HH:MM"`)
		}
	}

	groupNames := []string{"subjects", "metrics", "sources"}
	for group, items := range [][]string{b.Subjects, b.Metrics, b.Sources} {
		seen := make(map[string]bool, len(items))
		limit := MaxResearchItemName
		if group == 2 {
			limit = MaxResearchSourceURL
		}
		for i, raw := range items {
			path := fmt.Sprintf("%s[%d]", groupNames[group], i)
			v := strings.TrimSpace(raw)
			key := strings.ToLower(v)
			if group == 2 {
				key = v
			}
			itemValid := true
			if v == "" {
				add(path, "required", "must not be empty")
				itemValid = false
			} else {
				if seen[key] {
					add(path, "duplicate", "duplicate entry")
					itemValid = false
				}
				seen[key] = true
				if strings.IndexFunc(v, unicode.IsControl) >= 0 {
					add(path, "invalid_chars", "must not contain control characters")
					itemValid = false
				}
				if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
					add(path, "invalid_chars", "must be valid UTF-8 without NUL bytes")
					itemValid = false
				} else if n := utf8.RuneCountInString(v); n > limit {
					add(path, "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, limit))
					itemValid = false
				}
			}
			items[i] = v
			if !itemValid {
				continue
			}
			switch group {
			case 0:
				scope.Products = append(scope.Products, ResearchProductRef{ID: fmt.Sprintf("p%d", i+1), Name: v})
			case 1:
				scope.Metrics = append(scope.Metrics, ResearchMetricRef{ID: fmt.Sprintf("m%d", i+1), Name: v})
			case 2:
				u, err := url.Parse(v)
				if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(v, "?#\\") || strings.IndexFunc(v, unicode.IsSpace) >= 0 {
					add(path, "invalid_url", "must be a public HTTP(S) URL without credentials, query, fragment, backslash or whitespace")
					continue
				}
				scope.Sources = append(scope.Sources, ResearchSourceRef{ID: fmt.Sprintf("s%d", i+1), URL: v, Required: true})
			}
		}
	}
	if b.Sources == nil {
		b.Sources = []string{}
	}
	if len(issues) > 0 {
		return scope, &ResearchBriefValidationError{Issues: issues}
	}
	return scope, validateScope(scope)
}
