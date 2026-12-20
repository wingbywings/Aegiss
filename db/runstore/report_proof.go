package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A worker cannot supply its own digest. Snapshot the delivery at observation
// time and recheck its bytes both when proving and when closing the task.
func (es *ExplorationStore) bindDelivery(ctx context.Context, payload map[string]any) error {
	delete(payload, "delivery_sha256")
	name, _ := payload["delivery"].(string)
	if name == "" {
		return nil
	}
	r, err := readReport(ctx, es.expID, name)
	if err != nil {
		return errors.New("delivery must name a readable root-level .md or .txt file up to 64 KiB")
	}
	payload["delivery_sha256"] = r.Digest
	return nil
}

type reportRead struct {
	TaskReport
	fact int64
}

func (g *EvidenceGraph) reportReads(ctx context.Context, tx *sql.Tx, task int64) ([]reportRead, error) {
	// Join by the issuing intent AND observation time. A later read, a planner
	// preview or a different worker's access cannot validate an earlier claim.
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT f.id,a.detail FROM public.task_activities a
 JOIN public.exploration_edges e ON e.exploration_id=a.exploration_id AND e.src_id=a.intent_id AND e.rel='yields'
 JOIN public.exploration_nodes f ON f.exploration_id=e.exploration_id AND f.id=e.dst_id AND f.attempt_id=a.attempt_id AND f.created_at>=a.created_at
 WHERE a.exploration_id=$1 AND a.kind='report_read' AND a.worker='system' AND NOT a.is_error`, task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reads []reportRead
	for rows.Next() {
		var r reportRead
		var raw []byte
		if err := rows.Scan(&r.fact, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &r.TaskReport); err != nil {
			return nil, err
		}
		if g.observed(r.fact) && g.fields[g.source[r.fact]].ReviewOf == 0 {
			reads = append(reads, r)
		}
	}
	return reads, rows.Err()
}

// For structured comparisons a list of names in a preface or footnote
// does not count. Look for a row or column with actual non-empty cells.
func hasComparisonRow(text, item string) bool {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "|") || !strings.Contains(strings.ToLower(line), strings.ToLower(item)) {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) < 2 {
			continue
		}
		clean := func(s string) string { return strings.Trim(s, " *~`\t:|-") }
		if containsItem(clean(cells[0]), item) && clean(strings.Join(cells[1:], "")) != "" {
			return true
		}
		if i+2 >= len(lines) || !strings.Contains(lines[i+1], "---") {
			continue
		}
		row := strings.Split(strings.Trim(strings.TrimSpace(lines[i+2]), "|"), "|")
		for j, cell := range cells {
			if j < len(row) && containsItem(clean(cell), item) && clean(row[j]) != "" {
				return true
			}
		}
	}
	return false
}

func verifyCoverage(request string, source TaskReport, output *TaskReport) error {
	if output.Digest == source.Digest {
		return errors.New("incremental delivery is unchanged")
	}
	required := slices.Clone(source.Items)
	for _, m := range addedName.FindAllStringSubmatch(request, -1) {
		if !slices.Contains([]string{"a", "an", "the", "new", "to", "more"}, strings.ToLower(m[1])) {
			required = append(required, m[1])
		}
	}
	for _, item := range required {
		if !containsItem(output.Content, item) || (len(source.Items) > 0 && !hasComparisonRow(output.Content, item)) {
			return fmt.Errorf("delivery %s is missing %q from the requested comparison table", output.Name, item)
		}
		if !slices.Contains(output.Items, item) {
			output.Items = append(output.Items, item)
		}
	}
	return nil
}

// Check every explicitly linked subgoal. At the final proof also check the
// original request, even if decomposition dropped all mention of its sources.
func (g *EvidenceGraph) checkReports(ctx context.Context, tx *sql.Tx, task, proposed int64, ids []int64) (*TaskReport, error) {
	var request string
	if err := tx.QueryRowContext(ctx, `SELECT goal||E'\n'||description FROM public.explorations WHERE id=$1`, task).Scan(&request); err != nil {
		return nil, err
	}
	sources := RelatedTasks(request)
	if len(sources) == 0 || !reportRequest.MatchString(request) {
		return nil, nil
	}
	reads, err := g.reportReads(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	final := true
	var cited []int64
	for id, n := range g.nodes {
		if n.Kind != NodeKindGoal {
			continue
		}
		proof := g.proofs[id]
		if id == proposed {
			proof = ids
		} else if n.State != StateGoalMet {
			final = false
			continue
		}
		cited = append(cited, proof...)
		var v struct{ Summary string }
		if err := json.Unmarshal(n.Payload, &v); err != nil {
			return nil, err
		}
		for _, source := range RelatedTasks(v.Summary) {
			if slices.Contains(sources, source) && !slices.ContainsFunc(reads, func(r reportRead) bool { return r.Task == source && slices.Contains(proof, r.fact) }) {
				return nil, fmt.Errorf("goal #%d needs a completed worker's observed fact after domain_library(source_task=%d); do not reconstruct a missing report", id, source)
			}
		}
	}
	if !final {
		return nil, nil
	}
	update := incremental.MatchString(request)
	var delivery *TaskReport
	for _, source := range sources {
		covered := false
		for _, r := range reads {
			if r.Task != source || !slices.Contains(cited, r.fact) {
				continue
			}
			if !update {
				covered = true
				break
			}
			field := g.fields[r.fact]
			if field.Delivery == "" || field.DeliveryDigest == "" {
				continue
			}
			output, err := readReport(ctx, task, field.Delivery)
			if err != nil || output.Digest != field.DeliveryDigest {
				return nil, errors.New("delivery missing or changed since record_fact; inspect it and record fresh evidence")
			}
			if delivery != nil && delivery.Digest != output.Digest {
				continue
			}
			if delivery != nil {
				output.Items = delivery.Items
			}
			if err := verifyCoverage(request, r.TaskReport, &output); err != nil {
				return nil, err
			}
			delivery = &output
			covered = true
			break
		}
		if !covered {
			action := ""
			if update {
				action = " and record_fact(delivery=<updated report filename>)"
			}
			return nil, fmt.Errorf("cite an observed fact from a completed worker that used domain_library(source_task=%d)%s", source, action)
		}
	}
	return delivery, nil
}

// Called on resume as well as after the last proof. A changed report should
// send the planner back to work instead of looping on a failed settlement.
func (es *ExplorationStore) ReportsCurrent(ctx context.Context) (bool, error) {
	tx, err := es.store.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	g, err := evidenceTx(ctx, tx, es.expID)
	if err != nil {
		return false, err
	}
	if !g.Complete() || scheduledOutcome(ctx, tx, es.expID, false) != nil || g.checkAllDeliveries(ctx, tx, es.expID, false) != nil {
		return false, nil
	}
	_, err = g.checkReports(ctx, tx, es.expID, 0, nil)
	return err == nil, nil
}
