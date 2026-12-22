package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

type KnowledgeFeedback struct {
	ID            int64     `json:"id"`
	ProjectID     int64     `json:"project_id"`
	VersionID     int64     `json:"version_id"`
	Kind          string    `json:"kind"`
	SeriesID      *int64    `json:"series_id,omitempty"`
	PeriodID      *int64    `json:"period_id,omitempty"`
	ExplorationID *int64    `json:"exploration_id,omitempty"`
	Revision      *int64    `json:"revision,omitempty"`
	GoalID        *int64    `json:"goal_id,omitempty"`
	FactID        *int64    `json:"fact_id,omitempty"`
	Conclusion    string    `json:"conclusion,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	Correction    string    `json:"correction,omitempty"`
	Operator      string    `json:"operator,omitempty"`
	CandidateID   *int64    `json:"candidate_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	RecallUseID   *int64    `json:"recall_use_id,omitempty"`
	AttemptID     *int64    `json:"attempt_id,omitempty"`
}

type KnowledgeFeedbackInput struct {
	ProjectID     int64  `json:"project_id,omitempty"`
	VersionID     int64  `json:"version_id,omitempty"`
	Kind          string `json:"kind"`
	SeriesID      int64  `json:"series_id,omitempty"`
	PeriodID      int64  `json:"period_id,omitempty"`
	ExplorationID int64  `json:"exploration_id,omitempty"`
	Revision      int64  `json:"revision,omitempty"`
	GoalID        int64  `json:"goal_id,omitempty"`
	FactID        int64  `json:"fact_id,omitempty"`
	Conclusion    string `json:"conclusion,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Correction    string `json:"correction,omitempty"`
	Operator      string `json:"operator,omitempty"`
	RecallUseID   int64  `json:"-"`
	AttemptID     int64  `json:"-"`
	ObservedFact  bool   `json:"-"`
}

// RecordKnowledgeFeedback is the operator/history entry point. Only the
// trusted agent entry point below can attest a current recall and fact.
func (s *AegissStore) RecordKnowledgeFeedback(ctx context.Context, in KnowledgeFeedbackInput) (*KnowledgeFeedback, error) {
	in.RecallUseID, in.AttemptID, in.ObservedFact = 0, 0, false
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockFeedbackProject(ctx, tx, in.ProjectID); err != nil {
		return nil, err
	}
	if (in.Kind == "correction" || in.Kind == "conflict") && in.FactID > 0 && in.ExplorationID > 0 {
		if err = bindReviewedCorrection(ctx, tx, &in); err != nil {
			return nil, err
		}
	}
	row, err := recordKnowledgeFeedback(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	return row, tx.Commit()
}

// An operator may correct a remembered claim after independently inspecting a
// current completed fact. The existing recall receipt, when present, connects
// that correction to the real task without attributing it to an agent.
func bindReviewedCorrection(ctx context.Context, tx *sql.Tx, in *KnowledgeFeedbackInput) error {
	err := tx.QueryRowContext(ctx, `SELECT e.revision,p.series_id,p.id,coalesce(u.id,0)
 FROM public.explorations e JOIN public.research_periods p ON p.project_id=e.project_id AND p.exploration_id=e.id
 JOIN public.exploration_nodes n ON n.exploration_id=e.id AND n.revision=e.revision AND n.id=$3
 JOIN public.exploration_attempts a ON a.id=n.attempt_id AND a.exploration_id=e.id AND a.revision=e.revision AND a.state='done'
 LEFT JOIN LATERAL (SELECT id FROM public.knowledge_uses u WHERE u.project_id=e.project_id AND u.exploration_id=e.id AND u.revision=e.revision AND u.version_id=$4 ORDER BY u.id DESC LIMIT 1) u ON true
 WHERE e.project_id=$1 AND e.id=$2 AND ($5::bigint=0 OR e.revision=$5)
 AND n.kind='fact' AND n.state='confirmed' AND coalesce(n.payload->>'confidence','observed')='observed'
 AND btrim(coalesce(n.payload->>'evidence',''))<>''
 AND EXISTS(SELECT FROM public.execution_receipts r WHERE r.exploration_id=e.id AND r.revision=e.revision AND r.attempt_id=a.id AND r.state='ok'
 AND coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(r.id))
 FOR SHARE OF e,n,a`, in.ProjectID, in.ExplorationID, in.FactID, in.VersionID, in.Revision).Scan(&in.Revision, &in.SeriesID, &in.PeriodID, &in.RecallUseID)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("correction requires a completed observed fact with current successful evidence")
	}
	if err == nil {
		in.ObservedFact = true
	}
	return err
}

func lockFeedbackProject(ctx context.Context, tx *sql.Tx, p int64) error {
	if p <= 0 {
		return ErrKnowledge
	}
	var id int64
	return tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, p).Scan(&id)
}

const feedbackFields = `id,project_id,version_id,kind,series_id,period_id,exploration_id,revision,goal_id,fact_id,conclusion,reason,correction,operator,candidate_id,created_at,recall_use_id,attempt_id`

func scanKnowledgeFeedback(row aegissScanner) (*KnowledgeFeedback, error) {
	var f KnowledgeFeedback
	err := row.Scan(&f.ID, &f.ProjectID, &f.VersionID, &f.Kind, &f.SeriesID, &f.PeriodID, &f.ExplorationID, &f.Revision, &f.GoalID, &f.FactID, &f.Conclusion, &f.Reason, &f.Correction, &f.Operator, &f.CandidateID, &f.CreatedAt, &f.RecallUseID, &f.AttemptID)
	return &f, err
}

func recordKnowledgeFeedback(ctx context.Context, tx *sql.Tx, in KnowledgeFeedbackInput) (*KnowledgeFeedback, error) {
	switch in.Kind {
	case "recalled", "cited", "expired", "conflict", "correction":
	default:
		return nil, ErrKnowledge
	}
	if in.ProjectID <= 0 || in.VersionID <= 0 {
		return nil, ErrKnowledge
	}
	if in.Kind == "cited" && strings.TrimSpace(in.Conclusion) == "" && in.FactID == 0 && in.GoalID == 0 {
		return nil, ErrKnowledge
	}
	if len(in.Conclusion) > 4000 || len(in.Reason) > 2000 || len(in.Correction) > 4000 {
		return nil, ErrKnowledge
	}
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.knowledge_versions WHERE project_id=$1 AND id=$2)
 AND ($3::bigint=0 OR EXISTS(SELECT FROM public.explorations WHERE project_id=$1 AND id=$3))
 AND ($4::bigint=0 OR EXISTS(SELECT FROM public.research_series WHERE project_id=$1 AND id=$4))
 AND ($5::bigint=0 OR EXISTS(SELECT FROM public.research_periods WHERE project_id=$1 AND id=$5 AND ($4=0 OR series_id=$4) AND ($3=0 OR exploration_id=$3)))`,
		in.ProjectID, in.VersionID, in.ExplorationID, in.SeriesID, in.PeriodID).Scan(&valid)
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, ErrKnowledge
	}
	// Repeated agent calls for the same fact and decision are idempotent.
	if in.RecallUseID > 0 {
		row, err := scanKnowledgeFeedback(tx.QueryRowContext(ctx, `SELECT `+feedbackFields+` FROM public.knowledge_feedback WHERE project_id=$1 AND version_id=$2 AND exploration_id=$3 AND revision=$4 AND fact_id=$5 AND kind=$6 AND coalesce(attempt_id,0)=$7 AND recall_use_id IS NOT NULL
 AND ($6='cited' OR (correction=$8 AND (candidate_id IS NULL OR EXISTS(SELECT FROM public.knowledge_versions v WHERE v.id=knowledge_feedback.candidate_id AND v.project_id=$1 AND v.state<>'rejected'))))
 ORDER BY id LIMIT 1`, in.ProjectID, in.VersionID, in.ExplorationID, in.Revision, in.FactID, in.Kind, in.AttemptID, in.Correction))
		if err == nil {
			return row, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	var candidate any
	if in.Kind == "correction" || in.Kind == "conflict" {
		id, err := proposeKnowledgeCandidate(ctx, tx, in)
		if err != nil {
			return nil, err
		}
		candidate = id
	}
	return scanKnowledgeFeedback(tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_feedback(project_id,version_id,kind,series_id,period_id,exploration_id,revision,goal_id,fact_id,conclusion,reason,correction,operator,candidate_id,recall_use_id,attempt_id)
 VALUES($1,$2,$3,NULLIF($4,0),NULLIF($5,0),NULLIF($6,0),NULLIF($7,0),NULLIF($8,0),NULLIF($9,0),$10,$11,$12,$13,$14,NULLIF($15,0),NULLIF($16,0)) RETURNING `+feedbackFields,
		in.ProjectID, in.VersionID, in.Kind, in.SeriesID, in.PeriodID, in.ExplorationID, in.Revision, in.GoalID, in.FactID,
		utf8Clean(in.Conclusion), utf8Clean(in.Reason), utf8Clean(in.Correction), utf8Clean(in.Operator), candidate, in.RecallUseID, in.AttemptID))
}

// AgentKnowledgeFeedback establishes attribution from the server's execution
// context. An observed, same-revision fact and a recall in the same role and
// attempt are required. The fact must cite at least one successful receipt.
func (s *AegissStore) AgentKnowledgeFeedback(ctx context.Context, in KnowledgeFeedbackInput) (*KnowledgeFeedback, error) {
	if in.Kind == "" {
		in.Kind = "cited"
	}
	if in.Kind != "cited" && in.Kind != "correction" && in.Kind != "conflict" {
		return nil, ErrKnowledge
	}
	if in.FactID <= 0 || strings.TrimSpace(in.Conclusion) == "" || in.Kind != "cited" && strings.TrimSpace(in.Correction) == "" {
		return nil, ErrKnowledge
	}
	in.Revision, in.AttemptID = ExecutionRevision(ctx), ExecutionAttempt(ctx)
	if in.Revision <= 0 || in.ExplorationID <= 0 || in.Operator == "" || strings.HasPrefix(in.Operator, "worker") && in.AttemptID == 0 {
		return nil, ErrKnowledge
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockFeedbackProject(ctx, tx, in.ProjectID); err != nil {
		return nil, err
	}
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT u.id,p.series_id,p.id,k.status='active'
 FROM public.explorations e JOIN public.research_periods p ON p.project_id=e.project_id AND p.exploration_id=e.id
 JOIN public.knowledge_uses u ON u.project_id=e.project_id AND u.exploration_id=e.id AND u.revision=e.revision
 JOIN public.knowledge_live k ON k.project_id=u.project_id AND k.id=u.version_id
 JOIN public.knowledge_versions v ON v.project_id=k.project_id AND v.id=k.id
 WHERE e.project_id=$1 AND e.id=$2 AND e.revision=$3 AND e.status='open'
 AND u.version_id=$4 AND u.role=$5 AND coalesce(u.attempt_id,0)=$6
 AND coalesce((SELECT recall FROM public.knowledge_settings WHERE project_id=e.project_id),true)
 ORDER BY u.id DESC LIMIT 1 FOR SHARE OF e,v`,
		in.ProjectID, in.ExplorationID, in.Revision, in.VersionID, in.Operator, in.AttemptID).Scan(&in.RecallUseID, &in.SeriesID, &in.PeriodID, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("no matching recall in this task revision, role and attempt; use a memory returned to this agent")
	}
	if err != nil {
		return nil, err
	}
	var hasReceipt bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.execution_receipts r
 WHERE r.exploration_id=n.exploration_id AND r.revision=n.revision AND r.attempt_id=a.id AND r.state='ok'
 AND coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(r.id))
 FROM public.exploration_nodes n JOIN public.exploration_attempts a ON a.exploration_id=n.exploration_id AND a.revision=n.revision AND a.id=n.attempt_id
 WHERE n.exploration_id=$1 AND n.revision=$2 AND n.id=$3
 AND (CASE WHEN $4::bigint>0 THEN a.id=$4 AND a.state='running' ELSE a.state='done' END)
 AND n.kind='fact' AND n.state='confirmed' AND coalesce(n.payload->>'confidence','observed')='observed'
 AND btrim(coalesce(n.payload->>'evidence',''))<>''
 AND ($5::bigint=0 OR EXISTS(SELECT FROM public.exploration_nodes g WHERE g.exploration_id=n.exploration_id AND g.revision=n.revision AND g.id=$5 AND g.kind='goal'))
 FOR SHARE OF n,a`, in.ExplorationID, in.Revision, in.FactID, in.AttemptID, in.GoalID).Scan(&hasReceipt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("fact_id must identify a confirmed observed fact in this attempt (planner: a completed worker attempt)")
	}
	if err != nil {
		return nil, err
	}
	if !hasReceipt {
		return nil, errors.New("fact has no successful structured receipt_ids; call record_fact again with its actual receipt_ids array and cite the returned fact_id")
	}
	if in.Kind == "cited" && !active {
		return nil, errors.New("memory is no longer active; record a conflict or correction if supported by evidence")
	}
	in.ObservedFact = true
	row, err := recordKnowledgeFeedback(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	return row, tx.Commit()
}

func (s *AegissStore) KnowledgeFeedback(ctx context.Context, project, version, before int64) ([]KnowledgeFeedback, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+feedbackFields+`
 FROM public.knowledge_feedback WHERE project_id=$1 AND ($2::bigint=0 OR version_id=$2) AND ($3::bigint=0 OR id<$3)
 ORDER BY id DESC LIMIT 50`, project, version, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KnowledgeFeedback{}
	for rows.Next() {
		row, err := scanKnowledgeFeedback(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (s *AegissStore) CiteKnowledge(ctx context.Context, in KnowledgeFeedbackInput) (*KnowledgeFeedback, error) {
	in.Kind = "cited"
	var state string
	var expires sql.NullTime
	if err := s.pool.QueryRowContext(ctx, `SELECT state, expires_at FROM public.knowledge_versions WHERE project_id=$1 AND id=$2`, in.ProjectID, in.VersionID).Scan(&state, &expires); err != nil {
		return nil, err
	}
	if state != "verified" {
		return nil, ErrKnowledge
	}
	fb, err := s.RecordKnowledgeFeedback(ctx, in)
	if err != nil {
		return nil, err
	}
	if expires.Valid && !expires.Time.After(time.Now()) {
		expired := in
		expired.Kind = "expired"
		expired.Reason = firstNonEmpty(in.Reason, "knowledge is past its validity window")
		_, _ = s.RecordKnowledgeFeedback(ctx, expired)
	}
	return fb, nil
}

func proposeKnowledgeCandidate(ctx context.Context, tx *sql.Tx, in KnowledgeFeedbackInput) (int64, error) {
	body := strings.TrimSpace(firstNonEmpty(in.Correction, in.Reason))
	if body == "" {
		return 0, ErrKnowledge
	}
	var existing int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.knowledge_versions WHERE project_id=$1 AND correction_of=$2 AND state='pending'`, in.ProjectID, in.VersionID).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var f KnowledgeForm
	var node, version int64
	var subject, object sql.NullInt64
	var scope, sources, aliases, objectAliases, distinctNames, objectDistinctNames []byte
	err = tx.QueryRowContext(ctx, `SELECT k.kind,k.subject,k.predicate,coalesce(k.object_kind,''),coalesce(k.object,''),k.category,k.applies,k.evidence,k.starts_at,k.expires_at,
 coalesce(k.source_task,0),coalesce(k.artifact_id,0),coalesce(k.source_node,0),v.version,k.subject_id,k.object_id,to_jsonb(v.aliases),to_jsonb(v.object_aliases),to_jsonb(v.distinct_names),to_jsonb(v.object_distinct_names),k.scope,v.extraction_sources
 FROM public.knowledge_live k JOIN public.knowledge_versions v ON v.id=k.id WHERE k.project_id=$1 AND k.id=$2 AND k.state='verified' FOR SHARE OF v`, in.ProjectID, in.VersionID).
		Scan(&f.Kind, &f.Subject, &f.Predicate, &f.ObjectKind, &f.Object, &f.Category, &f.Applies, &f.Evidence, &f.StartsAt, &f.ExpiresAt, &f.SourceTask, &f.Artifact, &node, &version, &subject, &object, &aliases, &objectAliases, &distinctNames, &objectDistinctNames, &scope, &sources)
	if err != nil {
		return 0, err
	}
	if err = json.Unmarshal(scope, &f.Scope); err != nil {
		return 0, err
	}
	for _, entry := range []struct {
		raw    []byte
		target *[]string
	}{{aliases, &f.Aliases}, {objectAliases, &f.ObjectAliases}, {distinctNames, &f.DistinctNames}, {objectDistinctNames, &f.ObjectDistinctNames}} {
		if err = json.Unmarshal(entry.raw, entry.target); err != nil {
			return 0, err
		}
	}
	if node > 0 && len(sources) == 0 {
		var revision int64
		if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.exploration_nodes WHERE exploration_id=$1 AND id=$2`, f.SourceTask, node).Scan(&revision); err != nil {
			return 0, err
		}
		sources, _ = json.Marshal([]ExtractionSource{{Kind: "fact", ID: node, Revision: revision}})
	}
	f.Body = body
	f.Evidence = firstNonEmpty(strings.TrimSpace(in.Reason), strings.TrimSpace(in.Conclusion), f.Evidence)
	f.Body = excerpt(f.Body, 1600)
	f.Evidence = excerpt(f.Evidence, 800)
	if in.ObservedFact {
		// The new evidence belongs to the correction task. The previous version
		// remains the provenance of the original claim.
		f.SourceTask, f.Artifact, node = in.ExplorationID, 0, 0
		sources, _ = json.Marshal([]ExtractionSource{{Kind: "fact", ID: in.FactID, Revision: in.Revision}})
		var evidence string
		if err = tx.QueryRowContext(ctx, `SELECT concat_ws(' — ',payload->>'summary',payload->>'evidence') FROM public.exploration_nodes WHERE id=$1 AND exploration_id=$2 AND revision=$3`, in.FactID, in.ExplorationID, in.Revision).Scan(&evidence); err != nil {
			return 0, err
		}
		f.Evidence = excerpt(evidence, 800)
	}
	if err = f.Normalize(nil); err != nil {
		return 0, err
	}
	draft, err := json.Marshal(f)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions(project_id,correction_of,version,subject_id,object_id,predicate,category,body,applies,evidence,source_task,artifact_id,state,extraction_sources,extraction_draft,aliases,object_aliases,distinct_names,object_distinct_names,scope,starts_at,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11::bigint,0),NULLIF($12::bigint,0),'pending',$13,$14,$15,$16,$17,$18,$19,$20,$21) RETURNING id`,
		in.ProjectID, in.VersionID, version+1, subject, object, f.Predicate, f.Category, f.Body, f.Applies, f.Evidence, f.SourceTask, f.Artifact, sources, draft, f.Aliases, f.ObjectAliases, f.DistinctNames, f.ObjectDistinctNames, scope, f.StartsAt, f.ExpiresAt).Scan(&id)
	return id, err
}

