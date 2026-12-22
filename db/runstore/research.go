package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type ResearchSeries struct {
	ID                int64     `json:"id"`
	ProjectID         int64     `json:"project_id"`
	Title             string    `json:"title"`
	Template          string    `json:"template"`
	BaselineVersionID *int64    `json:"baseline_version_id,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type ResearchPeriod struct {
	TaskStatus                string           `json:"task_status,omitempty"`
	TaskRevision              int64            `json:"task_revision,omitempty"`
	CurrentDependencies       []TaskDependency `json:"current_dependencies"`
	ID                        int64            `json:"id"`
	ProjectID                 int64            `json:"project_id"`
	SeriesID                  int64            `json:"series_id"`
	PeriodNo                  int              `json:"period_no"`
	ExplorationID             *int64           `json:"exploration_id,omitempty"`
	SourceExplorationID       *int64           `json:"source_exploration_id,omitempty"`
	SourceRevision            *int64           `json:"source_revision,omitempty"`
	SourceVersionID           *int64           `json:"source_version_id,omitempty"`
	SourceArtifactID          *int64           `json:"source_artifact_id,omitempty"`
	PreviousBaselineVersionID *int64           `json:"previous_baseline_version_id,omitempty"`
	FrozenInput               json.RawMessage  `json:"frozen_input"`
	FrozenDigest              string           `json:"frozen_digest"`
	ExtraRequirements         string           `json:"extra_requirements,omitempty"`
	RequestKey                string           `json:"request_key,omitempty"`
	Status                    string           `json:"status"`
	CreatedAt                 time.Time        `json:"created_at"`
}

type ResearchVersion struct {
	ID               int64           `json:"id"`
	ProjectID        int64           `json:"project_id"`
	SeriesID         int64           `json:"series_id"`
	PeriodID         int64           `json:"period_id"`
	ExplorationID    *int64          `json:"exploration_id,omitempty"`
	Revision         int64           `json:"revision"`
	SchemaVersion    int             `json:"schema_version"`
	Data             json.RawMessage `json:"data"`
	Report           string          `json:"report"`
	Digest           string          `json:"digest"`
	Status           string          `json:"status"`
	Validation       json.RawMessage `json:"validation"`
	BaselineBlockers json.RawMessage `json:"baseline_blockers"`
	CreatedAt        time.Time       `json:"created_at"`
	AcceptedAt       *time.Time      `json:"accepted_at,omitempty"`
	WithdrawnAt      *time.Time      `json:"withdrawn_at,omitempty"`
}

type ResearchBaselineEvent struct {
	ID                int64     `json:"id"`
	SeriesID          int64     `json:"series_id"`
	VersionID         int64     `json:"version_id"`
	PreviousVersionID *int64    `json:"previous_version_id,omitempty"`
	Action            string    `json:"action"`
	Operator          string    `json:"operator"`
	Reason            string    `json:"reason,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

type ResearchStart struct {
	EnableWhenReady   bool               `json:"enable_when_ready,omitempty"`
	Dependencies      []DependencyChoice `json:"dependencies,omitempty"`
	Inputs            *TaskFileBatch     `json:"-"`
	DraftTimezone     string             `json:"draft_timezone,omitempty"`
	Interval          *ResearchInterval  `json:"interval,omitempty"`
	Weekly            *ResearchWeek      `json:"weekly,omitempty"`
	ProjectID         int64
	Title             string
	Goal              string
	Description       string
	Scope             ResearchScope
	ExtraRequirements string
	MaxWorkers        int
	Paused            bool
	RequestKey        string
	Operator          string
}

type ResearchContinue struct {
	Inputs            *TaskFileBatch `json:"-"`
	ProjectID         int64
	SeriesID          int64
	VersionID         int64
	ArtifactID        int64
	ExplorationID     int64
	ExtraRequirements string
	AddProducts       []ResearchProductRef
	RemoveProducts    []ResearchProductRef
	MetricChanges     []ResearchMetricRef
	MaxWorkers        int
	Paused            bool
	RequestKey        string
	Operator          string
}

type FrozenResearchInput struct {
	Dependencies      []TaskDependency  `json:"dependencies,omitempty"`
	Interval          *ResearchInterval `json:"interval,omitempty"`
	Weekly            *ResearchWeek     `json:"weekly,omitempty"`
	SeriesID          int64             `json:"series_id"`
	PeriodNo          int               `json:"period_no"`
	Template          string            `json:"template"`
	Title             string            `json:"title"`
	SourceVersionID   int64             `json:"source_version_id,omitempty"`
	SourceTaskID      int64             `json:"source_task_id,omitempty"`
	SourceRevision    int64             `json:"source_revision,omitempty"`
	SourceArtifactID  int64             `json:"source_artifact_id,omitempty"`
	BaselineVersionID int64             `json:"baseline_version_id,omitempty"`
	CollectedAt       string            `json:"collected_at,omitempty"`
	Scope             ResearchScope     `json:"scope"`
	AllowedChanges    json.RawMessage   `json:"allowed_changes,omitempty"`
	ExtraRequirements string            `json:"extra_requirements,omitempty"`
	Previous          json.RawMessage   `json:"previous,omitempty"`
	LegacyNote        string            `json:"legacy_note,omitempty"`
}

func (s *AegissStore) CreateResearch(ctx context.Context, in ResearchStart) (*ResearchSeries, *ResearchPeriod, *Exploration, error) {
	if (in.EnableWhenReady && in.DraftTimezone == "") || in.ProjectID <= 0 || strings.TrimSpace(in.Title) == "" || len(in.Scope.Products) == 0 || len(in.Scope.Metrics) == 0 {
		return nil, nil, nil, ErrResearch
	}
	if err := validateScope(in.Scope); err != nil {
		return nil, nil, nil, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()
	if in.RequestKey != "" {
		if period, series, exp, err := lookupResearchRequest(ctx, tx, in.ProjectID, in.RequestKey, requestDigest(in)); err != nil || period != nil {
			return series, period, exp, err
		}
	}
	var series ResearchSeries
	if err = tx.QueryRowContext(ctx, `INSERT INTO public.research_series(project_id,title,template) VALUES($1,$2,$3)
 RETURNING id,project_id,title,template,baseline_version_id,created_at`, in.ProjectID, strings.TrimSpace(in.Title), ResearchTemplateV1).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt); err != nil {
		return nil, nil, nil, err
	}
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		goal = "完成本期竞品跟踪并提交结构化研究结果"
	}
	exp, err := insertResearchExploration(ctx, tx, in.ProjectID, in.Description, goal, in.MaxWorkers, in.Paused)
	if err != nil {
		return nil, nil, nil, err
	}
	deps, err := resolveDependencies(ctx, tx, in.ProjectID, in.Dependencies, false)
	if err != nil {
		return nil, nil, nil, err
	}
	if err = installTaskInputs(ctx, tx, exp, deps, in.Inputs); err != nil {
		return nil, nil, nil, err
	}
	frozen := FrozenResearchInput{Dependencies: deps, SeriesID: series.ID, PeriodNo: 1, Weekly: in.Weekly, Interval: in.Interval, Template: ResearchTemplateV1, Title: series.Title, Scope: in.Scope, ExtraRequirements: in.ExtraRequirements}
	period, err := insertResearchPeriod(ctx, tx, series, exp, frozen, nil, in.RequestKey, requestDigest(in), in.ExtraRequirements)
	if err != nil {
		return nil, nil, nil, err
	}
	if in.DraftTimezone != "" {
		cfg := initialResearchPlan(in)
		plan, err := saveResearchPlan(ctx, tx, ResearchPlan{Project: in.ProjectID, Series: series.ID, Config: cfg}, time.Now())
		if err == nil && in.EnableWhenReady {
			// The series and its first plan are new and invisible outside this transaction.
			_, err = tx.ExecContext(ctx, `UPDATE public.research_plans SET enabled=true,next_slot=NULL WHERE id=$1`, plan.ID)
		}
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return &series, period, exp, tx.Commit()
}

func (s *AegissStore) ContinueResearch(ctx context.Context, in ResearchContinue) (*ResearchSeries, *ResearchPeriod, *Exploration, error) {
	if in.ProjectID <= 0 || (in.VersionID <= 0 && in.ArtifactID <= 0 && in.ExplorationID <= 0) {
		return nil, nil, nil, ErrResearch
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()
	if in.RequestKey != "" {
		if period, series, exp, err := lookupResearchRequest(ctx, tx, in.ProjectID, in.RequestKey, requestDigest(in)); err != nil || period != nil {
			return series, period, exp, err
		}
	}
	frozen, series, sourceVersion, err := freezeContinueInput(ctx, tx, in)
	if err != nil {
		return nil, nil, nil, err
	}
	if series == nil || series.ID == 0 {
		series, err = insertLegacyResearchSeries(ctx, tx, in, &frozen)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	goal := fmt.Sprintf("继续研究「%s」第 %d 期，沿用已确认输入并核对本期变化", series.Title, frozen.PeriodNo)
	if in.ExtraRequirements != "" {
		goal += "。本期补充要求：" + in.ExtraRequirements
	}
	exp, err := insertResearchExploration(ctx, tx, in.ProjectID, "连续研究冻结输入，不得改用其他版本。", goal, in.MaxWorkers, in.Paused)
	if err != nil {
		return nil, nil, nil, err
	}
	if err = installTaskInputs(ctx, tx, exp, frozen.Dependencies, in.Inputs); err != nil {
		return nil, nil, nil, err
	}
	period, err := insertResearchPeriod(ctx, tx, *series, exp, frozen, sourceVersion, in.RequestKey, requestDigest(in), in.ExtraRequirements)
	if err != nil {
		return nil, nil, nil, err
	}
	return series, period, exp, tx.Commit()
}

func (s *AegissStore) RecheckResearchSource(ctx context.Context, project, periodID int64) error {
	var sourceVersion, artifact, exploration sql.NullInt64
	var frozen []byte
	err := s.pool.QueryRowContext(ctx, `SELECT source_version_id, source_artifact_id, source_exploration_id, frozen_input
 FROM public.research_periods WHERE project_id=$1 AND id=$2`, project, periodID).Scan(&sourceVersion, &artifact, &exploration, &frozen)
	if err != nil {
		return err
	}
	if sourceVersion.Valid {
		var status string
		var withdrawn sql.NullTime
		if err = s.pool.QueryRowContext(ctx, `SELECT status, withdrawn_at FROM public.research_versions WHERE project_id=$1 AND id=$2`, project, sourceVersion.Int64).Scan(&status, &withdrawn); err != nil {
			return err
		}
		if withdrawn.Valid || status == "withdrawn" || status == "rejected" || status == "failed" {
			return ErrResearchWithdrawn
		}
	}
	if artifact.Valid {
		var withdrawn sql.NullTime
		if err = s.pool.QueryRowContext(ctx, `SELECT withdrawn_at FROM public.domain_artifacts WHERE project_id=$1 AND id=$2`, project, artifact.Int64).Scan(&withdrawn); err != nil {
			return ErrResearchWithdrawn
		}
		if withdrawn.Valid {
			return ErrResearchWithdrawn
		}
	}
	if exploration.Valid {
		var status string
		var pid int64
		if err = s.pool.QueryRowContext(ctx, `SELECT project_id, status FROM public.explorations WHERE id=$1`, exploration.Int64).Scan(&pid, &status); err != nil || pid != project {
			return ErrResearch
		}
	}
	return nil
}

func (s *AegissStore) SubmitResearch(ctx context.Context, project, exploration int64, raw []byte) (*ResearchVersion, ResearchValidation, error) {
	return s.submitResearch(ctx, project, exploration, raw, nil)
}

// SubmitAgentResearch applies the tool contract without changing the public snapshot input format.
func (s *AegissStore) SubmitAgentResearch(ctx context.Context, project, exploration int64, raw []byte, repair int64) (*ResearchVersion, ResearchValidation, error) {
	return s.submitResearch(ctx, project, exploration, raw, &repair)
}

func (s *AegissStore) submitResearch(ctx context.Context, project, exploration int64, raw []byte, repair *int64) (*ResearchVersion, ResearchValidation, error) {
	period, series, exp, err := s.researchPeriodByTask(ctx, project, exploration)
	if err != nil {
		return nil, ResearchValidation{}, err
	}
	snap, err := decodeResearchSnapshot(raw)
	if err != nil {
		return nil, ResearchValidation{Issues: []ResearchIssue{{Code: "invalid_json", Message: err.Error()}}}, err
	}
	snap.SeriesID, snap.PeriodNo = series.ID, period.PeriodNo
	var extra []ResearchIssue
	if repair != nil {
		if rev := ExecutionRevision(ctx); rev != 0 && rev != exp.Revision {
			return nil, ResearchValidation{}, ErrResearchConflict
		}
		extra, err = s.prepareAgentResearch(ctx, period, exp, &snap, *repair)
		if err != nil {
			return nil, ResearchValidation{}, err
		}
	}
	validation := ValidateResearchSnapshot(snap, exp.ID, exp.Revision)
	if len(extra) > 0 {
		validation.OK = false
		validation.Issues = append(validation.Issues, extra...)
	}
	// Agent submissions already checked all receipt IDs in one current-revision query.
	if repair == nil {
		if err = s.verifyResearchEvidence(ctx, period, exp, snap, &validation); err != nil {
			return nil, validation, err
		}
	}
	var previous *ResearchSnapshot
	var prevID int64
	if period.PreviousBaselineVersionID != nil {
		if prev, err := s.ResearchVersion(ctx, project, *period.PreviousBaselineVersionID); err == nil {
			var decoded ResearchSnapshot
			_ = json.Unmarshal(prev.Data, &decoded)
			previous = &decoded
			prevID = prev.ID
		}
	}
	var diff *ResearchDiff
	if previous != nil {
		d := DiffResearch(*previous, snap, prevID, 0)
		diff = &d
	}
	report := RenderResearchReport(snap, diff)
	data, _ := json.Marshal(snap)
	if len(data) > maxResearchJSON || len(report) > maxResearchJSON {
		return nil, ResearchValidation{Issues: []ResearchIssue{{Code: "too_large", Message: "Shorten the snapshot and report to 256 KiB each"}}}, ErrResearch
	}
	valRaw, _ := json.Marshal(validation)
	blockers, _ := json.Marshal(append(validation.Gaps, validation.Issues...))
	status := "validated"
	if !validation.OK {
		status = "draft"
	}
	var version ResearchVersion
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, validation, err
	}
	defer tx.Rollback()
	if repair != nil {
		// Serialize against revisions, other repairs and settlement. Read the head
		// in a new statement after obtaining the task lock (READ COMMITTED).
		var locked int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE project_id=$1 AND id=$2 AND revision=$3 AND status='open' FOR UPDATE`, project, exp.ID, exp.Revision).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, validation, ErrResearchConflict
		}
		if err != nil {
			return nil, validation, err
		}
		if *repair != 0 {
			var current bool
			err = tx.QueryRowContext(ctx, `SELECT id=$2 AND status='draft' AND withdrawn_at IS NULL FROM public.research_versions WHERE period_id=$1 ORDER BY id DESC LIMIT 1 FOR SHARE`, period.ID, *repair).Scan(&current)
			if err != nil {
				return nil, validation, err
			}
			if !current {
				return nil, validation, ErrResearchConflict
			}
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.research_versions(project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,input_dependencies)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,e.dependencies
 FROM public.explorations e WHERE e.id=$4 AND e.revision=$5 AND
 (e.status='open' OR NOT EXISTS(SELECT FROM public.research_fires WHERE exploration_id=e.id))
 FOR UPDATE OF e
 RETURNING id,project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,created_at,accepted_at,withdrawn_at`,
		project, series.ID, period.ID, exp.ID, exp.Revision, snap.SchemaVersion, data, report, researchDigest(data), status, valRaw, blockers).
		Scan(&version.ID, &version.ProjectID, &version.SeriesID, &version.PeriodID, &version.ExplorationID, &version.Revision, &version.SchemaVersion, &version.Data, &version.Report, &version.Digest, &version.Status, &version.Validation, &version.BaselineBlockers, &version.CreatedAt, &version.AcceptedAt, &version.WithdrawnAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, validation, ErrResearchConflict
	}
	if err != nil {
		return nil, validation, err
	}
	if err = tx.Commit(); err != nil {
		return nil, validation, err
	}
	return &version, validation, nil
}

// Only the result sealed by the final evidence check can be accepted.
// A pinned input can differ from the series head at dispatch.
const scheduledResultGuard = `NOT EXISTS (
 SELECT FROM public.explorations x WHERE x.id=v.exploration_id AND (x.revision<>v.revision OR x.status<>'achieved')
 ) AND NOT EXISTS (
 SELECT FROM public.research_fires f
 LEFT JOIN public.explorations e ON e.id=f.exploration_id
 LEFT JOIN public.research_versions src ON src.id=f.source_version_id
 WHERE f.period_id=v.period_id AND (
  f.result_version_id IS DISTINCT FROM v.id OR e.revision IS DISTINCT FROM v.revision
  OR e.status IS DISTINCT FROM 'achieved' OR src.status IS DISTINCT FROM 'confirmed' OR src.withdrawn_at IS NOT NULL
  OR EXISTS(SELECT FROM public.approval_requests a WHERE a.exploration_id=e.id AND a.status='pending')
 ))`

func (s *AegissStore) AcceptResearchVersion(ctx context.Context, project, versionID int64) (*ResearchVersion, error) {
	v, err := s.ResearchVersion(ctx, project, versionID)
	if err != nil {
		return nil, err
	}
	if v.Status != "validated" && v.Status != "accepted" {
		return nil, ErrResearch
	}
	if v.ExplorationID != nil {
		exp, err := s.GetExploration(ctx, *v.ExplorationID)
		if err != nil || exp == nil || exp.ProjectID != project {
			return nil, ErrResearch
		}
		if exp.Status != "achieved" {
			return nil, fmt.Errorf("%w: task is %s", ErrResearch, exp.Status)
		}
	}
	res, err := s.pool.ExecContext(ctx, `UPDATE public.research_versions v SET status='accepted', accepted_at=coalesce(accepted_at, clock_timestamp())
 WHERE project_id=$1 AND id=$2 AND status IN ('validated','accepted') AND `+scheduledResultGuard, project, versionID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrResearchConflict
	}
	return s.ResearchVersion(ctx, project, versionID)
}

func (s *AegissStore) ConfirmResearchBaseline(ctx context.Context, project, seriesID, versionID int64, expectedPrev *int64, operator, reason string) (*ResearchSeries, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var series ResearchSeries
	if err = tx.QueryRowContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, seriesID).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt); err != nil {
		return nil, err
	}
	if series.BaselineVersionID != nil && *series.BaselineVersionID == versionID {
		return &series, tx.Commit()
	}
	if expectedPrev == nil && series.BaselineVersionID != nil || expectedPrev != nil && (series.BaselineVersionID == nil || *series.BaselineVersionID != *expectedPrev) {
		return &series, ErrResearchConflict
	}
	var status string
	var blockers []byte
	var exploration sql.NullInt64
	var withdrawn sql.NullTime
	if err = tx.QueryRowContext(ctx, `SELECT status, baseline_blockers, exploration_id, withdrawn_at FROM public.research_versions WHERE project_id=$1 AND series_id=$2 AND id=$3 FOR UPDATE`, project, seriesID, versionID).
		Scan(&status, &blockers, &exploration, &withdrawn); err != nil {
		return nil, err
	}
	if withdrawn.Valid || status == "withdrawn" || status == "rejected" || status == "failed" || status == "draft" {
		return &series, fmt.Errorf("%w: version cannot become baseline", ErrResearch)
	}
	if status != "accepted" && status != "confirmed" {
		return &series, fmt.Errorf("%w: version is not accepted", ErrResearch)
	}
	var eligible bool
	if err = tx.QueryRowContext(ctx, `SELECT `+scheduledResultGuard+` AND NOT EXISTS(
 SELECT FROM public.research_fires f WHERE f.period_id=v.period_id AND f.baseline_at_start IS DISTINCT FROM $2::bigint)
 FROM public.research_versions v WHERE v.id=$1`, versionID, series.BaselineVersionID).Scan(&eligible); err != nil {
		return nil, err
	}
	if !eligible {
		return &series, ErrResearchConflict
	}
	var gaps []ResearchIssue
	_ = json.Unmarshal(blockers, &gaps)
	if len(gaps) > 0 {
		return &series, fmt.Errorf("%w: required evidence is incomplete", ErrResearch)
	}
	if exploration.Valid {
		var taskStatus string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM public.explorations WHERE id=$1 AND project_id=$2`, exploration.Int64, project).Scan(&taskStatus); err != nil {
			return nil, err
		}
		if taskStatus != "achieved" {
			return &series, fmt.Errorf("%w: source task is %s", ErrResearch, taskStatus)
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_series SET baseline_version_id=$3 WHERE project_id=$1 AND id=$2`, project, seriesID, versionID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_versions SET status='confirmed' WHERE id=$1`, versionID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.research_baseline_events(project_id,series_id,version_id,previous_version_id,action,operator,reason)
 VALUES($1,$2,$3,$4,'confirm',$5,$6) ON CONFLICT (series_id, version_id) WHERE action='confirm' DO NOTHING`, project, seriesID, versionID, series.BaselineVersionID, operator, reason); err != nil {
		return nil, err
	}
	if series.BaselineVersionID == nil {
		if err = anchorWaitingPlans(ctx, tx, project, seriesID, time.Now()); err != nil {
			return nil, err
		}
	}
	series.BaselineVersionID = &versionID
	return &series, tx.Commit()
}

