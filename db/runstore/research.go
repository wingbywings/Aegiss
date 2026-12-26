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
	"unicode/utf8"
)

type ResearchSeries struct {
	ID                int64     `json:"id"`
	ProjectID         int64     `json:"project_id"`
	Title             string    `json:"title"`
	Template          string    `json:"template"`
	BaselineVersionID *int64    `json:"baseline_version_id,omitempty"`
	TurboMode         bool      `json:"turbo_mode"`
	CreatedAt         time.Time `json:"created_at"`
}

const researchSeriesCols = `id,project_id,title,template,baseline_version_id,turbo_mode,created_at`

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
	ExtraRequirements string            `json:"extra_requirements,omitempty"`
	Previous          json.RawMessage   `json:"previous,omitempty"`
}

func (s *AegissStore) CreateResearch(ctx context.Context, in ResearchStart) (*ResearchSeries, *ResearchPeriod, *Exploration, error) {
	if (in.EnableWhenReady && in.DraftTimezone == "") || in.ProjectID <= 0 || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Scope.Objective) == "" {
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
	if err = scanResearchSeries(tx.QueryRowContext(ctx, `INSERT INTO public.research_series(project_id,title,template,turbo_mode) VALUES($1,$2,$3,$4)
 RETURNING `+researchSeriesCols, in.ProjectID, strings.TrimSpace(in.Title), ResearchTemplateGeneral, in.Scope.TurboMode).Scan, &series); err != nil {
		return nil, nil, nil, err
	}
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		goal = fmt.Sprintf("完成「%s」第 1 期研究：%s", series.Title, strings.TrimSpace(in.Scope.Objective))
	}
	exp, err := insertResearchExploration(ctx, tx, in.ProjectID, in.Description, goal, in.MaxWorkers, in.Paused, in.Scope.TurboMode)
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
	frozen := FrozenResearchInput{
		Dependencies:      deps,
		SeriesID:          series.ID,
		PeriodNo:          1,
		Weekly:            in.Weekly,
		Interval:          in.Interval,
		Template:          ResearchTemplateGeneral,
		Title:             series.Title,
		Scope:             in.Scope,
		ExtraRequirements: in.ExtraRequirements,
	}
	period, err := insertResearchPeriod(ctx, tx, series, exp, frozen, nil, in.RequestKey, requestDigest(in), in.ExtraRequirements)
	if err != nil {
		return nil, nil, nil, err
	}
	if in.DraftTimezone != "" {
		cfg := initialResearchPlan(in)
		plan, err := saveResearchPlan(ctx, tx, ResearchPlan{Project: in.ProjectID, Series: series.ID, Config: cfg}, time.Now())
		if err == nil && in.EnableWhenReady {
			_, err = tx.ExecContext(ctx, `UPDATE public.research_plans SET enabled=true,next_slot=CASE WHEN $2 THEN $3::timestamptz ELSE NULL END WHERE id=$1`,
				plan.ID, cfg.Baseline == "none", plan.Next)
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
		return nil, nil, nil, ErrResearch
	}
	goal := fmt.Sprintf("继续研究「%s」第 %d 期，围绕研究目标与交付要求执行本期任务并提交结果。", series.Title, frozen.PeriodNo)
	if in.ExtraRequirements != "" {
		goal += "本期补充要求：" + in.ExtraRequirements
	}
	desc := "先读取 research_context，按 objective、deliverable_spec、methodology 和 sources 执行本期研究，最后用 research_submit 提交 general_v1 成果。主总结报告、headline 与 highlights 须省略所有过程数据（过程与技术明细如需留存可单独生成附件报告，衔接信息写入 next_period_notes），只保留最终判定有用的数据与结论，并用通俗易懂的自然语言表达。"
	exp, err := insertResearchExploration(ctx, tx, in.ProjectID, desc, goal, in.MaxWorkers, in.Paused, frozen.Scope.TurboMode)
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
	return s.submitResearch(ctx, project, exploration, raw, nil, false, "")
}