func correctionSources(ctx context.Context, tx *sql.Tx, project, candidate, task int64, original []byte) ([]byte, error) {
	var additional []byte
	err := tx.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(DISTINCT jsonb_build_object('kind','fact','id',n.id,'revision',n.revision)), '[]')
 FROM public.knowledge_feedback f
 JOIN public.knowledge_uses u ON u.id=f.recall_use_id AND u.project_id=f.project_id AND u.version_id=f.version_id AND u.exploration_id=f.exploration_id AND u.revision=f.revision
 JOIN public.exploration_nodes n ON n.id=f.fact_id AND n.exploration_id=f.exploration_id AND n.revision=f.revision AND n.kind='fact' AND n.state='confirmed'
 JOIN public.exploration_attempts a ON a.id=n.attempt_id AND a.exploration_id=n.exploration_id AND a.revision=n.revision AND a.state='done'
 WHERE f.project_id=$1 AND f.candidate_id=$2 AND f.exploration_id=$3 AND f.kind IN ('correction','conflict')
 AND coalesce(n.payload->>'confidence','observed')='observed' AND EXISTS(SELECT FROM public.execution_receipts r
 WHERE r.exploration_id=n.exploration_id AND r.revision=n.revision AND r.attempt_id=a.id AND r.state='ok'
 AND coalesce(n.payload->'receipt_ids','[]'::jsonb) @> jsonb_build_array(r.id))`, project, candidate, task).Scan(&additional)
	if err != nil {
		return nil, err
	}
	var refs, more []ExtractionSource
	if len(original) > 0 {
		if err = json.Unmarshal(original, &refs); err != nil {
			return nil, err
		}
	}
	if err = json.Unmarshal(additional, &more); err != nil {
		return nil, err
	}
	for _, ref := range more {
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return original, nil
	}
	return json.Marshal(refs)
}

func (s *AegissStore) RecordRecallFeedback(ctx context.Context, project, version, exploration int64, reason string) {
	_, _ = s.RecordKnowledgeFeedback(ctx, KnowledgeFeedbackInput{ProjectID: project, VersionID: version, Kind: "recalled", ExplorationID: exploration, Reason: reason})
}

func (s *AegissStore) KnowledgeCitations(ctx context.Context, project, exploration int64) (json.RawMessage, error) {
	var out json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT coalesce(json_agg(x ORDER BY id DESC),'[]') FROM (
 SELECT id,version_id,kind,conclusion,reason,created_at FROM public.knowledge_feedback
 WHERE project_id=$1 AND exploration_id=$2 AND kind='cited' ORDER BY id DESC LIMIT 50) x`, project, exploration).Scan(&out)
	return out, err
}