func (s *AegissStore) RejectResearchBaseline(ctx context.Context, project, seriesID, versionID int64, operator, reason string, rework bool) error {
	action := "reject"
	status := "rejected"
	if rework {
		action, status = "rework", "rejected"
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_versions SET status=$4 WHERE project_id=$1 AND series_id=$2 AND id=$3 AND status IN ('draft','validated','accepted')`, project, seriesID, versionID, status); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.research_baseline_events(project_id,series_id,version_id,previous_version_id,action,operator,reason)
 SELECT $1,$2,$3,baseline_version_id,$4,$5,$6 FROM public.research_series WHERE project_id=$1 AND id=$2`, project, seriesID, versionID, action, operator, reason)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) ResearchSeries(ctx context.Context, project, id int64) (*ResearchSeries, error) {
	var series ResearchSeries
	err := s.pool.QueryRowContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE project_id=$1 AND id=$2`, project, id).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt)
	return &series, err
}

const (
	ResearchListDefaultPageSize = 10
	ResearchListMaxPageSize     = 50
)

func scanResearchSeries(scan func(...any) error, item *ResearchSeries) error {
	return scan(&item.ID, &item.ProjectID, &item.Title, &item.Template, &item.BaselineVersionID, &item.CreatedAt)
}

func collectResearchSeries(rows *sql.Rows) ([]ResearchSeries, error) {
	defer rows.Close()
	out := []ResearchSeries{}
	for rows.Next() {
		var item ResearchSeries
		if err := scanResearchSeries(rows.Scan, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *AegissStore) ListResearch(ctx context.Context, project int64) ([]ResearchSeries, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE project_id=$1 ORDER BY id DESC`, project)
	if err != nil {
		return nil, err
	}
	return collectResearchSeries(rows)
}