// SubmitAgentResearch applies the agent tool contract (requires current-revision worker receipts).
func (s *AegissStore) SubmitAgentResearch(ctx context.Context, project, exploration int64, raw []byte, repair int64) (*ResearchVersion, ResearchValidation, error) {
	return s.submitResearch(ctx, project, exploration, raw, &repair, false, "")
}

func (s *AegissStore) submitResearch(ctx context.Context, project, exploration int64, raw []byte, repair *int64, allowPaused bool, fallbackReport string) (*ResearchVersion, ResearchValidation, error) {
	period, series, exp, err := s.researchPeriodByTask(ctx, project, exploration)
	if err != nil {
		return nil, ResearchValidation{}, err
	}
	var frozen FrozenResearchInput
	if err = json.Unmarshal(period.FrozenInput, &frozen); err != nil {
		return nil, ResearchValidation{}, ErrResearch
	}
	snap, err := decodeResearchSnapshot(raw)
	if err != nil {
		return nil, ResearchValidation{Issues: []ResearchIssue{{Code: "invalid_json", Message: err.Error()}}}, err
	}
	snap.SeriesID, snap.PeriodNo = series.ID, period.PeriodNo
	var resolvedReport string
	var extra []ResearchIssue
	if repair != nil {
		if rev := ExecutionRevision(ctx); rev != 0 && rev != exp.Revision {
			return nil, ResearchValidation{}, ErrResearchConflict
		}
		resolvedReport, extra, err = s.prepareAgentResearch(ctx, period, exp, &snap, *repair)
		if err != nil {
			return nil, ResearchValidation{}, err
		}
		if strings.TrimSpace(resolvedReport) == "" && strings.TrimSpace(fallbackReport) != "" {
			resolvedReport = fallbackReport
		}
	} else {
		if snap.SchemaVersion == 0 {
			snap.SchemaVersion = ResearchSchemaVersion
		}
		if snap.Template == "" {
			snap.Template = ResearchTemplateGeneral
		}
		resolvedReport, extra = resolveResearchArtifacts(ctx, exp.ID, &snap, fallbackReport)
	}
	validation := ValidateResearchSnapshot(snap, frozen.Scope, resolvedReport, exp.ID, exp.Revision)
	if len(extra) > 0 {
		validation.OK = false
		validation.Issues = append(validation.Issues, extra...)
	}
	if repair == nil {
		if err = s.verifyResearchEvidence(ctx, period, exp, snap, &validation); err != nil {
			return nil, validation, err
		}
	}
	report := RenderResearchReport(snap, resolvedReport)
	// Avoid duplicating report markdown twice inside JSON when loaded from a workspace file.
	if strings.TrimSpace(snap.ReportFile) != "" {
		snap.ReportMarkdown = ""
	}
	data, _ := json.Marshal(snap)
	if len(data) > maxResearchJSON || len(report) > maxResearchReport {
		return nil, ResearchValidation{Issues: []ResearchIssue{{Code: "too_large", Message: "Shorten the snapshot and report to 1 MiB each"}}}, ErrResearch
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
		var locked int64
		if allowPaused {
			err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE project_id=$1 AND id=$2 AND revision=$3 AND status IN ('open','paused') FOR UPDATE`, project, exp.ID, exp.Revision).Scan(&locked)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE project_id=$1 AND id=$2 AND revision=$3 AND status='open' FOR UPDATE`, project, exp.ID, exp.Revision).Scan(&locked)
		}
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
 (e.status='open' OR ($13 AND e.status='paused') OR NOT EXISTS(SELECT FROM public.research_fires WHERE exploration_id=e.id))
 FOR UPDATE OF e
 RETURNING id,project_id,series_id,period_id,exploration_id,revision,schema_version,data,report,digest,status,validation,baseline_blockers,created_at,accepted_at,withdrawn_at`,
		project, series.ID, period.ID, exp.ID, exp.Revision, snap.SchemaVersion, data, report, researchDigest(data), status, valRaw, blockers, allowPaused).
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

const scheduledResultGuard = `NOT EXISTS (
 SELECT FROM public.explorations x WHERE x.id=v.exploration_id AND (x.revision<>v.revision OR x.status<>'achieved')
 ) AND NOT EXISTS (
 SELECT FROM public.research_fires f
 LEFT JOIN public.explorations e ON e.id=f.exploration_id
 LEFT JOIN public.research_versions src ON src.id=f.source_version_id
 WHERE f.period_id=v.period_id AND (
  f.result_version_id IS DISTINCT FROM v.id OR e.revision IS DISTINCT FROM v.revision
  OR e.status IS DISTINCT FROM 'achieved'
  OR (f.source_version_id IS NOT NULL AND (src.status IS DISTINCT FROM 'confirmed' AND src.status IS DISTINCT FROM 'validated' AND src.status IS DISTINCT FROM 'accepted' OR src.withdrawn_at IS NOT NULL))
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
	if err = scanResearchSeries(tx.QueryRowContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, seriesID).Scan, &series); err != nil {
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
	if status != "accepted" && status != "confirmed" && status != "validated" {
		return &series, fmt.Errorf("%w: version is not ready", ErrResearch)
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
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_versions SET status='confirmed', accepted_at=coalesce(accepted_at, clock_timestamp()) WHERE id=$1`, versionID); err != nil {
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
	err := scanResearchSeries(s.pool.QueryRowContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 AND id=$2`, project, id).Scan, &series)
	return &series, err
}

const (
	ResearchListDefaultPageSize = 10
	ResearchListMaxPageSize     = 50
)

func scanResearchSeries(scan func(...any) error, item *ResearchSeries) error {
	return scan(&item.ID, &item.ProjectID, &item.Title, &item.Template, &item.BaselineVersionID, &item.TurboMode, &item.CreatedAt)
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
	rows, err := s.pool.QueryContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 ORDER BY id DESC`, project)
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
	rows, err := s.pool.QueryContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 ORDER BY id DESC LIMIT $2 OFFSET $3`, project, size, page*size)
	if err != nil {
		return nil, 0, err
	}
	items, err := collectResearchSeries(rows)
	return items, total, err
}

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
	var recordKey string
	var frozenRaw []byte
	if err := s.pool.QueryRowContext(ctx, `SELECT frozen_input FROM public.research_periods WHERE project_id=$1 AND id=$2`, project, to.PeriodID).Scan(&frozenRaw); err == nil {
		var frozen FrozenResearchInput
		if json.Unmarshal(frozenRaw, &frozen) == nil {
			recordKey = frozen.Scope.RecordKey
		}
	}
	diff := DiffResearch(a, b, from.ID, to.ID, recordKey)
	diff.Checks = b.Checks
	return diff, nil
}

