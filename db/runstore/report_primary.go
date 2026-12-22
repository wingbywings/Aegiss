package runstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

var namedPrimary = regexp.MustCompile(`(?i)(?:\bprimary_report|主报告)\s*[:：=]\s*([^\s，。；,;]+\.(?:md|txt))\b`)

// A non-nil index with no name explicitly disables the historical summary
// fallback. Only ambiguous new settlements get this marker.
func (g *EvidenceGraph) primaryReport(ctx context.Context, tx *sql.Tx, task int64, primary string, cited map[int64]bool, outputs []TaskReport) (*TaskReport, error) {
	names := map[string]string{}
	for f := range cited {
		v := g.fields[f]
		if v.Delivery != "" && g.fields[g.source[f]].ReviewOf == 0 {
			names[v.Delivery] = v.DeliveryDigest
		}
	}
	if primary != "" {
		for _, out := range outputs {
			if out.Name == primary {
				return &out, nil
			}
		}
		if digest := names[primary]; digest != "" {
			if r, err := readReport(ctx, task, primary); err == nil && r.Digest == digest {
				return &r, nil
			}
		}
		return nil, &ProofGap{Code: "primary_missing", Message: fmt.Sprintf("missing verified primary report %q", primary), Action: "cite its current delivery fact"}
	}
	// Continuous research has an immutable server-generated report. Do not
	// publish a checklist just because its proof closed the last open goal.
	var id int64
	var report string
	err := tx.QueryRowContext(ctx, `SELECT v.id,v.report FROM public.research_versions v
 JOIN public.explorations e ON e.id=v.exploration_id AND e.revision=v.revision AND e.project_id=v.project_id
 JOIN public.research_periods p ON p.id=v.period_id AND p.exploration_id=e.id
 WHERE e.id=$1 AND v.status='validated' AND v.withdrawn_at IS NULL ORDER BY v.id DESC LIMIT 1`, task).Scan(&id, &report)
	switch {
	case err == nil:
		if len(report) == 0 || len(report) > reportLimit {
			return &TaskReport{Task: task}, nil
		}
		return &TaskReport{Task: task, ResearchVersion: id, Name: fmt.Sprintf("research-v%d.md", id), Digest: toolreceipt.Hash([]byte(report))}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	if len(outputs) == 1 {
		return &outputs[0], nil
	}
	// A repeated reference to the same verified output is still one report.
	if len(outputs) > 1 {
		first := outputs[0]
		for _, r := range outputs[1:] {
			if r.Name != first.Name || r.Digest != first.Digest {
				return &TaskReport{Task: task}, nil
			}
			for _, item := range r.Items {
				if !slices.Contains(first.Items, item) {
					first.Items = append(first.Items, item)
				}
			}
		}
		slices.Sort(first.Items)
		return &first, nil
	}
	if len(names) > 1 {
		return &TaskReport{Task: task}, nil
	}
	return nil, nil
}