func (s *AegissStore) ListResearchPage(ctx context.Context, project int64, page, size int) ([]ResearchSeries, int, error) {
	if page < 0 {
		page = 0
	}
	if size <= 0 {
		size = ResearchListDefaultPageSize
	}
	if size > ResearchListMaxPageSize {
		size = ResearchListMaxPageSize
	}
	var total int
	if err := s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_series WHERE project_id=$1`, project).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE project_id=$1 ORDER BY id DESC LIMIT $2 OFFSET $3`, project, size, page*size)
	if err != nil {
		return nil, 0, err
	}
	items, err := collectResearchSeries(rows)
	return items, total, err
}

// DeleteResearchSeries removes one series, its periods, versions, baseline
// history and schedules. Linked ReAct tasks stay in the domain. Running tasks
// must be stopped first. Knowledge rows that cited a deleted version become
// invalid through the existing source check.
func (s *AegissStore) DeleteResearchSeries(ctx context.Context, project, seriesID int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.research_series WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, seriesID).Scan(&id); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id FROM public.research_periods p
 JOIN public.explorations e ON e.id=p.exploration_id
 WHERE p.project_id=$1 AND p.series_id=$2 AND e.status='open' ORDER BY e.id`, project, seriesID)
	if err != nil {
		return err
	}
	blockers := DeletionBlockers{}
	for rows.Next() {
		var task int64
		if err = rows.Scan(&task); err != nil {
			rows.Close()
			return err
		}
		blockers = append(blockers, DeletionBlocker{Task: task})
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(blockers) > 0 {
		return blockers
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_series SET baseline_version_id=NULL WHERE project_id=$1 AND id=$2`, project, seriesID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.research_baseline_events WHERE project_id=$1 AND series_id=$2`, project, seriesID); err != nil {
		return err
	}
	var feedbackPresent bool
	if err = tx.QueryRowContext(ctx, `SELECT to_regclass('public.knowledge_feedback') IS NOT NULL`).Scan(&feedbackPresent); err != nil {
		return err
	}
	if feedbackPresent {
		if _, err = tx.ExecContext(ctx, `UPDATE public.knowledge_feedback SET series_id=NULL, period_id=NULL WHERE project_id=$1 AND series_id=$2`, project, seriesID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_periods SET source_version_id=NULL, previous_baseline_version_id=NULL WHERE project_id=$1 AND series_id=$2`, project, seriesID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.research_versions WHERE project_id=$1 AND series_id=$2`, project, seriesID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.research_periods WHERE project_id=$1 AND series_id=$2`, project, seriesID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.research_series WHERE project_id=$1 AND id=$2`, project, seriesID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) ResearchVersions(ctx context.Context, project, series int64) ([]ResearchVersion, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,created_at,accepted_at,withdrawn_at
 FROM public.research_versions WHERE project_id=$1 AND series_id=$2 ORDER BY id`, project, series)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResearchVersion{}
	for rows.Next() {
		var v ResearchVersion
		if err = rows.Scan(&v.ID, &v.ProjectID, &v.SeriesID, &v.PeriodID, &v.ExplorationID, &v.Revision, &v.SchemaVersion, &v.Data, &v.Report, &v.Digest, &v.Status, &v.Validation, &v.BaselineBlockers, &v.CreatedAt, &v.AcceptedAt, &v.WithdrawnAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *AegissStore) ResearchPeriods(ctx context.Context, project, series int64) ([]ResearchPeriod, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT id,project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,coalesce(request_key,''),status,created_at,
 coalesce((SELECT e.status FROM public.explorations e WHERE e.id=p.exploration_id),''),
 coalesce((SELECT e.revision FROM public.explorations e WHERE e.id=p.exploration_id),0)
 FROM public.research_periods p WHERE project_id=$1 AND series_id=$2 ORDER BY period_no`, project, series)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResearchPeriod{}
	for rows.Next() {
		var p ResearchPeriod
		if err = rows.Scan(&p.ID, &p.ProjectID, &p.SeriesID, &p.PeriodNo, &p.ExplorationID, &p.SourceExplorationID, &p.SourceRevision, &p.SourceVersionID, &p.SourceArtifactID, &p.PreviousBaselineVersionID, &p.FrozenInput, &p.FrozenDigest, &p.ExtraRequirements, &p.RequestKey, &p.Status, &p.CreatedAt, &p.TaskStatus, &p.TaskRevision); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *AegissStore) ResearchVersion(ctx context.Context, project, id int64) (*ResearchVersion, error) {
	var v ResearchVersion
	err := s.pool.QueryRowContext(ctx, `SELECT id,project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,created_at,accepted_at,withdrawn_at
 FROM public.research_versions WHERE project_id=$1 AND id=$2`, project, id).
		Scan(&v.ID, &v.ProjectID, &v.SeriesID, &v.PeriodID, &v.ExplorationID, &v.Revision, &v.SchemaVersion, &v.Data, &v.Report, &v.Digest, &v.Status, &v.Validation, &v.BaselineBlockers, &v.CreatedAt, &v.AcceptedAt, &v.WithdrawnAt)
	return &v, err
}

func (s *AegissStore) LatestResearchVersion(ctx context.Context, project, period int64) (*ResearchVersion, error) {
	var id int64
	err := s.pool.QueryRowContext(ctx, `SELECT id FROM public.research_versions WHERE project_id=$1 AND period_id=$2 ORDER BY id DESC LIMIT 1`, project, period).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.ResearchVersion(ctx, project, id)
}

func (s *AegissStore) ResearchPeriodByTask(ctx context.Context, project, exploration int64) (*ResearchPeriod, error) {
	p, _, _, err := s.researchPeriodByTask(ctx, project, exploration)
	return p, err
}

func (s *AegissStore) DiffResearchVersions(ctx context.Context, project, fromID, toID int64) (ResearchDiff, error) {
	from, err := s.ResearchVersion(ctx, project, fromID)
	if err != nil {
		return ResearchDiff{}, err
	}
	to, err := s.ResearchVersion(ctx, project, toID)
	if err != nil {
		return ResearchDiff{}, err
	}
	if from.SeriesID != to.SeriesID {
		return ResearchDiff{}, ErrResearch
	}
	var a, b ResearchSnapshot
	if json.Unmarshal(from.Data, &a) != nil || json.Unmarshal(to.Data, &b) != nil {
		return ResearchDiff{}, ErrResearch
	}
	diff := DiffResearch(a, b, from.ID, to.ID)
	diff.Checks = b.Checks
	return diff, nil
}

func (s *AegissStore) ContinuePreview(ctx context.Context, project int64, in ResearchContinue) (FrozenResearchInput, error) {
	// freezeContinueInput locks source rows with FOR SHARE, which PostgreSQL rejects in a read-only transaction.
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return FrozenResearchInput{}, err
	}
	defer tx.Rollback()
	frozen, _, _, err := freezeContinueInput(ctx, tx, in)
	return frozen, err
}

func (s *AegissStore) researchPeriodByTask(ctx context.Context, project, exploration int64) (*ResearchPeriod, *ResearchSeries, *Exploration, error) {
	var period ResearchPeriod
	err := s.pool.QueryRowContext(ctx, `SELECT id,project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,coalesce(request_key,''),status,created_at
 FROM public.research_periods WHERE project_id=$1 AND exploration_id=$2`, project, exploration).
		Scan(&period.ID, &period.ProjectID, &period.SeriesID, &period.PeriodNo, &period.ExplorationID, &period.SourceExplorationID, &period.SourceRevision, &period.SourceVersionID, &period.SourceArtifactID, &period.PreviousBaselineVersionID, &period.FrozenInput, &period.FrozenDigest, &period.ExtraRequirements, &period.RequestKey, &period.Status, &period.CreatedAt)
	if err != nil {
		return nil, nil, nil, err
	}
	series, err := s.ResearchSeries(ctx, project, period.SeriesID)
	if err != nil {
		return nil, nil, nil, err
	}
	exp, err := s.GetExploration(ctx, exploration)
	if err != nil || exp == nil || exp.ProjectID != project {
		return nil, nil, nil, ErrResearch
	}
	period.TaskStatus, period.TaskRevision = exp.Status, exp.Revision
	period.CurrentDependencies = exp.Dependencies
	return &period, series, exp, nil
}

func (s *AegissStore) verifyResearchEvidence(ctx context.Context, period *ResearchPeriod, exp *Exploration, snap ResearchSnapshot, validation *ResearchValidation) error {
	graph := s.ExplorationGraph(exp.ID)
	var frozen FrozenResearchInput
	if period != nil {
		_ = json.Unmarshal(period.FrozenInput, &frozen)
	}
	sources := map[string]ResearchSourceRef{}
	for _, src := range frozen.Scope.Sources {
		sources[src.ID] = src
	}
	for i, p := range snap.Products {
		for j, m := range p.Metrics {
			if !needsCurrentEvidence(m) {
				continue
			}
			path := fmt.Sprintf("products[%d].metrics[%d]", i, j)
			if len(m.Evidence.ReceiptIDs) == 0 {
				continue
			}
			for _, id := range m.Evidence.ReceiptIDs {
				if err := checkResearchReceipt(ctx, graph, exp, id, m.Source.URL, false); err != nil {
					issue := ResearchIssue{Path: path + ".evidence", Code: "invalid_receipt", Message: err.Error()}
					if m.Required {
						validation.Gaps = append(validation.Gaps, issue)
						validation.OK = false
					} else {
						validation.Optional = append(validation.Optional, issue)
					}
				}
			}
		}
	}
	checked := map[string]bool{}
	for i, c := range snap.Checks {
		if c.ReceiptID == 0 {
			continue
		}
		if err := checkResearchReceipt(ctx, graph, exp, c.ReceiptID, sources[c.SourceID].URL, sources[c.SourceID].URL != ""); err != nil {
			validation.Issues = append(validation.Issues, ResearchIssue{Path: fmt.Sprintf("checks[%d]", i), Code: "invalid_receipt", Message: err.Error()})
			validation.OK = false
			continue
		}
		if c.Status == "ok" {
			checked[c.SourceID] = true
		}
	}
	for _, src := range frozen.Scope.Sources {
		if src.Required && !checked[src.ID] {
			validation.Issues = append(validation.Issues, ResearchIssue{Path: "checks", Code: "required_source", Message: "Provide a successful check and matching receipt for " + src.ID})
			validation.OK = false
		}
	}
	return nil
}

func checkResearchReceipt(ctx context.Context, graph *ExplorationStore, exp *Exploration, id int64, sourceURL string, requireFetch bool) error {
	var rec ExecutionReceipt
	var attemptState string
	err := graph.store.pool.QueryRowContext(ctx, `SELECT r.id,r.attempt_id,r.revision,r.tool,r.state,r.started_at,r.finished_at,r.target,r.request_target,r.digest,r.size_bytes,r.exit_code,r.http_status,a.state
 FROM public.execution_receipts r JOIN public.exploration_attempts a ON a.id=r.attempt_id
 WHERE r.exploration_id=$1 AND r.id=$2`, exp.ID, id).
		Scan(&rec.ID, &rec.Attempt, &rec.Revision, &rec.Tool, &rec.State, &rec.Started, &rec.Finished, &rec.Target, &rec.RequestTarget, &rec.Digest, &rec.Size, &rec.ExitCode, &rec.HTTPStatus, &attemptState)
	if err != nil {
		return errors.New("receipt does not belong to this task")
	}
	if rec.Revision != exp.Revision {
		return errors.New("receipt belongs to an old revision")
	}
	if rec.State != "ok" || attemptState != "done" {
		return errors.New("receipt is not from a successful current attempt")
	}
	if requireFetch {
		if rec.Tool != "WebFetch" || rec.HTTPStatus == nil || *rec.HTTPStatus < 200 || *rec.HTTPStatus >= 300 {
			return errors.New("required sources need a successful WebFetch receipt")
		}
	}
	if sourceURL != "" && rec.Tool == "WebFetch" && !researchReceiptMatchesURL(sourceURL, rec.Target, rec.RequestTarget) {
		return errors.New("receipt target does not match the declared source")
	}
	return nil
}

func validateScope(scope ResearchScope) error {
	if len(scope.Products) > maxResearchProducts || len(scope.Metrics) > maxResearchMetrics {
		return ErrResearch
	}
	seen := map[string]bool{}
	for _, p := range scope.Products {
		if !validResearchID(p.ID) || strings.TrimSpace(p.Name) == "" || seen[p.ID] {
			return ErrResearch
		}
		seen[p.ID] = true
	}
	seen = map[string]bool{}
	for _, m := range scope.Metrics {
		if !validResearchID(m.ID) || strings.TrimSpace(m.Name) == "" || seen[m.ID] {
			return ErrResearch
		}
		seen[m.ID] = true
	}
	seen = map[string]bool{}
	for _, src := range scope.Sources {
		if !validResearchID(src.ID) || seen[src.ID] {
			return ErrResearch
		}
		seen[src.ID] = true
		if src.URL != "" {
			u, err := url.Parse(src.URL)
			if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
				return ErrResearch
			}
		}
	}
	return nil
}

func insertResearchExploration(ctx context.Context, tx *sql.Tx, project int64, description, goal string, workers int, paused bool) (*Exploration, error) {
	if workers <= 0 {
		workers = 3
	}
	if workers > MaxExplorationWorkers {
		workers = MaxExplorationWorkers
	}
	status := "open"
	if paused {
		status = "paused"
	}
	exp, err := scanExploration(tx.QueryRowContext(ctx, `
		INSERT INTO public.explorations(project_id, description, goal, max_workers, deadline_unix, output_locale, status)
		VALUES ($1, $2, $3, $4, 0, '', $5)
		RETURNING `+expCols+`,0,0,0,0,0,0`, project, utf8Clean(description), utf8Clean(goal), workers, status))
	if err != nil {
		return nil, err
	}
	rootPayload, _ := json.Marshal(map[string]any{"summary": utf8Clean(goal)})
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id, kind, payload, state, origin) VALUES ($1, 'fact', $2::jsonb, 'origin', 'system')`, exp.ID, string(jsonbClean(rootPayload))); err != nil {
		return nil, err
	}
	return exp, nil
}