func (s *AegissStore) ContinuePreview(ctx context.Context, project int64, in ResearchContinue) (FrozenResearchInput, error) {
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
	for _, id := range snap.Evidence.ReceiptIDs {
		if err := checkResearchReceipt(ctx, graph, exp, id, "", false); err != nil {
			validation.Issues = append(validation.Issues, ResearchIssue{Path: "evidence.receipt_ids", Code: "invalid_receipt", Message: err.Error()})
			validation.OK = false
		}
	}
	checked := map[string]bool{}
	for i, c := range snap.Checks {
		if c.ReceiptID == 0 {
			continue
		}
		src, hasSrc := sources[c.SourceID]
		if !hasSrc {
			if err := checkResearchReceipt(ctx, graph, exp, c.ReceiptID, "", false); err != nil {
				validation.Issues = append(validation.Issues, ResearchIssue{Path: fmt.Sprintf("checks[%d]", i), Code: "invalid_receipt", Message: err.Error()})
				validation.OK = false
				continue
			}
		} else if err := checkResearchSourceReceipt(ctx, graph, exp, c.ReceiptID, src); err != nil {
			validation.Issues = append(validation.Issues, ResearchIssue{Path: fmt.Sprintf("checks[%d]", i), Code: "invalid_receipt", Message: err.Error()})
			validation.OK = false
			continue
		}
		if c.Status == "ok" {
			checked[c.SourceID] = true
		}
	}
	for _, src := range frozen.Scope.Sources {
		if src.NeedsCheck() && !checked[src.ID] {
			validation.Issues = append(validation.Issues, ResearchIssue{Path: "checks", Code: "required_source", Message: "Provide a successful check and matching receipt for " + src.ID})
			validation.OK = false
		}
	}
	return nil
}

