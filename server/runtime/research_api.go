package runtimeapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/llmrec"
)

func (a *aegissAPI) registerResearch(mux *http.ServeMux) {
	a.registerResearchPlans(mux)
	const root = "/api/v1/projects/{project}/"
	mux.HandleFunc("GET "+root+"research", a.auth(a.listResearch))
	mux.HandleFunc("POST "+root+"research/draft", a.auth(a.draftResearch))
	mux.HandleFunc("POST "+root+"research", a.auth(a.createResearch))
	mux.HandleFunc("GET "+root+"research/{series}", a.auth(a.getResearch))
	mux.HandleFunc("PATCH "+root+"research/{series}/turbo", a.auth(a.setResearchSeriesTurbo))
	mux.HandleFunc("DELETE "+root+"research/{series}", a.auth(a.deleteResearch))
	mux.HandleFunc("PATCH "+root+"research/{series}/periods/{period}", a.auth(a.updateResearchPeriodScope))
	mux.HandleFunc("POST "+root+"research/{series}/periods/{period}/revalidate", a.auth(a.revalidateResearchPeriod))
	mux.HandleFunc("POST "+root+"research/probe-sources", a.auth(a.probeResearchSourcesAPI))
	mux.HandleFunc("POST "+root+"research/continue-preview", a.auth(a.previewContinueResearch))
	mux.HandleFunc("POST "+root+"research/continue", a.auth(a.continueResearch))
	mux.HandleFunc("GET "+root+"research/versions/{version}", a.auth(a.getResearchVersion))
	mux.HandleFunc("GET "+root+"research/versions/{version}/data", a.auth(a.downloadResearchData))
	mux.HandleFunc("GET "+root+"research/versions/{version}/report", a.auth(a.downloadResearchReport))
	mux.HandleFunc("POST "+root+"research/versions/{version}/accept", a.auth(a.acceptResearchVersion))
	mux.HandleFunc("POST "+root+"research/{series}/baseline", a.auth(a.confirmResearchBaseline))
	mux.HandleFunc("POST "+root+"research/{series}/reject", a.auth(a.rejectResearchBaseline))
	mux.HandleFunc("GET "+root+"research/diff", a.auth(a.diffResearch))
	mux.HandleFunc("GET /api/v1/explorations/{id}/research", a.auth(a.getTaskResearch))
	mux.HandleFunc("POST /api/v1/explorations/{id}/research/submit", a.auth(a.submitTaskResearch))
	mux.HandleFunc("POST /api/v1/explorations/{id}/research/start", a.auth(a.startTaskResearch))
	mux.HandleFunc("GET "+root+"knowledge/{version}/feedback", a.auth(a.listKnowledgeFeedback))
	mux.HandleFunc("POST "+root+"knowledge/{version}/feedback", a.auth(a.postKnowledgeFeedback))
	mux.HandleFunc("GET /api/v1/explorations/{id}/knowledge-citations", a.auth(a.listTaskCitations))
	mux.HandleFunc("GET /api/v1/explorations/{id}/knowledge-quality", a.auth(a.taskKnowledgeQuality))
}

func (a *aegissAPI) researchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrArtifactKind), errors.Is(err, db.ErrDependencyUnavailable), errors.Is(err, db.ErrDependencyInvalid), errors.Is(err, db.ErrDependencyImport):
		taskFileError(w, err)
	case errors.Is(err, db.ErrResearchWithdrawn):
		aegissError(w, http.StatusConflict, "source_withdrawn")
	case errors.Is(err, db.ErrResearchConflict):
		aegissError(w, http.StatusConflict, "baseline_conflict")
	case errors.Is(err, db.ErrResearch):
		var ve *db.ResearchBriefValidationError
		if errors.As(err, &ve) {
			aegissJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"code":    "invalid_research",
				"message": ve.Error(),
				"issues":  ve.Issues,
			})
			return
		}
		aegissError(w, http.StatusUnprocessableEntity, "invalid_research")
	case errors.Is(err, db.ErrKnowledge):
		aegissError(w, http.StatusUnprocessableEntity, "invalid_research")
	default:
		aegissStoreError(w, err)
	}
}

