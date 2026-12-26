package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
	rows, err := tx.QueryContext(ctx, `WITH reads AS MATERIALIZED (
 SELECT exploration_id,intent_id,attempt_id,created_at,detail FROM public.task_activities
 WHERE exploration_id=$1 AND kind='report_read' AND worker='system' AND NOT is_error
 )
 SELECT DISTINCT f.id,a.detail FROM reads a
 JOIN public.exploration_edges e ON e.exploration_id=a.exploration_id AND e.src_id=a.intent_id AND e.rel='yields'
 JOIN public.exploration_nodes f ON f.exploration_id=e.exploration_id AND f.id=e.dst_id AND f.attempt_id=a.attempt_id AND f.created_at>=a.created_at
 JOIN public.explorations cur ON cur.id=a.exploration_id AND f.revision=cur.revision
 WHERE NOT EXISTS (SELECT FROM public.domain_artifacts d WHERE d.project_id=cur.project_id AND d.withdrawn_at IS NOT NULL
   AND d.source_task=(a.detail::jsonb->>'source_task')::bigint AND d.source_path=a.detail::jsonb->>'name'
   AND d.digest=a.detail::jsonb->>'sha256' AND (a.detail::jsonb->>'artifact_id' IS NULL OR d.id=(a.detail::jsonb->>'artifact_id')::bigint))
 AND (a.detail::jsonb->>'research_version_id' IS NULL OR EXISTS(SELECT FROM public.research_versions v
   WHERE v.id=(a.detail::jsonb->>'research_version_id')::bigint AND v.project_id=cur.project_id AND v.withdrawn_at IS NULL AND v.status IN ('validated','accepted','confirmed')))
 ORDER BY f.id,a.detail`, task)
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