func insertResearchPeriod(ctx context.Context, tx *sql.Tx, series ResearchSeries, exp *Exploration, frozen FrozenResearchInput, source *ResearchVersion, key, digest, extra string) (*ResearchPeriod, error) {
	if err := freezeRequirements(ctx, tx, exp.ID, true); err != nil {
		return nil, err
	}
	raw, err := canonicalJSON(frozen)
	if err != nil {
		return nil, err
	}
	var sourceExp, sourceRev, sourceVer, sourceArt, prev any
	if frozen.SourceTaskID > 0 {
		sourceExp = frozen.SourceTaskID
	}
	if frozen.SourceRevision > 0 {
		sourceRev = frozen.SourceRevision
	}
	if source != nil {
		sourceVer = source.ID
	} else if frozen.SourceVersionID > 0 {
		sourceVer = frozen.SourceVersionID
	}
	if frozen.SourceArtifactID > 0 {
		sourceArt = frozen.SourceArtifactID
	}
	if frozen.BaselineVersionID > 0 {
		prev = frozen.BaselineVersionID
	}
	var period ResearchPeriod
	err = tx.QueryRowContext(ctx, `INSERT INTO public.research_periods(project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,request_key,request_digest,status)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,NULLIF($13,''),NULLIF($14,''),'created')
 RETURNING id,project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,coalesce(request_key,''),status,created_at`,
		series.ProjectID, series.ID, frozen.PeriodNo, exp.ID, sourceExp, sourceRev, sourceVer, sourceArt, prev, raw, researchDigest(raw), extra, key, digest).
		Scan(&period.ID, &period.ProjectID, &period.SeriesID, &period.PeriodNo, &period.ExplorationID, &period.SourceExplorationID, &period.SourceRevision, &period.SourceVersionID, &period.SourceArtifactID, &period.PreviousBaselineVersionID, &period.FrozenInput, &period.FrozenDigest, &period.ExtraRequirements, &period.RequestKey, &period.Status, &period.CreatedAt)
	exp.ResearchPeriod = period.PeriodNo
	return &period, err
}