func checkResearchSourceReceipt(ctx context.Context, graph *ExplorationStore, exp *Exploration, id int64, src ResearchSourceRef) error {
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
	if src.NeedsCheck() {
		if !researchReceiptMatchesSource(src, rec.Tool, rec.Target, rec.RequestTarget, rec.HTTPStatus) {
			return errors.New("required source needs a matching successful receipt")
		}
		return nil
	}
	if src.URL != "" && rec.Tool == "WebFetch" && !researchReceiptMatchesURL(src.URL, rec.Target, rec.RequestTarget) {
		return errors.New("receipt target does not match the declared source")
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
	if strings.TrimSpace(scope.Objective) == "" || !boundedResearchText(scope.Objective, MaxResearchObjective) {
		return ErrResearch
	}
	if scope.DeliverableSpec != "" && !boundedResearchText(scope.DeliverableSpec, MaxResearchDeliverable) {
		return ErrResearch
	}
	if scope.Methodology != "" && !boundedResearchText(scope.Methodology, MaxResearchInstructions) {
		return ErrResearch
	}
	if scope.RecordKey != "" && !validResearchRecordKey(scope.RecordKey) {
		return ErrResearch
	}
	if scope.ContinuityMode != "" && scope.ContinuityMode != ResearchContinuityCarryover && scope.ContinuityMode != ResearchContinuityIndependent {
		return ErrResearch
	}
	if scope.AdvancementMode != "" && scope.AdvancementMode != ResearchAdvanceAuto && scope.AdvancementMode != ResearchAdvanceManual {
		return ErrResearch
	}
	seen := map[string]bool{}
	for _, src := range scope.Sources {
		if !validResearchID(src.ID) || seen[src.ID] {
			return ErrResearch
		}
		seen[src.ID] = true
		if src.Kind != "" && src.Kind != ResearchSourceKindWebpage && src.Kind != ResearchSourceKindTool && src.Kind != ResearchSourceKindReference {
			return ErrResearch
		}
		if src.Tool != "" && !validResearchID(src.Tool) {
			return ErrResearch
		}
		if src.Label != "" && !boundedResearchText(src.Label, MaxResearchItemName) {
			return ErrResearch
		}
		if src.WaivedReason != "" && !boundedResearchText(src.WaivedReason, maxResearchText) {
			return ErrResearch
		}
		switch src.EffectiveKind() {
		case ResearchSourceKindWebpage:
			if src.URL == "" {
				return ErrResearch
			}
		case ResearchSourceKindTool:
			if src.Tool == "" {
				return ErrResearch
			}
		}
		if src.URL != "" {
			u, err := url.Parse(src.URL)
			if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
				return ErrResearch
			}
		}
	}
	return nil
}