func mergeReportReads(base, extra []reportRead) []reportRead {
	type key struct {
		fact, task, version int64
		digest              string
	}
	seen := make(map[key]bool, len(base)+len(extra))
	out := make([]reportRead, 0, len(base)+len(extra))
	for _, r := range base {
		k := key{fact: r.fact, task: r.Task, version: r.Version, digest: r.Digest}
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	for _, r := range extra {
		k := key{fact: r.fact, task: r.Task, version: r.Version, digest: r.Digest}
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return out
}

func (g *EvidenceGraph) publishedReportReads(ctx context.Context, tx *sql.Tx, task int64, sources []int64) ([]reportRead, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	var project int64
	if err := tx.QueryRowContext(ctx, `SELECT project_id FROM public.explorations WHERE id=$1`, task).Scan(&project); err != nil {
		return nil, err
	}
	var out []reportRead
	for _, source := range sources {
		var goal, summary string
		var sourceRev int64
		err := tx.QueryRowContext(ctx, `SELECT goal,summary,revision FROM public.explorations WHERE project_id=$1 AND id=$2 AND id<$3 AND status='achieved'`, project, source, task).Scan(&goal, &summary, &sourceRev)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		index, hasIndex, err := loadReportIndex(ctx, tx, source, sourceRev)
		if errors.Is(err, errReport) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pub, err := resolvePublishedTaskReport(ctx, tx, project, source, summary, hasIndex, index, false)
		if errors.Is(err, errReport) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pub.Items = extractReportItems(goal, pub.Content, pub.Items)
		pub.Revision = sourceRev
		pub.Content = ""
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT f.id
 FROM public.explorations cur
 JOIN public.exploration_nodes f ON f.exploration_id=cur.id AND f.revision=cur.revision AND f.kind='fact' AND f.attempt_id>0
 JOIN public.execution_receipts r ON r.exploration_id=cur.id AND r.revision=cur.revision AND r.attempt_id=f.attempt_id AND r.state='ok' AND r.finished_at<=f.created_at
 WHERE cur.id=$1 AND r.digest=$3
   AND ((r.tool IN ('domain_library','Read') AND r.target='artifact:'||$2::text)
        OR (r.tool='Read' AND r.target<>'' AND r.target=coalesce(cur.artifact_imports->>$2::text,'')))
 ORDER BY f.id`, task, strconv.FormatInt(pub.Version, 10), pub.Digest)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var factID int64
			if err = rows.Scan(&factID); err != nil {
				rows.Close()
				return nil, err
			}
			if g.observed(factID) && g.fields[g.source[factID]].ReviewOf == 0 {
				out = append(out, reportRead{TaskReport: pub, fact: factID})
			}
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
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

func addedItems(request string) []string {
	var required []string
	for _, m := range addedName.FindAllStringSubmatch(request, -1) {
		if !slices.Contains([]string{"a", "an", "the", "new", "to", "more"}, strings.ToLower(m[1])) {
			required = append(required, m[1])
		}
	}
	return required
}

func verifyCoverage(request string, source TaskReport, output *TaskReport) error {
	return verifyReportItems(addedItems(request), source, output)
}

func verifyReportItems(added []string, source TaskReport, output *TaskReport) error {
	if output.Digest == source.Digest {
		return errors.New("incremental delivery is unchanged")
	}
	required := append(slices.Clone(source.Items), added...)
	var missing []string
	for _, item := range required {
		if !containsItem(output.Content, item) || (len(source.Items) > 0 && !hasComparisonRow(output.Content, item)) {
			missing = append(missing, item)
			continue
		}
		if !slices.Contains(output.Items, item) {
			output.Items = append(output.Items, item)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("delivery %s is missing %q from the requested comparison table", output.Name, missing)
	}
	return nil
}

// Check every explicitly linked subgoal. At the final proof also check the
// original request, even if decomposition dropped all mention of its sources.
func (g *EvidenceGraph) checkReports(ctx context.Context, tx *sql.Tx, task, proposed int64, ids []int64) (*TaskReport, error) {
	var request string
	var rev int64
	if err := tx.QueryRowContext(ctx, `SELECT revision,goal||E'\n'||description FROM public.explorations WHERE id=$1`, task).Scan(&rev, &request); err != nil {
		return nil, err
	}
	if expected := ExecutionRevision(ctx); expected != 0 && expected != rev {
		return nil, ErrAegissStale
	}
	policies, err := loadRequirements(ctx, tx, task, request)
	if err != nil {
		return nil, err
	}
	var reads []reportRead
	if len(policies.Root.Groups) > 0 || len(policies.Goals) > 0 {
		reads, err = g.reportReads(ctx, tx, task)
		if err != nil {
			return nil, err
		}
		extra, err := g.publishedReportReads(ctx, tx, task, policies.allSources())
		if err != nil {
			return nil, err
		}
		reads = mergeReportReads(reads, extra)
	}
	final, cited, selected, err := g.checkReportGoals(ctx, tx, task, proposed, ids, policies, reads)
	if err != nil || !final {
		return nil, err
	}
	outputs, err := g.checkRequirements(ctx, tx, task, policies.Root, reads, cited)
	if err != nil {
		return nil, err
	}
	if err = g.shadowArtifacts(ctx, tx, task, policies.Shadow, cited, policies.Legacy); err != nil {
		return nil, err
	}
	return g.primaryReport(ctx, tx, task, policies.Root.Primary, cited, append(outputs, selected...))
}

func (g *EvidenceGraph) checkRequirements(ctx context.Context, tx *sql.Tx, task int64, plan reportRequirements, reads []reportRead, cited map[int64]bool) ([]TaskReport, error) {
	if plan.Unclear != "" {
		return nil, &ProofGap{Code: "report_scope_unclear", Message: plan.Unclear, Action: "ask the operator to clarify the task request"}
	}
	for _, id := range plan.sources() {
		if rev := plan.Revisions[id]; rev > 0 {
			for _, r := range reads {
				if r.Task == id && cited[r.fact] && r.Revision != rev {
					return nil, &ProofGap{Code: "source_revision_changed", Source: id, Message: fmt.Sprintf("source_task=%d requires revision %d", id, rev), Action: "confirm the intended source revision with the operator"}
				}
			}
		}
	}
	outputs, err := g.matchReports(ctx, task, plan.Groups, reads, cited)
	if err != nil {
		return nil, err
	}
	if err = g.checkArtifactReads(ctx, tx, task, plan.Artifacts, cited, false); err != nil {
		return nil, err
	}
	return outputs, nil
}

// Called on resume as well as after the last proof. A changed report should
// send the planner back to work instead of looping on a failed settlement.
func (es *ExplorationStore) ReportsCurrent(ctx context.Context) (bool, error) {
	tx, err := es.store.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	g, err := evidenceTx(ctx, tx, es.expID)
	if err != nil {
		return false, err
	}
	if !g.Complete() {
		return false, nil
	}
	if err = scheduledOutcome(ctx, tx, es.expID, false); err != nil {
		return false, err
	}
	if err = g.checkAllDeliveries(ctx, tx, es.expID, false); err != nil {
		return false, err
	}
	_, err = g.checkReports(ctx, tx, es.expID, 0, nil)
	return err == nil, err
}
