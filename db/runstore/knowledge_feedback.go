package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
}

func (s *AegissStore) RecordKnowledgeFeedback(ctx context.Context, in KnowledgeFeedbackInput) (*KnowledgeFeedback, error) {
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
	var candidate any
	if in.Kind == "correction" || in.Kind == "conflict" {
		id, err := s.proposeKnowledgeCandidate(ctx, in)
		if err != nil {
			return nil, err
		}
		candidate = id
	}
	var row KnowledgeFeedback
	err := s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_feedback(project_id,version_id,kind,series_id,period_id,exploration_id,revision,goal_id,fact_id,conclusion,reason,correction,operator,candidate_id)
 VALUES($1,$2,$3,NULLIF($4,0),NULLIF($5,0),NULLIF($6,0),NULLIF($7,0),NULLIF($8,0),NULLIF($9,0),$10,$11,$12,$13,$14)
 RETURNING id,project_id,version_id,kind,series_id,period_id,exploration_id,revision,goal_id,fact_id,conclusion,reason,correction,operator,candidate_id,created_at`,
		in.ProjectID, in.VersionID, in.Kind, in.SeriesID, in.PeriodID, in.ExplorationID, in.Revision, in.GoalID, in.FactID,
		utf8Clean(in.Conclusion), utf8Clean(in.Reason), utf8Clean(in.Correction), utf8Clean(in.Operator), candidate).
		Scan(&row.ID, &row.ProjectID, &row.VersionID, &row.Kind, &row.SeriesID, &row.PeriodID, &row.ExplorationID, &row.Revision, &row.GoalID, &row.FactID, &row.Conclusion, &row.Reason, &row.Correction, &row.Operator, &row.CandidateID, &row.CreatedAt)
	return &row, err
}

func (s *AegissStore) KnowledgeFeedback(ctx context.Context, project, version, before int64) ([]KnowledgeFeedback, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,project_id,version_id,kind,series_id,period_id,exploration_id,revision,goal_id,fact_id,conclusion,reason,correction,operator,candidate_id,created_at
 FROM public.knowledge_feedback WHERE project_id=$1 AND ($2::bigint=0 OR version_id=$2) AND ($3::bigint=0 OR id<$3)
 ORDER BY id DESC LIMIT 50`, project, version, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KnowledgeFeedback{}
	for rows.Next() {
		var row KnowledgeFeedback
		if err = rows.Scan(&row.ID, &row.ProjectID, &row.VersionID, &row.Kind, &row.SeriesID, &row.PeriodID, &row.ExplorationID, &row.Revision, &row.GoalID, &row.FactID, &row.Conclusion, &row.Reason, &row.Correction, &row.Operator, &row.CandidateID, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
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

func (s *AegissStore) proposeKnowledgeCandidate(ctx context.Context, in KnowledgeFeedbackInput) (int64, error) {
	body := strings.TrimSpace(in.Correction)
	if body == "" {
		body = strings.TrimSpace(in.Reason)
	}
	if body == "" {
		return 0, ErrKnowledge
	}
	var category, evidence, applies, predicate string
	var subject, object, sourceTask, artifact sql.NullInt64
	var version int
	err := s.pool.QueryRowContext(ctx, `SELECT category,evidence,applies,predicate,subject_id,object_id,source_task,artifact_id,version
 FROM public.knowledge_versions WHERE project_id=$1 AND id=$2`, in.ProjectID, in.VersionID).
		Scan(&category, &evidence, &applies, &predicate, &subject, &object, &sourceTask, &artifact, &version)
	if err != nil {
		return 0, err
	}
	var existing int64
	err = s.pool.QueryRowContext(ctx, `SELECT id FROM public.knowledge_versions WHERE project_id=$1 AND prior=$2`, in.ProjectID, in.VersionID).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var id int64
	err = s.pool.QueryRowContext(ctx, `INSERT INTO public.knowledge_versions(project_id,prior,version,subject_id,object_id,predicate,category,body,applies,evidence,source_task,artifact_id,state)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending') RETURNING id`,
		in.ProjectID, in.VersionID, version+1, subject, object, predicate, category, utf8Clean(body), applies, firstNonEmpty(in.Reason, evidence, "user correction"), sourceTask, artifact).Scan(&id)
	return id, err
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
