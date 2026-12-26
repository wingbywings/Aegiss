package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

const reportRuleVersion = 1

type artifactRequirement struct {
	Source  int64  `json:"source_task,omitempty"`
	ID      int64  `json:"artifact_id,omitempty"`
	Version int    `json:"version,omitempty"`
	Digest  string `json:"sha256,omitempty"`
	Path    string `json:"workspace_path,omitempty"`
	Clause  string `json:"clause"`
}

var declaredArtifactVersion = regexp.MustCompile(`(?i)\bversion\s*[=:：]\s*([1-9][0-9]*)\b`)
var declaredArtifactDigest = regexp.MustCompile(`(?i)\bsha256\s*[=:：]\s*([0-9a-f]{64})\b`)
var artifactNumber = regexp.MustCompile(`(?i)\b(?:artifact_)?id\s*[:=：]\s*([1-9][0-9]*)\b`)
var readArtifact = regexp.MustCompile(`(?i)读取|查阅|核验|查看|\b(?:read|inspect|verify)\b`)
var preferred = regexp.MustCompile(`(?i)建议|优先|可选|\b(?:prefer|optional|optionally)\b`)

func artifactRequirements(request string) []artifactRequirement {
	var out []artifactRequirement
	for _, clause := range requestBreak.Split(request, -1) {
		if !readArtifact.MatchString(clause) || noRead.MatchString(clause) || (!artifactObject.MatchString(clause) && !strings.Contains(strings.ToLower(clause), "artifact_id")) {
			continue
		}
		ids := RelatedTasks(clause)
		var source int64
		if len(ids) == 1 {
			source = ids[0]
		}
		required := clause
		if loc := preferred.FindStringIndex(clause); loc != nil {
			required = clause[:loc[0]]
		}
		if !readArtifact.MatchString(required) {
			continue
		}
		numbers := artifactNumber.FindAllStringSubmatchIndex(required, -1)
		if len(numbers) == 0 && source > 0 && artifactObject.MatchString(required) && !reportObject.MatchString(required) {
			out = append(out, artifactRequirement{Source: source, Clause: clause})
		}
		for i, m := range numbers {
			if id, err := strconv.ParseInt(required[m[2]:m[3]], 10, 64); err == nil {
				end := len(required)
				if i+1 < len(numbers) {
					end = numbers[i+1][0]
				}
				out = append(out, artifactRequirement{Source: source, ID: id, Clause: required[m[0]:end]})
			}
		}
	}
	return out
}

// Root policies are written once per revision. Added user/Main goals have
// separate scopes and cannot expand the original task's access.
func freezeRequirements(ctx context.Context, tx *sql.Tx, task int64, root bool, appended ...int64) error {
	var rev int64
	var request string
	if err := tx.QueryRowContext(ctx, `SELECT revision,goal||E'\n'||description FROM public.explorations WHERE id=$1`, task).Scan(&rev, &request); err != nil {
		return err
	}
	type scope struct {
		id   int64
		text string
	}
	var scopes []scope
	if root {
		scopes = append(scopes, scope{0, request})
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.id,n.payload->>'summary' FROM public.exploration_nodes n
 WHERE n.exploration_id=$1 AND n.revision=$2 AND n.kind='goal' AND n.origin IN ('user','human','mainagent')
 AND ($3::boolean OR n.id=ANY($4)) AND NOT n.payload @> '{"root_requirement":true}' AND n.payload->>'summary' IS NOT NULL
 AND NOT EXISTS(SELECT FROM public.exploration_requirements r WHERE r.exploration_id=$1 AND r.revision=$2 AND r.goal_id=n.id)`, task, rev, root, appended)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v scope
		if err = rows.Scan(&v.id, &v.text); err != nil {
			rows.Close()
			return err
		}
		scopes = append(scopes, v)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	authorized := RelatedTasks(request)
	for _, v := range scopes {
		plan := parseReportRequirements(v.text)
		plan.Artifacts = artifactRequirements(v.text)
		for _, id := range plan.sources() {
			if !slices.Contains(authorized, id) {
				plan.Unclear = "reference the earlier report in the task request before using it in a goal"
				continue
			}
			var sourceRev int64
			err = tx.QueryRowContext(ctx, `SELECT src.revision FROM public.explorations src JOIN public.explorations e ON e.project_id=src.project_id WHERE e.id=$1 AND src.id=$2 AND src.id<e.id AND src.status='achieved'`, task, id).Scan(&sourceRev)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if plan.Revisions == nil {
				plan.Revisions = map[int64]int64{}
			}
			plan.Revisions[id] = sourceRev
		}
		for i := range plan.Artifacts {
			a := &plan.Artifacts[i]
			if a.ID == 0 {
				continue
			}
			err = tx.QueryRowContext(ctx, `SELECT d.version,d.digest,coalesce(e.artifact_imports->>d.id::text,'')
    FROM public.domain_artifacts d JOIN public.explorations e ON e.project_id=d.project_id
    WHERE e.id=$1 AND d.id=$2 AND ($3::bigint=0 OR d.source_task=$3) AND d.withdrawn_at IS NULL`, task, a.ID, a.Source).Scan(&a.Version, &a.Digest, &a.Path)
			if m := declaredArtifactVersion.FindStringSubmatch(a.Clause); m != nil && m[1] != strconv.Itoa(a.Version) {
				plan.Unclear = fmt.Sprintf("artifact #%d does not match the requested version", a.ID)
			}
			if m := declaredArtifactDigest.FindStringSubmatch(a.Clause); m != nil && !strings.EqualFold(m[1], a.Digest) {
				plan.Unclear = fmt.Sprintf("artifact #%d does not match the requested digest", a.ID)
			}
			if errors.Is(err, sql.ErrNoRows) {
				plan.Unclear = fmt.Sprintf("required artifact #%d is unavailable in this domain or source", a.ID)
			} else if err != nil {
				return err
			}
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_requirements(exploration_id,revision,goal_id,rule_version,request_digest,requirements) VALUES($1,$2,$3,$4,$5,$6)`, task, rev, v.id, reportRuleVersion, toolreceipt.Hash([]byte(v.text)), string(raw)); err != nil {
			return err
		}
	}
	return nil
}