func (a *aegissAPI) listResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("page") != "" || q.Get("page_size") != "" {
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("page_size"))
		items, total, err := a.store.ListResearchPage(r.Context(), project, page, size)
		if err != nil {
			a.researchError(w, err)
			return
		}
		if page < 0 {
			page = 0
		}
		if size <= 0 {
			size = db.ResearchListDefaultPageSize
		}
		if size > db.ResearchListMaxPageSize {
			size = db.ResearchListMaxPageSize
		}
		aegissJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
		return
	}
	items, err := a.store.ListResearch(r.Context(), project)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (a *aegissAPI) deleteResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	seriesID, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	if err := a.store.DeleteResearchSeries(r.Context(), project, seriesID); err != nil {
		var blockers db.DeletionBlockers
		if errors.As(err, &blockers) {
			aegissJSON(w, http.StatusConflict, map[string]any{"code": "task_running", "message": blockers.Error(), "blockers": blockers})
			return
		}
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"deleted": seriesID})
}

func (a *aegissAPI) draftResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if !aegissDecodeLimit(w, r, &req, 32768) {
		return
	}
	if strings.TrimSpace(req.Message) == "" || utf8.RuneCountInString(req.Message) > 4000 || strings.ContainsRune(req.Message, 0) {
		a.researchError(w, db.ErrResearch)
		return
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			aegissError(w, 404, "not_found")
		} else {
			aegissStoreError(w, err)
		}
		return
	}
	if a.live == nil {
		aegissError(w, 503, "no_llm_configured")
		return
	}
	engine := a.live.engine.Load()
	ctx, cancel := context.WithTimeout(r.Context(), engine.ModelCallTimeout())
	defer cancel()
	role, err := a.store.GlobalRole(ctx, "research_planner")
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	provider, _ := engine.ResolveLLMPool(ctx, role)
	if provider == nil {
		code := "no_llm_configured"
		if role.Locked {
			code = "research_planner_locked_model_unavailable"
		}
		aegissError(w, 503, code)
		return
	}
	var clean func(string) string
	if engine.ProjectRedactor != nil {
		clean, err = engine.ProjectRedactor(ctx, project)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	ctx = llmrec.WithAttribution(ctx, llmrec.Attribution{ProjectID: project, Worker: role.Key})
	out, err := agentrt.DraftResearch(ctx, provider, req.Message, requestLocale(r), clean, db.RequestThinking(role.ThinkingDisabled))
	if errors.Is(err, db.ErrResearch) {
		a.researchError(w, err)
		return
	}
	if err != nil {
		aegissDraftError(w, 502, "research_draft_failed", err)
		return
	}
	aegissJSON(w, 200, out)
}