func freezeContinueInput(ctx context.Context, tx *sql.Tx, in ResearchContinue) (FrozenResearchInput, *ResearchSeries, *ResearchVersion, error) {
	var version ResearchVersion
	var series ResearchSeries
	if in.ArtifactID > 0 {
		var withdrawn sql.NullTime
		var match sql.NullInt64
		var report bool
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT a.withdrawn_at,a.name,`+artifactResearchFields+` FROM public.domain_artifacts a WHERE a.project_id=$1 AND a.id=$2 FOR SHARE OF a`, in.ProjectID, in.ArtifactID).Scan(&withdrawn, &name, &match, &report); err != nil {
			return FrozenResearchInput{}, nil, nil, err
		}
		if withdrawn.Valid || (match.Valid && match.Int64 == 0) {
			return FrozenResearchInput{}, nil, nil, ErrResearchWithdrawn
		}
		if in.VersionID > 0 && in.VersionID != match.Int64 {
			return FrozenResearchInput{}, nil, nil, ErrResearch
		}
		if !match.Valid {
			if !report || in.SeriesID > 0 {
				return FrozenResearchInput{}, nil, nil, ErrResearch
			}
			deps, err := resolveDependencies(ctx, tx, in.ProjectID, []DependencyChoice{{ArtifactID: in.ArtifactID}}, false)
			if err != nil {
				return FrozenResearchInput{}, nil, nil, err
			}
			return FrozenResearchInput{Title: name, Template: ResearchTemplateV1, SourceArtifactID: in.ArtifactID, Dependencies: deps, ExtraRequirements: in.ExtraRequirements, LegacyNote: "将引用此报告并创建独立研究的第一期。请补录研究对象和关注内容，核实报告中的数据与来源。"}, nil, nil, nil
		}
		in.VersionID = match.Int64
	}
	switch {
	case in.VersionID > 0:
		if err := tx.QueryRowContext(ctx, `SELECT id,project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,created_at,accepted_at,withdrawn_at
 FROM public.research_versions WHERE project_id=$1 AND id=$2 FOR SHARE`, in.ProjectID, in.VersionID).
			Scan(&version.ID, &version.ProjectID, &version.SeriesID, &version.PeriodID, &version.ExplorationID, &version.Revision, &version.SchemaVersion, &version.Data, &version.Report, &version.Digest, &version.Status, &version.Validation, &version.BaselineBlockers, &version.CreatedAt, &version.AcceptedAt, &version.WithdrawnAt); err != nil {
			return FrozenResearchInput{}, nil, nil, err
		}
	case in.ExplorationID > 0:
		if err := tx.QueryRowContext(ctx, `SELECT v.id,v.project_id,v.series_id,v.period_id,v.exploration_id,v.revision,v.schema_version,v.data,v.report,v.digest,v.status,v.validation,v.baseline_blockers,v.created_at,v.accepted_at,v.withdrawn_at
 FROM public.research_versions v JOIN public.research_periods p ON p.id=v.period_id
 WHERE v.project_id=$1 AND p.exploration_id=$2 ORDER BY v.id DESC LIMIT 1`, in.ProjectID, in.ExplorationID).
			Scan(&version.ID, &version.ProjectID, &version.SeriesID, &version.PeriodID, &version.ExplorationID, &version.Revision, &version.SchemaVersion, &version.Data, &version.Report, &version.Digest, &version.Status, &version.Validation, &version.BaselineBlockers, &version.CreatedAt, &version.AcceptedAt, &version.WithdrawnAt); err != nil {
			frozen, series, version, legacyErr := legacyContinue(ctx, tx, in)
			return frozen, series, version, legacyErr
		}
	}
	if version.WithdrawnAt != nil || version.Status == "withdrawn" || version.Status == "rejected" || version.Status == "failed" || version.Status == "draft" {
		return FrozenResearchInput{}, nil, nil, ErrResearchWithdrawn
	}
	if in.SeriesID > 0 && in.SeriesID != version.SeriesID {
		return FrozenResearchInput{}, nil, nil, ErrResearch
	}
	if err := tx.QueryRowContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE project_id=$1 AND id=$2 FOR SHARE`, in.ProjectID, version.SeriesID).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt); err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	var periodNo int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(period_no),0)+1 FROM public.research_periods WHERE series_id=$1`, series.ID).Scan(&periodNo); err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	var snap ResearchSnapshot
	_ = json.Unmarshal(version.Data, &snap)
	scope := scopeFromSnapshot(snap)
	scope = applyScopeChanges(scope, in)
	allowed, _ := json.Marshal(map[string]any{"add_products": in.AddProducts, "remove_products": in.RemoveProducts, "metric_changes": in.MetricChanges})
	deps, err := inheritedDependencies(ctx, tx, in.ProjectID, version.ID)
	if err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	frozen := FrozenResearchInput{
		Dependencies: deps,
		SeriesID:     series.ID, PeriodNo: periodNo, Template: series.Template, Title: series.Title,
		SourceVersionID: version.ID, SourceRevision: version.Revision, Scope: scope, AllowedChanges: allowed,
		ExtraRequirements: in.ExtraRequirements, Previous: version.Data, CollectedAt: snap.CollectedAt,
	}
	if version.ExplorationID != nil {
		frozen.SourceTaskID = *version.ExplorationID
	}
	if series.BaselineVersionID != nil {
		frozen.BaselineVersionID = *series.BaselineVersionID
	}
	if in.ArtifactID > 0 {
		frozen.SourceArtifactID = in.ArtifactID
	}
	return frozen, &series, &version, nil
}

func legacyContinue(ctx context.Context, tx *sql.Tx, in ResearchContinue) (FrozenResearchInput, *ResearchSeries, *ResearchVersion, error) {
	var project int64
	var status, goal string
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT project_id,status,goal,revision FROM public.explorations WHERE id=$1`, in.ExplorationID).Scan(&project, &status, &goal, &revision); err != nil || project != in.ProjectID {
		return FrozenResearchInput{}, nil, nil, ErrResearch
	}
	return FrozenResearchInput{
		Template: ResearchTemplateV1, SourceTaskID: in.ExplorationID, SourceRevision: revision, ExtraRequirements: in.ExtraRequirements,
		LegacyNote: "旧任务缺乏结构化数据。可用范围为历史报告引用；产品、指标、单位和来源需要补录或核实，不能把推测数据标为已核实。",
		Title:      goal,
	}, &ResearchSeries{ProjectID: in.ProjectID, Title: goal, Template: ResearchTemplateV1}, nil, nil
}

