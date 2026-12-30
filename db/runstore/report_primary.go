package runstore

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
)

var namedPrimary = regexp.MustCompile(`(?i)(?:\bprimary_report|主报告)\s*[:：=]\s*([^\s，。；,;]+\.(?:md|txt))\b`)

// A non-nil index with no name explicitly disables the historical summary
// fallback. Only ambiguous new settlements get this marker.
func (g *EvidenceGraph) primaryReport(ctx context.Context, _ *sql.Tx, task int64, primary string, cited map[int64]bool, outputs []TaskReport) (*TaskReport, error) {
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