func insertResearchExploration(ctx context.Context, tx *sql.Tx, project int64, description, goal string, workers int, paused, turboMode bool) (*Exploration, error) {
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
		INSERT INTO public.explorations(project_id, description, goal, max_workers, deadline_unix, output_locale, status, turbo_mode)
		VALUES ($1, $2, $3, $4, 0, '', $5, $6)
		RETURNING `+expCols+`,0,0,0,0,0,0`, project, utf8Clean(description), utf8Clean(goal), workers, status, turboMode))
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

func truncateRunes(s string, maxChars int) string {
	if maxChars <= 0 || utf8.RuneCountInString(s) <= maxChars {
		return s
	}
	r := []rune(s)
	return string(r[:maxChars]) + "…"
}

func buildPreviousPayload(v ResearchVersion, snap ResearchSnapshot) json.RawMessage {
	payload := map[string]any{
		"version_id":        v.ID,
		"collected_at":      snap.CollectedAt,
		"headline":          snap.Headline,
		"highlights":        snap.Highlights,
		"records":           snap.Records,
		"next_period_notes": snap.NextPeriodNotes,
		"report_excerpt":    truncateRunes(v.Report, 8000),
	}
	raw, err := canonicalJSON(payload)
	if err != nil {
		return nil
	}
	return raw
}

func resetSourceWaivers(sources []ResearchSourceRef) []ResearchSourceRef {
	if len(sources) == 0 {
		return nil
	}
	out := make([]ResearchSourceRef, 0, len(sources))
	for _, s := range sources {
		out = append(out, ResearchSourceRef{
			ID:       s.ID,
			URL:      s.URL,
			Kind:     s.EffectiveKind(),
			Tool:     s.Tool,
			Label:    s.Label,
			Required: s.Required,
		})
	}
	return out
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
			return FrozenResearchInput{}, nil, nil, ErrResearch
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
			return FrozenResearchInput{}, nil, nil, ErrResearch
		}
	}
	if version.WithdrawnAt != nil || version.Status == "withdrawn" || version.Status == "rejected" || version.Status == "failed" || version.Status == "draft" {
		return FrozenResearchInput{}, nil, nil, ErrResearchWithdrawn
	}
	if in.SeriesID > 0 && in.SeriesID != version.SeriesID {
		return FrozenResearchInput{}, nil, nil, ErrResearch
	}
	if err := scanResearchSeries(tx.QueryRowContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 AND id=$2 FOR SHARE`, in.ProjectID, version.SeriesID).Scan, &series); err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	var periodNo int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(period_no),0)+1 FROM public.research_periods WHERE series_id=$1`, series.ID).Scan(&periodNo); err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	var snap ResearchSnapshot
	_ = json.Unmarshal(version.Data, &snap)
	var scope ResearchScope
	if version.PeriodID > 0 {
		var priorRaw []byte
		if err := tx.QueryRowContext(ctx, `SELECT frozen_input FROM public.research_periods WHERE project_id=$1 AND id=$2`, in.ProjectID, version.PeriodID).Scan(&priorRaw); err == nil {
			var priorFrozen FrozenResearchInput
			if json.Unmarshal(priorRaw, &priorFrozen) == nil {
				scope = priorFrozen.Scope
				scope.Sources = resetSourceWaivers(priorFrozen.Scope.Sources)
			}
		}
	}
	if strings.TrimSpace(scope.Objective) == "" {
		return FrozenResearchInput{}, nil, nil, ErrResearch
	}
	scope.TurboMode = series.TurboMode
	deps, err := inheritedDependencies(ctx, tx, in.ProjectID, version.ID)
	if err != nil {
		return FrozenResearchInput{}, nil, nil, err
	}
	var previous json.RawMessage
	if scope.EffectiveContinuity() == ResearchContinuityCarryover {
		previous = buildPreviousPayload(version, snap)
	}
	frozen := FrozenResearchInput{
		Dependencies:      deps,
		SeriesID:          series.ID,
		PeriodNo:          periodNo,
		Template:          series.Template,
		Title:             series.Title,
		SourceVersionID:   version.ID,
		SourceRevision:    version.Revision,
		Scope:             scope,
		ExtraRequirements: in.ExtraRequirements,
		Previous:          previous,
		CollectedAt:       snap.CollectedAt,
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

func freezeIndependentInput(ctx context.Context, tx *sql.Tx, project, seriesID int64, extra string) (FrozenResearchInput, *ResearchSeries, error) {
	var series ResearchSeries
	if err := scanResearchSeries(tx.QueryRowContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, seriesID).Scan, &series); err != nil {
		return FrozenResearchInput{}, nil, err
	}
	var periodNo int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(period_no),0)+1 FROM public.research_periods WHERE series_id=$1`, series.ID).Scan(&periodNo); err != nil {
		return FrozenResearchInput{}, nil, err
	}
	var priorRaw []byte
	if err := tx.QueryRowContext(ctx, `SELECT frozen_input FROM public.research_periods WHERE project_id=$1 AND series_id=$2 ORDER BY period_no DESC LIMIT 1`, project, series.ID).Scan(&priorRaw); err != nil {
		return FrozenResearchInput{}, nil, err
	}
	var priorFrozen FrozenResearchInput
	if err := json.Unmarshal(priorRaw, &priorFrozen); err != nil {
		return FrozenResearchInput{}, nil, ErrResearch
	}
	scope := priorFrozen.Scope
	scope.Sources = resetSourceWaivers(priorFrozen.Scope.Sources)
	scope.TurboMode = series.TurboMode
	return FrozenResearchInput{
		SeriesID:          series.ID,
		PeriodNo:          periodNo,
		Template:          series.Template,
		Title:             series.Title,
		Scope:             scope,
		Dependencies:      priorFrozen.Dependencies,
		ExtraRequirements: extra,
	}, &series, nil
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
	_ = scanResearchSeries(tx.QueryRowContext(ctx, `SELECT `+researchSeriesCols+` FROM public.research_series WHERE id=$1`, period.SeriesID).Scan, &series)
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