func scopeFromSnapshot(snap ResearchSnapshot) ResearchScope {
	scope := ResearchScope{}
	seenM := map[string]bool{}
	seenS := map[string]bool{}
	for _, p := range snap.Products {
		if p.Status == "removed" {
			continue
		}
		scope.Products = append(scope.Products, ResearchProductRef{ID: p.ID, Name: p.Name})
		for _, m := range p.Metrics {
			if !seenM[m.ID] {
				scope.Metrics = append(scope.Metrics, ResearchMetricRef{ID: m.ID, Name: m.Name})
				seenM[m.ID] = true
			}
			if m.Source.ID != "" && !seenS[m.Source.ID] {
				scope.Sources = append(scope.Sources, ResearchSourceRef{ID: m.Source.ID, URL: m.Source.URL, Required: m.Required})
				seenS[m.Source.ID] = true
			}
		}
	}
	return scope
}

func applyScopeChanges(scope ResearchScope, in ResearchContinue) ResearchScope {
	remove := map[string]ResearchProductRef{}
	for _, p := range in.RemoveProducts {
		remove[p.ID] = p
	}
	kept := scope.Products[:0]
	for _, p := range scope.Products {
		if _, ok := remove[p.ID]; !ok {
			kept = append(kept, p)
		}
	}
	scope.Products = kept
	for _, p := range in.AddProducts {
		scope.Products = append(scope.Products, p)
	}
	if len(in.MetricChanges) > 0 {
		scope.Metrics = in.MetricChanges
	}
	return scope
}

