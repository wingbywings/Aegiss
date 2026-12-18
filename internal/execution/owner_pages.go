package execution

import (
	"context"
	"regexp"
	"slices"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/report"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

var pageLink = regexp.MustCompile(`(?i)https://[^\s<>"'，。；！？、（）【】「」“”《》]+`)

// Never derive an endpoint from search terms, model replies, previous
// deliveries, uploaded text or HTML. The same grants are checked at review.
func ownerPages(texts []string, redact func(string) string) []report.Source {
	var pages []report.Source
	for _, text := range texts {
		for _, raw := range pageLink.FindAllString(text, 16) {
			raw = strings.TrimRight(raw, ".,;!)]}")
			if redact != nil && redact(raw) != raw {
				continue
			}
			u, err := resource.PublicPageURL(raw)
			if err != nil {
				continue
			}
			if u.Path == "/" {
				u.Path = ""
			}
			s := report.Source{Label: u.Host, URL: u.String()}
			if !slices.Contains(pages, s) {
				pages = append(pages, s)
			}
			if len(pages) == 6 {
				return pages
			}
		}
	}
	return pages
}

func (e Engine) linkedSources(ctx context.Context, run db.ProjectRun, def taskplan.Definition) ([]report.Source, error) {
	messages, err := e.Store.OwnerPageMessages(ctx, run)
	if err != nil {
		return nil, err
	}
	if run.Mode == "auto" {
		messages = append(messages, def.Goal, def.Description)
	}
	var redact func(string) string
	if e.ProjectRedactor != nil {
		redact, err = e.ProjectRedactor(ctx, run.ProjectID)
		if err != nil {
			return nil, err
		}
	}
	return ownerPages(messages, redact), nil
}