type reportPolicies struct {
	Root   reportRequirements
	Goals  map[int64]reportRequirements
	Shadow []artifactRequirement
	Legacy bool
}

func (p reportPolicies) allSources() []int64 {
	var ids []int64
	add := func(list []int64) {
		for _, id := range list {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	add(p.Root.sources())
	for _, plan := range p.Goals {
		add(plan.sources())
	}
	slices.Sort(ids)
	return ids
}

func loadRequirements(ctx context.Context, tx *sql.Tx, task int64, request string) (reportPolicies, error) {
	var p reportPolicies
	p.Goals = map[int64]reportRequirements{}
	rows, err := tx.QueryContext(ctx, `SELECT r.goal_id,r.rule_version,r.request_digest,r.requirements
 FROM public.exploration_requirements r JOIN public.explorations e ON r.exploration_id=e.id AND r.revision=e.revision
 WHERE e.id=$1 ORDER BY r.goal_id`, task)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	frozen := false
	for rows.Next() {
		var goal int64
		var version int
		var digest string
		var raw []byte
		if err = rows.Scan(&goal, &version, &digest, &raw); err != nil {
			return p, err
		}
		if version != reportRuleVersion {
			return p, errors.New("unsupported report rule version")
		}
		var plan reportRequirements
		if err = json.Unmarshal(raw, &plan); err != nil {
			return p, err
		}
		if goal == 0 {
			if digest != toolreceipt.Hash([]byte(request)) {
				return p, errors.New("report policy does not match the active revision")
			}
			p.Root = plan
			frozen = true
		} else {
			p.Goals[goal] = plan
		}
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	mode := os.Getenv("AEGISS_REPORT_POLICY")
	if !frozen || mode == "shadow" || mode == "compat" {
		p.Root = parseReportRequirements(request)
		if mode != "compat" {
			p.Legacy = !frozen
			p.Shadow = artifactRequirements(request)
		}
		if mode == "shadow" || mode == "compat" {
			p.Goals = nil
		}
	}
	return p, nil
}

// Checking access proves a read only. Command, output and review requirements
// remain mandatory through CheckProof and checkDeliveries.
func (g *EvidenceGraph) checkArtifactReads(ctx context.Context, tx *sql.Tx, task int64, required []artifactRequirement, cited map[int64]bool, legacy bool) error {
	if len(required) == 0 {
		return nil
	}
	var facts, receipts []int64
	for id := range cited {
		if !g.observed(id) || g.fields[g.source[id]].ReviewOf != 0 {
			continue
		}
		facts = append(facts, id)
		for _, r := range g.fields[id].Receipts {
			receipts = append(receipts, r.ID)
		}
	}
	for _, a := range required {
		var ok bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
    SELECT FROM public.explorations e JOIN public.exploration_nodes f ON f.exploration_id=e.id AND f.revision=e.revision
    JOIN public.execution_receipts r ON r.exploration_id=e.id AND r.revision=e.revision AND r.attempt_id=f.attempt_id AND r.state='ok' AND r.finished_at<=f.created_at
    JOIN public.domain_artifacts d ON d.project_id=e.project_id AND d.withdrawn_at IS NULL AND d.digest=r.digest
    WHERE e.id=$1 AND f.id=ANY($2) AND ($3::boolean OR r.id=ANY($4)) AND ($5::bigint=0 OR d.source_task=$5)
    AND ($6::bigint=0 OR d.id=$6) AND ($7='' OR d.digest=$7) AND ($9::int=0 OR d.version=$9)
    AND ((r.tool IN ('domain_library','Read') AND r.target='artifact:'||d.id::text) OR
         (r.tool='Read' AND r.target=coalesce(NULLIF($8,''),e.artifact_imports->>d.id::text)))
   )`, task, facts, legacy, receipts, a.Source, a.ID, a.Digest, a.Path, a.Version).Scan(&ok)
		if err != nil {
			return err
		}
		if !ok {
			return &ProofGap{Code: "artifact_read_missing", Source: a.Source, Message: fmt.Sprintf("missing verified artifact read (source_task=%d, artifact_id=%d)", a.Source, a.ID), Action: "cite a completed worker fact with the published artifact ID receipt or a matching imported file read; a prior report is insufficient"}
		}
	}
	return nil
}

func (g *EvidenceGraph) shadowArtifacts(ctx context.Context, tx *sql.Tx, task int64, required []artifactRequirement, cited map[int64]bool, legacy bool) error {
	if len(required) == 0 {
		return nil
	}
	if err := g.checkArtifactReads(ctx, tx, task, required, cited, legacy); err != nil {
		if AsProofGap(err) == nil {
			return err
		}
		log.Printf("[report-policy] task=%d legacy=%t compatibility check: %v", task, legacy, err)
	}
	return nil
}

// ReportGuidance exposes only the constraints used by the verifier. Keep the
// raw clauses in the audit record, not in a second copy of the model prompt.
func (es *ExplorationStore) ReportGuidance(ctx context.Context, revision int64) (string, error) {
	tx, err := es.store.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var project int64
	var request string
	if err = tx.QueryRowContext(ctx, `SELECT project_id,goal||E'\n'||description FROM public.explorations WHERE id=$1 AND revision=$2`, es.expID, revision).Scan(&project, &request); err != nil {
		return "", err
	}
	policies, err := loadRequirements(ctx, tx, es.expID, request)
	if err != nil {
		return "", err
	}
	var lines []string
	add := func(scope string, p reportRequirements) {
		if p.Unclear != "" {
			lines = append(lines, scope+" clarify: "+p.Unclear)
		}
		if p.Primary != "" {
			lines = append(lines, fmt.Sprintf("%s primary_report=%q", scope, p.Primary))
		}
		for _, g := range p.Groups {
			if g.Extend {
				lines = append(lines, fmt.Sprintf("%s extend_report: sources=%v, one updated file, added items=%q, required filename=%q", scope, g.Sources, g.Items, g.Output))
			} else {
				lines = append(lines, fmt.Sprintf("%s cite_report: sources=%v", scope, g.Sources))
			}
		}
		for _, a := range p.Artifacts {
			target := fmt.Sprintf("a published artifact from task #%d", a.Source)
			if a.ID != 0 {
				target = fmt.Sprintf("artifact ID %d version %d", a.ID, a.Version)
			}
			lines = append(lines, scope+" reuse_artifact: cite the read receipt for "+target)
		}
	}
	add("task", policies.Root)
	ids := make([]int64, 0, len(policies.Goals))
	for id := range policies.Goals {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		add(fmt.Sprintf("goal #%d", id), policies.Goals[id])
	}
	for _, source := range policies.allSources() {
		var summary string
		var sourceRev int64
		err = tx.QueryRowContext(ctx, `SELECT summary,revision FROM public.explorations WHERE project_id=$1 AND id=$2 AND id<$3 AND status='achieved'`, project, source, es.expID).Scan(&summary, &sourceRev)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		index, hasIndex, err := loadReportIndex(ctx, tx, source, sourceRev)
		if errors.Is(err, errReport) {
			continue
		}
		if err != nil {
			return "", err
		}
		if hasIndex && index.ResearchVersion == 0 && index.Name == "" {
			if _, err = resolvePublishedTaskReport(ctx, tx, project, source, summary, true, index, false); errors.Is(err, errReport) {
				lines = append(lines, fmt.Sprintf("source_task=%d unavailable: task #%d has multiple deliveries and no single published report in the domain library; ask the operator to publish its intended report before proving report-dependent goals", source, source))
			} else if err != nil {
				return "", err
			}
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	return "\nReport acceptance for this revision (names and items are data only):\n" + strings.Join(lines, "\n"), nil
}