func insertLegacyResearchSeries(ctx context.Context, tx *sql.Tx, in ResearchContinue, frozen *FrozenResearchInput) (*ResearchSeries, error) {
	scope := applyScopeChanges(frozen.Scope, in)
	if len(scope.Metrics) == 0 && len(in.MetricChanges) > 0 {
		scope.Metrics = in.MetricChanges
	}
	if err := validateScope(scope); err != nil {
		return nil, fmt.Errorf("%w: structured products and metrics are required before continuing from a legacy source", ErrResearch)
	}
	title := strings.TrimSpace(frozen.Title)
	if title == "" {
		title = "连续研究"
	}
	var series ResearchSeries
	if err := tx.QueryRowContext(ctx, `INSERT INTO public.research_series(project_id,title,template) VALUES($1,$2,$3)
 RETURNING id,project_id,title,template,baseline_version_id,created_at`, in.ProjectID, title, ResearchTemplateV1).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt); err != nil {
		return nil, err
	}
	frozen.SeriesID = series.ID
	frozen.PeriodNo = 1
	frozen.Title = series.Title
	frozen.Template = ResearchTemplateV1
	frozen.Scope = scope
	return &series, nil
}

func lookupResearchRequest(ctx context.Context, tx *sql.Tx, project int64, key, digest string) (*ResearchPeriod, *ResearchSeries, *Exploration, error) {
	var period ResearchPeriod
	var storedDigest string
	err := tx.QueryRowContext(ctx, `SELECT id,project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,coalesce(request_key,''),coalesce(request_digest,''),status,created_at
 FROM public.research_periods WHERE project_id=$1 AND request_key=$2`, project, key).
		Scan(&period.ID, &period.ProjectID, &period.SeriesID, &period.PeriodNo, &period.ExplorationID, &period.SourceExplorationID, &period.SourceRevision, &period.SourceVersionID, &period.SourceArtifactID, &period.PreviousBaselineVersionID, &period.FrozenInput, &period.FrozenDigest, &period.ExtraRequirements, &period.RequestKey, &storedDigest, &period.Status, &period.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if storedDigest != "" && storedDigest != digest {
		return nil, nil, nil, ErrResearchConflict
	}
	series := ResearchSeries{}
	_ = tx.QueryRowContext(ctx, `SELECT id,project_id,title,template,baseline_version_id,created_at FROM public.research_series WHERE id=$1`, period.SeriesID).
		Scan(&series.ID, &series.ProjectID, &series.Title, &series.Template, &series.BaselineVersionID, &series.CreatedAt)
	var exp *Exploration
	if period.ExplorationID != nil {
		exp, _ = scanExploration(tx.QueryRowContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE id=$1`, *period.ExplorationID))
	}
	return &period, &series, exp, nil
}

func requestDigest(v any) string {
	raw, _ := json.Marshal(v)
	return researchDigest(raw)
}
