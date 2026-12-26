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

// ResearchSourceInput describes one structured source entry in ResearchBrief.
type ResearchSourceInput struct {
	URL      string `json:"url,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Label    string `json:"label,omitempty"`
	Required *bool  `json:"required,omitempty"`
}

// ResearchBrief is the editable creation form for a universal continuous research series.
type ResearchBrief struct {
	Interval        *ResearchInterval     `json:"interval,omitempty"`
	Title           string                `json:"title"`
	Objective       string                `json:"objective"`
	DeliverableSpec string                `json:"deliverable_spec,omitempty"`
	Methodology     string                `json:"methodology,omitempty"`
	RecordKey       string                `json:"record_key,omitempty"`
	ContinuityMode  string                `json:"continuity_mode,omitempty"`
	AdvancementMode string                `json:"advancement_mode,omitempty"`
	TurboMode       bool                  `json:"turbo_mode,omitempty"`
	Sources         []string              `json:"sources,omitempty"`
	SourceItems     []ResearchSourceInput `json:"source_items,omitempty"`
	Weekly          *ResearchWeek         `json:"weekly,omitempty"`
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
	b.Objective = strings.TrimSpace(b.Objective)
	b.DeliverableSpec = strings.TrimSpace(b.DeliverableSpec)
	b.Methodology = strings.TrimSpace(b.Methodology)
	b.RecordKey = strings.TrimSpace(b.RecordKey)
	b.ContinuityMode = strings.TrimSpace(b.ContinuityMode)
	b.AdvancementMode = strings.TrimSpace(b.AdvancementMode)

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

	if b.Objective == "" {
		add("objective", "required", "objective is required")
	} else {
		if n := utf8.RuneCountInString(b.Objective); n > MaxResearchObjective {
			add("objective", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchObjective))
		}
		if strings.ContainsRune(b.Objective, 0) {
			add("objective", "invalid_chars", "must not contain NUL bytes")
		}
	}

	if n := utf8.RuneCountInString(b.DeliverableSpec); n > MaxResearchDeliverable {
		add("deliverable_spec", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchDeliverable))
	}
	if strings.ContainsRune(b.DeliverableSpec, 0) {
		add("deliverable_spec", "invalid_chars", "must not contain NUL bytes")
	}

	if n := utf8.RuneCountInString(b.Methodology); n > MaxResearchInstructions {
		add("methodology", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchInstructions))
	}
	if strings.ContainsRune(b.Methodology, 0) {
		add("methodology", "invalid_chars", "must not contain NUL bytes")
	}

	if b.RecordKey != "" && !validResearchRecordKey(b.RecordKey) {
		add("record_key", "invalid_id", "record_key must match ^[A-Za-z_][A-Za-z0-9._-]{0,63}$")
	}

	switch b.ContinuityMode {
	case "":
		b.ContinuityMode = ResearchContinuityCarryover
	case ResearchContinuityCarryover, ResearchContinuityIndependent:
	default:
		add("continuity_mode", "invalid_mode", `must be "carryover" or "independent"`)
	}

	switch b.AdvancementMode {
	case "":
		b.AdvancementMode = ResearchAdvanceAuto
	case ResearchAdvanceAuto, ResearchAdvanceManual:
	default:
		add("advancement_mode", "invalid_mode", `must be "auto" or "manual"`)
	}

	if len(b.Sources) > MaxResearchSources {
		add("sources", "invalid_count", fmt.Sprintf("must contain at most %d items (got %d)", MaxResearchSources, len(b.Sources)))
	}
	if len(b.SourceItems) > MaxResearchSources {
		add("source_items", "invalid_count", fmt.Sprintf("must contain at most %d items (got %d)", MaxResearchSources, len(b.SourceItems)))
	}
	if len(b.Sources) > 0 && len(b.SourceItems) > 0 {
		add("sources", "source_conflict", "use either sources or source_items, not both")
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

	scope.Objective = b.Objective
	scope.DeliverableSpec = b.DeliverableSpec
	scope.Methodology = b.Methodology
	scope.RecordKey = b.RecordKey
	scope.ContinuityMode = b.ContinuityMode
	scope.AdvancementMode = b.AdvancementMode
	scope.TurboMode = b.TurboMode

	validURL := func(v string) bool {
		u, err := url.Parse(v)
		return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https") && !strings.ContainsAny(v, "?#\\") && strings.IndexFunc(v, unicode.IsSpace) < 0
	}

	seen := make(map[string]bool, len(b.Sources))
	for i, raw := range b.Sources {
		path := fmt.Sprintf("sources[%d]", i)
		v := strings.TrimSpace(raw)
		b.Sources[i] = v
		if v == "" {
			add(path, "required", "must not be empty")
			continue
		}
		if seen[v] {
			add(path, "duplicate", "duplicate entry")
			continue
		}
		seen[v] = true
		if strings.IndexFunc(v, unicode.IsControl) >= 0 || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			add(path, "invalid_chars", "must be valid UTF-8 without control characters")
			continue
		}
		if n := utf8.RuneCountInString(v); n > MaxResearchSourceURL {
			add(path, "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchSourceURL))
			continue
		}
		if !validURL(v) {
			add(path, "invalid_url", "must be a public HTTP(S) URL without credentials, query, fragment, backslash or whitespace")
			continue
		}
		scope.Sources = append(scope.Sources, ResearchSourceRef{ID: fmt.Sprintf("s%d", i+1), URL: v, Kind: ResearchSourceKindWebpage, Required: true})
	}

	if len(b.Sources) == 0 && len(b.SourceItems) > 0 {
		seenItems := make(map[string]bool, len(b.SourceItems))
		for i := range b.SourceItems {
			item := &b.SourceItems[i]
			path := fmt.Sprintf("source_items[%d]", i)
			item.URL = strings.TrimSpace(item.URL)
			item.Kind = strings.TrimSpace(item.Kind)
			item.Tool = strings.TrimSpace(item.Tool)
			item.Label = strings.TrimSpace(item.Label)
			itemValid := true
			if item.Kind != "" && item.Kind != ResearchSourceKindWebpage && item.Kind != ResearchSourceKindTool && item.Kind != ResearchSourceKindReference {
				add(path+".kind", "invalid_kind", `must be "webpage", "tool" or "reference"`)
				itemValid = false
			}
			effKind := item.Kind
			if effKind == "" {
				if item.Tool != "" {
					effKind = ResearchSourceKindTool
				} else if item.URL != "" {
					effKind = ResearchSourceKindWebpage
				} else {
					effKind = ResearchSourceKindReference
				}
			}
			if item.Label != "" {
				if strings.IndexFunc(item.Label, unicode.IsControl) >= 0 || !utf8.ValidString(item.Label) || strings.ContainsRune(item.Label, 0) {
					add(path+".label", "invalid_chars", "must be valid UTF-8 without control characters")
					itemValid = false
				} else if n := utf8.RuneCountInString(item.Label); n > MaxResearchItemName {
					add(path+".label", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchItemName))
					itemValid = false
				}
			}
			if item.URL != "" {
				if strings.IndexFunc(item.URL, unicode.IsControl) >= 0 || !utf8.ValidString(item.URL) || strings.ContainsRune(item.URL, 0) {
					add(path+".url", "invalid_chars", "must be valid UTF-8 without control characters")
					itemValid = false
				} else if n := utf8.RuneCountInString(item.URL); n > MaxResearchSourceURL {
					add(path+".url", "max_length", fmt.Sprintf("length %d exceeds limit %d characters", n, MaxResearchSourceURL))
					itemValid = false
				} else if !validURL(item.URL) {
					add(path+".url", "invalid_url", "must be a public HTTP(S) URL without credentials, query, fragment, backslash or whitespace")
					itemValid = false
				}
			}
			if item.Tool != "" && !validResearchID(item.Tool) {
				add(path+".tool", "invalid_tool", "must be a valid tool identifier")
				itemValid = false
			}
			switch effKind {
			case ResearchSourceKindWebpage:
				if item.URL == "" {
					add(path+".url", "required", "webpage source requires a URL")
					itemValid = false
				}
			case ResearchSourceKindTool:
				if item.Tool == "" {
					add(path+".tool", "required", "tool source requires a tool name")
					itemValid = false
				}
			case ResearchSourceKindReference:
				if item.URL == "" && item.Label == "" {
					add(path, "required", "reference source requires a url or label")
					itemValid = false
				}
			}
			key := effKind + "|" + item.URL + "|" + item.Tool + "|" + strings.ToLower(item.Label)
			if seenItems[key] {
				add(path, "duplicate", "duplicate entry")
				itemValid = false
			}
			seenItems[key] = true
			if !itemValid {
				continue
			}
			req := true
			if effKind == ResearchSourceKindReference {
				req = false
			} else if item.Required != nil {
				req = *item.Required
			}
			scope.Sources = append(scope.Sources, ResearchSourceRef{
				ID:       fmt.Sprintf("s%d", i+1),
				URL:      item.URL,
				Kind:     effKind,
				Tool:     item.Tool,
				Label:    item.Label,
				Required: req,
			})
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
