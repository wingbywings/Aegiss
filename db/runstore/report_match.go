package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
)

// A group has one output. Different groups never constrain each other's files.
type reportGroup struct {
	Items   []string `json:"items,omitempty"`
	Sources []int64  `json:"sources"`
	Extend  bool     `json:"extend,omitempty"`
	Clause  string   `json:"clause,omitempty"`
	Output  string   `json:"output,omitempty"`
}

type reportKey struct{ name, digest string }

func (g *EvidenceGraph) matchReports(ctx context.Context, task int64, groups []reportGroup, reads []reportRead, cited map[int64]bool) ([]TaskReport, error) {
	var selected []TaskReport
	for _, group := range groups {
		files := map[reportKey]TaskReport{}
		sources := slices.Clone(group.Sources)
		slices.Sort(sources)
		// Build all feasible outputs per source before choosing any one of them.
		counts := map[reportKey]int{}
		var candidates []string
		for _, source := range sources {
			seen := false
			valid := map[reportKey]bool{}
			var issues []string
			for _, r := range reads {
				if r.Task != source || !cited[r.fact] {
					continue
				}
				seen = true
				if !group.Extend {
					break
				}
				field := g.fields[r.fact]
				key := reportKey{field.Delivery, field.DeliveryDigest}
				if key.name == "" || key.digest == "" {
					continue
				}
				candidates = append(candidates, fmt.Sprintf("source=%d fact=%d delivery=%s", source, r.fact, key.name))
				if group.Output != "" && key.name != group.Output {
					continue
				}
				out, ok := files[key]
				if !ok {
					var err error
					out, err = readReport(ctx, task, key.name)
					if err != nil || out.Digest != key.digest {
						return nil, &ProofGap{Code: "delivery_changed", Message: fmt.Sprintf("delivery %q missing or changed since record_fact", key.name), Action: "inspect it and record fresh evidence"}
					}
				}
				out.Items = slices.Clone(out.Items)
				if err := verifyReportItems(group.Items, r.TaskReport, &out); err != nil {
					issues = append(issues, err.Error())
					continue
				}
				files[key] = out
				valid[key] = true
			}
			slices.Sort(candidates)
			gap := &ProofGap{Source: source, Candidates: candidates}
			if !seen {
				gap.Code = "report_read_missing"
				gap.Message = fmt.Sprintf("missing observed fact after domain_library(source_task=%d)", source)
				gap.Action = "cite an existing completed worker observation or obtain the missing read"
				return nil, gap
			}
			if !group.Extend {
				continue
			}
			if len(valid) == 0 {
				gap.Code = "report_delivery_missing"
				gap.Message = fmt.Sprintf("source_task=%d was read but has no matching delivery %q", source, group.Output)
				gap.Action = "cite the updated report recorded after the read"
				if len(issues) > 0 {
					slices.Sort(issues)
					gap.Code = "report_coverage"
					gap.Message = issues[0]
					gap.Action = "repair the comparison and record fresh evidence"
				}
				return nil, gap
			}
			for k := range valid {
				counts[k]++
			}
		}
		if !group.Extend {
			continue
		}
		var matches []TaskReport
		for k, n := range counts {
			if n == len(sources) {
				matches = append(matches, files[k])
			}
		}
		if len(matches) != 1 {
			gap := &ProofGap{Candidates: candidates, Code: "report_conflict", Message: fmt.Sprintf("no common delivery for sources %v", sources), Action: "cite the same updated file for all merged sources"}
			if len(matches) > 1 {
				gap.Code = "report_ambiguous"
				gap.Message = fmt.Sprintf("multiple matching deliveries for sources %v", sources)
				gap.Action = "cite only the intended updated report or specify the output"
			}
			return nil, gap
		}
		out := matches[0]
		slices.Sort(out.Items)
		selected = append(selected, out)
	}
	return selected, nil
}

func (g *EvidenceGraph) checkReportGoals(ctx context.Context, tx *sql.Tx, task, proposed int64, ids []int64, policies reportPolicies, reads []reportRead) (bool, map[int64]bool, []TaskReport, error) {
	var selected []TaskReport
	sources := policies.Root.sources()
	final := true
	cited := map[int64]bool{}
	var goals []int64
	for id, n := range g.nodes {
		if n.Kind == NodeKindGoal {
			goals = append(goals, id)
		}
	}
	slices.Sort(goals)
	for _, id := range goals {
		n := g.nodes[id]
		proof := g.proofs[id]
		if id == proposed {
			proof = ids
		} else if n.State != StateGoalMet {
			final = false
			continue
		}
		for _, f := range proof {
			cited[f] = true
		}
		if plan, ok := policies.Goals[id]; ok {
			scoped := map[int64]bool{}
			for _, f := range proof {
				scoped[f] = true
			}
			outputs, err := g.checkRequirements(ctx, tx, task, plan, reads, scoped)
			if err != nil {
				if gap := AsProofGap(err); gap != nil {
					gap.Goal = id
				}
				return false, nil, nil, err
			}
			selected = append(selected, outputs...)
			continue
		}
		if len(sources) == 0 {
			continue
		}
		var v struct{ Summary string }
		if err := json.Unmarshal(n.Payload, &v); err != nil {
			return false, nil, nil, err
		}
		for _, source := range parseReportRequirements(v.Summary).sources() {
			if slices.Contains(sources, source) && !slices.ContainsFunc(reads, func(r reportRead) bool { return r.Task == source && slices.Contains(proof, r.fact) }) {
				return false, nil, nil, &ProofGap{Code: "goal_report_read_missing", Goal: id, Source: source, Message: fmt.Sprintf("goal #%d needs a completed worker's observed fact after domain_library(source_task=%d)", id, source), Action: "cite a worker observation for this goal; do not reconstruct a missing report"}
			}
		}
	}
	return final, cited, selected, nil
}