func (a *aegissAPI) createResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var req struct {
		Dependencies      []db.DependencyChoice `json:"dependencies,omitempty"`
		EnableWhenReady   bool                  `json:"enable_when_ready"`
		DraftTimezone     string                `json:"draft_timezone"`
		Brief             *db.ResearchBrief     `json:"brief"`
		Title             string                `json:"title"`
		Goal              string                `json:"goal"`
		Description       string                `json:"description"`
		Scope             db.ResearchScope      `json:"scope"`
		ExtraRequirements string                `json:"extra_requirements"`
		MaxWorkers        int                   `json:"max_workers"`
		AutoStart         *bool                 `json:"auto_start"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	var interval *db.ResearchInterval
	var weekly *db.ResearchWeek
	if b := req.Brief; b != nil {
		if req.Title != "" || req.Goal != "" || req.Description != "" || req.ExtraRequirements != "" || strings.TrimSpace(req.Scope.Objective) != "" || len(req.Scope.Sources) != 0 {
			a.researchError(w, db.ErrResearch)
			return
		}
		scope, err := b.Scope()
		if err != nil {
			a.researchError(w, err)
			return
		}
		weekly, interval = b.Weekly, b.Interval
		req.Title, req.Scope, req.ExtraRequirements = b.Title, scope, b.Methodology
		req.Goal = "完成「" + b.Title + "」第 1 期研究：" + b.Objective
		req.Description = composeResearchDescription(b, requestLocale(r))
		if requestLocale(r) == "en" {
			req.Goal = "Complete period 1 of \"" + b.Title + "\": " + b.Objective
		}
	}
	if req.DraftTimezone != "" && weekly == nil && interval == nil {
		a.researchError(w, db.ErrResearch)
		return
	}
	paused := req.AutoStart != nil && !*req.AutoStart
	b := a.taskInputs(r.Context(), nil)
	series, period, exp, err := a.store.CreateResearch(r.Context(), db.ResearchStart{
		Dependencies: req.Dependencies, Inputs: &b.TaskFileBatch,
		ProjectID: project, Weekly: weekly, Interval: interval, DraftTimezone: req.DraftTimezone, EnableWhenReady: req.EnableWhenReady, Title: req.Title, Goal: req.Goal, Description: req.Description, Scope: req.Scope,
		ExtraRequirements: req.ExtraRequirements, MaxWorkers: req.MaxWorkers, Paused: paused,
		RequestKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")), Operator: "operator",
	})
	b.finish(err == nil)
	if err != nil {
		a.researchError(w, err)
		return
	}
	if !paused && a.live != nil {
		a.live.Start(a.appCtx, exp)
	}
	aegissJSON(w, http.StatusCreated, map[string]any{"series": series, "period": period, "task": exp})
}

func (a *aegissAPI) getResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	seriesID, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	series, err := a.store.ResearchSeries(r.Context(), project, seriesID)
	if err != nil {
		a.researchError(w, err)
		return
	}
	periods, err := a.store.ResearchPeriods(r.Context(), project, seriesID)
	if err != nil {
		a.researchError(w, err)
		return
	}
	versions, err := a.store.ResearchVersions(r.Context(), project, seriesID)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"series": series, "periods": periods, "versions": versions})
}

func (a *aegissAPI) previewContinueResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	in, ok := decodeContinue(w, r, project)
	if !ok {
		return
	}
	frozen, err := a.store.ContinuePreview(r.Context(), project, in)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, frozen)
}

func (a *aegissAPI) continueResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	in, ok := decodeContinue(w, r, project)
	if !ok {
		return
	}
	in.RequestKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	b := a.taskInputs(r.Context(), nil)
	in.Inputs = &b.TaskFileBatch
	series, period, exp, err := a.store.ContinueResearch(r.Context(), in)
	b.finish(err == nil)
	if err != nil {
		if errors.Is(err, db.ErrResearchConflict) {
			current, _ := a.store.ResearchSeries(r.Context(), project, in.SeriesID)
			aegissJSON(w, 409, map[string]any{"code": "baseline_conflict", "current": current})
			return
		}
		a.researchError(w, err)
		return
	}
	if err = a.store.RecheckResearchSource(r.Context(), project, period.ID); err != nil {
		a.researchError(w, err)
		return
	}
	if !in.Paused && a.live != nil && exp != nil {
		if exp.Status == "paused" {
			_ = a.live.Resume(exp.ID)
			a.live.StartResumed(a.appCtx, exp)
		} else {
			a.live.Start(a.appCtx, exp)
		}
	}
	aegissJSON(w, http.StatusCreated, map[string]any{"series": series, "period": period, "task": exp})
}

func decodeContinue(w http.ResponseWriter, r *http.Request, project int64) (db.ResearchContinue, bool) {
	var req struct {
		SeriesID          int64  `json:"series_id"`
		VersionID         int64  `json:"version_id"`
		ArtifactID        int64  `json:"artifact_id"`
		ExplorationID     int64  `json:"exploration_id"`
		ExtraRequirements string `json:"extra_requirements"`
		MaxWorkers        int    `json:"max_workers"`
		AutoStart         *bool  `json:"auto_start"`
	}
	if !aegissDecode(w, r, &req) {
		return db.ResearchContinue{}, false
	}
	return db.ResearchContinue{
		ProjectID: project, SeriesID: req.SeriesID, VersionID: req.VersionID, ArtifactID: req.ArtifactID, ExplorationID: req.ExplorationID,
		ExtraRequirements: req.ExtraRequirements,
		MaxWorkers:        req.MaxWorkers, Paused: req.AutoStart != nil && !*req.AutoStart, Operator: "operator",
	}, true
}

func (a *aegissAPI) getResearchVersion(w http.ResponseWriter, r *http.Request) {
	project, version, ok := projectVersion(w, r)
	if !ok {
		return
	}
	item, err := a.store.ResearchVersion(r.Context(), project, version)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) downloadResearchData(w http.ResponseWriter, r *http.Request) {
	a.downloadResearch(w, r, true)
}

func (a *aegissAPI) downloadResearchReport(w http.ResponseWriter, r *http.Request) {
	a.downloadResearch(w, r, false)
}

func (a *aegissAPI) downloadResearch(w http.ResponseWriter, r *http.Request, data bool) {
	project, version, ok := projectVersion(w, r)
	if !ok {
		return
	}
	item, err := a.store.ResearchVersion(r.Context(), project, version)
	if err != nil {
		a.researchError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if data {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="research.json"`)
		_, _ = w.Write(item.Data)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="research.md"`)
	_, _ = io.WriteString(w, item.Report)
}

func (a *aegissAPI) acceptResearchVersion(w http.ResponseWriter, r *http.Request) {
	project, version, ok := projectVersion(w, r)
	if !ok {
		return
	}
	item, err := a.store.AcceptResearchVersion(r.Context(), project, version)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) confirmResearchBaseline(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	series, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	var req struct {
		VersionID  int64  `json:"version_id"`
		ExpectedID *int64 `json:"expected_baseline_version_id"`
		Reason     string `json:"reason"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	item, err := a.store.ConfirmResearchBaseline(r.Context(), project, series, req.VersionID, req.ExpectedID, "operator", req.Reason)
	if errors.Is(err, db.ErrResearchConflict) {
		aegissJSON(w, 409, map[string]any{"code": "baseline_conflict", "current": item, "message": "正式基线已前移，请基于当前基线重新确认或发起新一期"})
		return
	}
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) rejectResearchBaseline(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	series, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	var req struct {
		VersionID int64  `json:"version_id"`
		Reason    string `json:"reason"`
		Rework    bool   `json:"rework"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if err := a.store.RejectResearchBaseline(r.Context(), project, series, req.VersionID, "operator", req.Reason, req.Rework); err != nil {
		a.researchError(w, err)
		return
	}
	item, _ := a.store.ResearchSeries(r.Context(), project, series)
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) diffResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	if from <= 0 || to <= 0 {
		aegissError(w, 422, "from_and_to_required")
		return
	}
	diff, err := a.store.DiffResearchVersions(r.Context(), project, from, to)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, diff)
}

func (a *aegissAPI) getTaskResearch(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	period, err := a.store.ResearchPeriodByTask(r.Context(), exp.ProjectID, id)
	if err != nil {
		aegissJSON(w, 200, map[string]any{"research": nil})
		return
	}
	series, _ := a.store.ResearchSeries(r.Context(), exp.ProjectID, period.SeriesID)
	latest, _ := a.store.LatestResearchVersion(r.Context(), exp.ProjectID, period.ID)
	aegissJSON(w, 200, map[string]any{"series": series, "period": period, "version": latest})
}

func composeResearchDescription(b *db.ResearchBrief, locale string) string {
	var parts []string
	if locale == "en" {
		parts = append(parts, "Read research_context first. Follow the frozen objective, deliverable_spec, methodology and sources. Collect current-period worker receipts and submit a general_v1 result using research_submit (prefer report_file for worker-written Markdown reports, plus optional records/records_file). The main summary report (report_file/report_markdown), headline, and highlights must omit all process/intermediate data (save process or technical details in a separate workspace file or next_period_notes if needed), retain only final decision-useful data, and be written in plain, human-friendly language.")
		if b.DeliverableSpec != "" {
			parts = append(parts, "Deliverable requirements:\n"+b.DeliverableSpec)
		}
		if b.Methodology != "" {
			parts = append(parts, "Methodology & constraints:\n"+b.Methodology)
		}
	} else {
		parts = append(parts, "先读取 research_context，按冻结的 objective、deliverable_spec、methodology 和 sources 执行本期研究。采集本期完成 Worker 的证据回执，最后通过 research_submit 提交 general_v1 成果（推荐通过 report_file 引用 Worker 撰写的完整 Markdown 报告，并可附带 records / records_file 结构化数组）。主总结报告（report_file / report_markdown）、headline 和 highlights 须省略所有过程数据（过程与技术明细如需留存可另建独立附件报告，技术衔接信息写入 next_period_notes），只保留最终判定有用的数据与结论，并用通俗易懂的自然语言表达，避免过度技术化。")
		if b.DeliverableSpec != "" {
			parts = append(parts, "交付要求：\n"+b.DeliverableSpec)
		}
		if b.Methodology != "" {
			parts = append(parts, "方法与约束：\n"+b.Methodology)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (a *aegissAPI) withTaskReportDir(ctx context.Context, taskID int64) context.Context {
	sb := a.engine.Sandbox
	if sb == nil {
		sb = sandbox.Default()
	}
	return db.WithReportDirectory(ctx, filepath.Dir(taskWorkspaceRoot(a.dataDir, sb, taskID)))
}

func (a *aegissAPI) submitTaskResearch(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil || len(raw) > (1<<20) {
		aegissError(w, 413, "payload_too_large")
		return
	}
	ctx := a.withTaskReportDir(r.Context(), id)
	version, validation, err := a.store.SubmitResearch(ctx, exp.ProjectID, id, raw)
	if err != nil && version == nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"version": version, "validation": validation})
}

func (a *aegissAPI) startTaskResearch(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	period, err := a.store.ResearchPeriodByTask(r.Context(), exp.ProjectID, id)
	if err != nil {
		a.researchError(w, err)
		return
	}
	if err = a.store.RecheckResearchSource(r.Context(), exp.ProjectID, period.ID); err != nil {
		a.researchError(w, err)
		return
	}
	if a.live != nil {
		if exp.Status == "paused" {
			_ = a.live.Resume(id)
			a.live.StartResumed(a.appCtx, exp)
		} else {
			a.live.Start(a.appCtx, exp)
		}
	}
	aegissJSON(w, 200, map[string]any{"started": id})
}

func (a *aegissAPI) listKnowledgeFeedback(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	version, ok := aegissID(w, r, "version")
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	items, err := a.store.KnowledgeFeedback(r.Context(), project, version, before)
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, items)
}

func (a *aegissAPI) postKnowledgeFeedback(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	version, ok := aegissID(w, r, "version")
	if !ok {
		return
	}
	var req db.KnowledgeFeedbackInput
	if !aegissDecode(w, r, &req) {
		return
	}
	req.ProjectID, req.VersionID, req.Operator = project, version, "operator"
	var (
		item *db.KnowledgeFeedback
		err  error
	)
	if req.Kind == "cited" {
		item, err = a.store.CiteKnowledge(r.Context(), req)
	} else {
		item, err = a.store.RecordKnowledgeFeedback(r.Context(), req)
	}
	if err != nil {
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) taskKnowledgeQuality(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	var revision int64
	if v := r.URL.Query().Get("revision"); v != "" {
		revision, err = strconv.ParseInt(v, 10, 64)
		if err != nil || revision <= 0 {
			aegissError(w, http.StatusBadRequest, "invalid_revision")
			return
		}
	}
	quality, err := a.store.KnowledgeQualityAtRevision(r.Context(), exp.ProjectID, id, revision)
	if err != nil {
		a.researchError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(quality)
}

func (a *aegissAPI) listTaskCitations(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	exp, err := a.store.GetExploration(r.Context(), id)
	if err != nil || exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	raw, err := a.store.KnowledgeCitations(r.Context(), exp.ProjectID, id)
	if err != nil {
		a.researchError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func projectVersion(w http.ResponseWriter, r *http.Request) (int64, int64, bool) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return 0, 0, false
	}
	version, ok := aegissID(w, r, "version")
	return project, version, ok
}

func (a *aegissAPI) setResearchSeriesTurbo(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	seriesID, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	var req struct {
		TurboMode *bool `json:"turbo_mode"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.TurboMode == nil {
		aegissError(w, http.StatusUnprocessableEntity, "turbo_mode_required")
		return
	}
	series, syncedTasks, err := a.store.SetResearchSeriesTurboMode(r.Context(), project, seriesID, *req.TurboMode)
	if err != nil {
		a.researchError(w, err)
		return
	}
	summary := "Operator disabled series Turbo mode; future periods and active tasks follow default governance policies."
	if *req.TurboMode {
		summary = "Operator enabled series Turbo mode; authorized trading skills (tether-wdk, polymarket_trade, kalshi_trade) may execute autonomously within enabled tool permissions."
	}
	if a.live != nil {
		for _, expID := range syncedTasks {
			a.live.SyncTurboMode(expID, *req.TurboMode)
			a.live.emitExpActivity(context.Background(), expID, db.Activity{
				Worker:  "operator",
				Kind:    "notice",
				Summary: summary,
			})
			if exp, eerr := a.store.GetExploration(r.Context(), expID); eerr == nil && exp != nil && exp.Status == "open" {
				a.live.Wake(expID, agentrt.TriggerEvent{Kind: "hint", Detail: summary})
			}
		}
	}
	aegissJSON(w, http.StatusOK, map[string]any{"series": series, "synced_tasks": syncedTasks})
}

func (a *aegissAPI) updateResearchPeriodScope(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	seriesID, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	periodID, ok := aegissID(w, r, "period")
	if !ok {
		return
	}
	var raw map[string]json.RawMessage
	if !aegissDecodeLimit(w, r, &raw, 256<<10) || raw == nil {
		return
	}
	var patch db.ResearchPeriodScopePatch
	body, _ := json.Marshal(raw)
	if err := json.Unmarshal(body, &patch); err != nil {
		a.researchError(w, db.ErrResearch)
		return
	}
	if _, hasSources := raw["sources"]; hasSources {
		patch.HasSources = true
	}
	period, err := a.store.UpdateResearchPeriodScope(r.Context(), project, seriesID, periodID, patch, "operator")
	if err != nil {
		a.researchError(w, err)
		return
	}
	if period.ExplorationID != nil && a.live != nil {
		if patch.TurboMode != nil {
			a.live.SyncTurboMode(*period.ExplorationID, *patch.TurboMode)
		}
		if exp, eerr := a.store.GetExploration(r.Context(), *period.ExplorationID); eerr == nil && exp != nil && exp.Status == "open" {
			detail := "Operator updated period research scope/sources; re-read research_context and resubmit."
			if patch.TurboMode != nil {
				if *patch.TurboMode {
					detail += " Turbo mode is now enabled for this task."
				} else {
					detail += " Turbo mode is now disabled for this task."
				}
			}
			a.live.Wake(*period.ExplorationID, agentrt.TriggerEvent{
				Kind:   "hint",
				Detail: detail,
			})
		}
	}
	aegissJSON(w, 200, map[string]any{"period": period})
}

func (a *aegissAPI) revalidateResearchPeriod(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	seriesID, ok := aegissID(w, r, "series")
	if !ok {
		return
	}
	periodID, ok := aegissID(w, r, "period")
	if !ok {
		return
	}
	var ctx = r.Context()
	if periods, pErr := a.store.ResearchPeriods(ctx, project, seriesID); pErr == nil {
		for _, p := range periods {
			if p.ID == periodID && p.ExplorationID != nil {
				ctx = a.withTaskReportDir(ctx, *p.ExplorationID)
				break
			}
		}
	}
	version, validation, err := a.store.RevalidateLatestResearchDraft(ctx, project, seriesID, periodID)
	if err != nil {
		if version != nil {
			aegissJSON(w, http.StatusUnprocessableEntity, map[string]any{"version": version, "validation": validation, "code": "invalid_research"})
			return
		}
		a.researchError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"version": version, "validation": validation})
}

func (a *aegissAPI) probeResearchSourcesAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := aegissID(w, r, "project"); !ok {
		return
	}
	var req struct {
		Sources []db.ResearchSourceRef `json:"sources"`
		URLs    []string               `json:"urls"`
	}
	if !aegissDecodeLimit(w, r, &req, 64<<10) {
		return
	}
	refs := req.Sources
	if len(refs) == 0 && len(req.URLs) > 0 {
		for i, u := range req.URLs {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			refs = append(refs, db.ResearchSourceRef{
				ID:   fmt.Sprintf("u%d", i+1),
				URL:  u,
				Kind: db.ResearchSourceKindWebpage,
			})
		}
	}
	if len(refs) > 16 {
		aegissError(w, http.StatusUnprocessableEntity, "too_many_sources")
		return
	}
	results := probeResearchSources(r.Context(), refs)
	aegissJSON(w, 200, map[string]any{"results": results})
}