// ResearchPeriodScopePatch updates mutable scope configuration on a period
// that has not yet been confirmed as an official baseline.
type ResearchPeriodScopePatch struct {
	Title             *string             `json:"title,omitempty"`
	Objective         *string             `json:"objective,omitempty"`
	DeliverableSpec   *string             `json:"deliverable_spec,omitempty"`
	Methodology       *string             `json:"methodology,omitempty"`
	RecordKey         *string             `json:"record_key,omitempty"`
	ContinuityMode    *string             `json:"continuity_mode,omitempty"`
	AdvancementMode   *string             `json:"advancement_mode,omitempty"`
	TurboMode         *bool               `json:"turbo_mode,omitempty"`
	Sources           []ResearchSourceRef `json:"sources,omitempty"`
	HasSources        bool                `json:"-"`
	ExtraRequirements *string             `json:"extra_requirements,omitempty"`
}

func (s *AegissStore) UpdateResearchPeriodScope(ctx context.Context, project, seriesID, periodID int64, patch ResearchPeriodScopePatch, operator string) (*ResearchPeriod, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var period ResearchPeriod
	err = tx.QueryRowContext(ctx, `SELECT id,project_id,series_id,period_no,exploration_id,source_exploration_id,source_revision,source_version_id,source_artifact_id,previous_baseline_version_id,frozen_input,frozen_digest,extra_requirements,coalesce(request_key,''),status,created_at
 FROM public.research_periods WHERE project_id=$1 AND series_id=$2 AND id=$3 FOR UPDATE`, project, seriesID, periodID).
		Scan(&period.ID, &period.ProjectID, &period.SeriesID, &period.PeriodNo, &period.ExplorationID, &period.SourceExplorationID, &period.SourceRevision, &period.SourceVersionID, &period.SourceArtifactID, &period.PreviousBaselineVersionID, &period.FrozenInput, &period.FrozenDigest, &period.ExtraRequirements, &period.RequestKey, &period.Status, &period.CreatedAt)
	if err != nil {
		return nil, err
	}

	var confirmed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.research_versions WHERE project_id=$1 AND period_id=$2 AND status='confirmed' AND withdrawn_at IS NULL)`, project, periodID).Scan(&confirmed); err != nil {
		return nil, err
	}
	if confirmed {
		return nil, ErrResearchConflict
	}

	var frozen FrozenResearchInput
	if err = json.Unmarshal(period.FrozenInput, &frozen); err != nil {
		return nil, ErrResearch
	}

	if patch.Title != nil {
		title := strings.TrimSpace(*patch.Title)
		if title == "" || !boundedResearchText(title, MaxResearchTitle) {
			return nil, ErrResearch
		}
		frozen.Title = title
		if _, err = tx.ExecContext(ctx, `UPDATE public.research_series SET title=$3 WHERE project_id=$1 AND id=$2`, project, seriesID, title); err != nil {
			return nil, err
		}
	}
	if patch.Objective != nil {
		frozen.Scope.Objective = strings.TrimSpace(*patch.Objective)
	}
	if patch.DeliverableSpec != nil {
		frozen.Scope.DeliverableSpec = strings.TrimSpace(*patch.DeliverableSpec)
	}
	if patch.Methodology != nil {
		frozen.Scope.Methodology = strings.TrimSpace(*patch.Methodology)
	}
	if patch.RecordKey != nil {
		frozen.Scope.RecordKey = strings.TrimSpace(*patch.RecordKey)
	}
	if patch.ContinuityMode != nil {
		frozen.Scope.ContinuityMode = strings.TrimSpace(*patch.ContinuityMode)
	}
	if patch.AdvancementMode != nil {
		frozen.Scope.AdvancementMode = strings.TrimSpace(*patch.AdvancementMode)
	}
	if patch.TurboMode != nil {
		frozen.Scope.TurboMode = *patch.TurboMode
	}
	if patch.HasSources || patch.Sources != nil {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		if operator == "" {
			operator = "operator"
		}
		sources := make([]ResearchSourceRef, 0, len(patch.Sources))
		for _, src := range patch.Sources {
			src.ID = strings.TrimSpace(src.ID)
			src.URL = strings.TrimSpace(src.URL)
			src.Kind = strings.TrimSpace(src.Kind)
			src.Tool = strings.TrimSpace(src.Tool)
			src.Label = strings.TrimSpace(src.Label)
			src.WaivedReason = strings.TrimSpace(src.WaivedReason)
			if src.Kind == "" {
				src.Kind = src.EffectiveKind()
			}
			if src.Kind == ResearchSourceKindReference {
				src.Required = false
			}
			if src.Waived {
				if src.WaivedBy == "" {
					src.WaivedBy = operator
				}
				if src.WaivedAt == "" {
					src.WaivedAt = nowStr
				}
			} else {
				src.WaivedReason = ""
				src.WaivedBy = ""
				src.WaivedAt = ""
			}
			sources = append(sources, src)
		}
		frozen.Scope.Sources = sources
	}
	if patch.ExtraRequirements != nil {
		extra := strings.TrimSpace(*patch.ExtraRequirements)
		if !boundedResearchText(extra, MaxResearchInstructions) {
			return nil, ErrResearch
		}
		frozen.ExtraRequirements = extra
		period.ExtraRequirements = extra
	}
	if err = validateScope(frozen.Scope); err != nil {
		return nil, err
	}

	raw, err := canonicalJSON(frozen)
	if err != nil {
		return nil, err
	}
	digest := researchDigest(raw)
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_periods SET frozen_input=$3,frozen_digest=$4,extra_requirements=$5 WHERE project_id=$1 AND id=$2`,
		project, periodID, raw, digest, period.ExtraRequirements); err != nil {
		return nil, err
	}
	if patch.TurboMode != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE public.research_series SET turbo_mode=$3 WHERE project_id=$1 AND id=$2`, project, seriesID, *patch.TurboMode); err != nil {
			return nil, err
		}
		if period.ExplorationID != nil {
			if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET turbo_mode=$2, updated_at=now() WHERE id=$1 AND status IN ('open','paused')`, *period.ExplorationID, *patch.TurboMode); err != nil {
				return nil, err
			}
		}
	}
	period.FrozenInput = raw
	period.FrozenDigest = digest
	if period.ExplorationID != nil {
		if exp, err := s.GetExploration(ctx, *period.ExplorationID); err == nil && exp != nil {
			period.TaskStatus = exp.Status
			period.TaskRevision = exp.Revision
			period.CurrentDependencies = exp.Dependencies
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &period, nil
}

// RevalidateLatestResearchDraft re-runs validation on the latest draft version
// of a period against its current frozen_input and current-revision receipts.
func (s *AegissStore) RevalidateLatestResearchDraft(ctx context.Context, project, seriesID, periodID int64) (*ResearchVersion, ResearchValidation, error) {
	var periodSeriesID int64
	if err := s.pool.QueryRowContext(ctx, `SELECT series_id FROM public.research_periods WHERE project_id=$1 AND id=$2`, project, periodID).Scan(&periodSeriesID); err != nil {
		return nil, ResearchValidation{}, err
	}
	if periodSeriesID != seriesID {
		return nil, ResearchValidation{}, ErrResearch
	}
	v, err := s.LatestResearchVersion(ctx, project, periodID)
	if err != nil {
		return nil, ResearchValidation{}, err
	}
	if v.Status != "draft" || v.WithdrawnAt != nil || v.ExplorationID == nil {
		return nil, ResearchValidation{}, ErrResearchConflict
	}
	exp, err := s.GetExploration(ctx, *v.ExplorationID)
	if err != nil || exp == nil || exp.ProjectID != project || v.Revision != exp.Revision {
		return nil, ResearchValidation{}, ErrResearchConflict
	}
	zeroRepair := int64(0)
	return s.submitResearch(ctx, project, *v.ExplorationID, v.Data, &zeroRepair, true, v.Report)
}

// SetResearchSeriesTurboMode updates the series-level Turbo mode flag so it
// applies to all future periods and scheduled runs, without altering historical
// confirmed period snapshots. Any currently open or paused period tasks are
// synced immediately.
func (s *AegissStore) SetResearchSeriesTurboMode(ctx context.Context, project, seriesID int64, enabled bool) (*ResearchSeries, []int64, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	var series ResearchSeries
	err = scanResearchSeries(tx.QueryRowContext(ctx, `
		UPDATE public.research_series
		SET turbo_mode = $3
		WHERE project_id = $1 AND id = $2
		RETURNING `+researchSeriesCols, project, seriesID, enabled).Scan, &series)
	if err != nil {
		return nil, nil, err
	}

	type activePeriod struct {
		periodID int64
		expID    int64
		frozen   []byte
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT p.id, p.exploration_id, p.frozen_input
		FROM public.research_periods p
		JOIN public.explorations e ON e.id = p.exploration_id
		WHERE p.project_id = $1 AND p.series_id = $2 AND e.status IN ('open', 'paused')
		FOR UPDATE OF p, e`, project, seriesID)
	if err != nil {
		return nil, nil, err
	}
	var active []activePeriod
	for rows.Next() {
		var item activePeriod
		if err = rows.Scan(&item.periodID, &item.expID, &item.frozen); err != nil {
			rows.Close()
			return nil, nil, err
		}
		active = append(active, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	synced := make([]int64, 0, len(active))
	for _, item := range active {
		if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET turbo_mode = $2, updated_at = now() WHERE id = $1`, item.expID, enabled); err != nil {
			return nil, nil, err
		}
		var confirmed bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.research_versions WHERE project_id=$1 AND period_id=$2 AND status='confirmed' AND withdrawn_at IS NULL)`, project, item.periodID).Scan(&confirmed); err != nil {
			return nil, nil, err
		}
		if !confirmed {
			var frozen FrozenResearchInput
			if json.Unmarshal(item.frozen, &frozen) == nil {
				frozen.Scope.TurboMode = enabled
				if raw, merr := canonicalJSON(frozen); merr == nil {
					digest := researchDigest(raw)
					if _, err = tx.ExecContext(ctx, `UPDATE public.research_periods SET frozen_input=$3, frozen_digest=$4 WHERE project_id=$1 AND id=$2`, project, item.periodID, raw, digest); err != nil {
						return nil, nil, err
					}
				}
			}
		}
		synced = append(synced, item.expID)
	}

	if err = tx.Commit(); err != nil {
		return nil, nil, err
	}
	return &series, synced, nil
}
