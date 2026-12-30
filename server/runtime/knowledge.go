package runtimeapi

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
)

func (a *aegissAPI) registerKnowledge(mux *http.ServeMux) {
	const base = "/api/v1/projects/{project}/knowledge"
	for _, action := range []string{
		"GET " + base, "POST " + base,
		"GET " + base + "/recall", "GET " + base + "/settings", "PUT " + base + "/settings",
		"GET " + base + "/dependencies",
		"POST " + base + "/extract", "GET " + base + "/extract", "POST " + base + "/archive-copies",
		"POST " + base + "/draft",
		"POST " + base + "/align", "GET " + base + "/alignment-check",
		"POST " + base + "/{version}/draft",
		"GET " + base + "/audit-settings", "PUT " + base + "/audit-settings",
		"GET " + base + "/audit", "POST " + base + "/audit",
		"POST " + base + "/audit/dismiss",
		"POST " + base + "/{version}/review",
		"POST " + base + "/{version}/withdraw",
		"POST " + base + "/{version}/reject",
		"POST " + base + "/{version}/merge",
		"GET " + base + "/{version}/uses",
	} {
		mux.HandleFunc(action, a.auth(a.knowledge))
	}
	mux.HandleFunc("GET "+base+"/{version}/feedback", a.auth(a.listKnowledgeFeedback))
	mux.HandleFunc("POST "+base+"/{version}/feedback", a.auth(a.postKnowledgeFeedback))
	mux.HandleFunc("GET /api/v1/explorations/{id}/knowledge-citations", a.auth(a.listTaskCitations))
	mux.HandleFunc("GET /api/v1/explorations/{id}/knowledge-quality", a.auth(a.taskKnowledgeQuality))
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
		a.planResponse(w, nil, err)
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
		a.planResponse(w, nil, err)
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
		a.planResponse(w, nil, err)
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
		a.planResponse(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (a *aegissAPI) knowledge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	var id int64
	if r.PathValue("version") != "" {
		id, ok = aegissID(w, r, "version")
		if !ok {
			return
		}
	}
	q := db.KnowledgeQuery{Query: r.URL.Query().Get("q"), Status: r.URL.Query().Get("status"), Mode: r.URL.Query().Get("mode")}
	for key, ptr := range map[string]*int64{"before": &q.Before, "task": &q.Task, "entity": &q.Entity, "id": &q.ID} {
		if value := r.URL.Query().Get(key); value != "" {
			n, e := strconv.ParseInt(value, 10, 64)
			if e != nil || n < 0 {
				aegissError(w, 400, "invalid_parameter")
				return
			}
			*ptr = n
		}
	}
	send := func(value any, err error) {
		switch {
		case errors.Is(err, db.ErrMemoryDisabled):
			aegissError(w, http.StatusForbidden, "memory_disabled")
		case errors.Is(err, db.ErrAuditDisabled):
			aegissError(w, 403, "manual_audit_disabled")
		case errors.Is(err, db.ErrKnowledge):
			aegissError(w, 422, "invalid_knowledge")
		case errors.Is(err, db.ErrAegissStale):
			aegissError(w, 409, "knowledge_changed")
		case err != nil:
			aegissStoreError(w, err)
		default:
			aegissJSON(w, 200, value)
		}
	}
	// Compare against the persisted switches, never a client-reported transition.
	// Both save methods also enforce the revision if another writer wins during validation.
	canSave := func(err error, current, revision int, enabling bool) bool {
		if err != nil {
			send(nil, err)
			return false
		}
		if current != revision {
			send(nil, db.ErrAegissStale)
			return false
		}
		if !enabling {
			return true
		}
		_, err = memoryModel(ctx, a.live.engine.Load())
		if code := memoryDependencyCode(err); code != "" {
			aegissError(w, http.StatusServiceUnavailable, code)
			return false
		}
		if err != nil {
			send(nil, err)
			return false
		}
		return true
	}
	switch path.Base(r.URL.Path) {
	case "dependencies":
		if _, err := a.store.KnowledgeSettings(ctx, p); err != nil {
			send(nil, err)
			return
		}
		pool, err := memoryModel(ctx, a.live.engine.Load())
		if code := memoryDependencyCode(err); code != "" {
			send(map[string]any{"ready": false, "code": code}, nil)
		} else if err != nil {
			send(nil, err)
		} else {
			send(map[string]any{"ready": true, "model": pool.Head().Name}, nil)
		}
	case "recall":
		recall, audit, err := a.store.KnowledgeRecallStatus(ctx, p)
		if err != nil {
			send(nil, err)
			return
		}
		status := map[string]any{"mode": "basic", "enabled": recall}
		if audit {
			status["audit_enabled"] = true
		}
		if idx := a.engine.KnowledgeIndex(p); recall && idx != nil && idx.ProjectID == p {
			if indexed, total, err := a.store.KnowledgeCoverage(ctx, idx); err == nil {
				status["model"], status["indexed"], status["total"] = idx.Model, indexed, total
				if idx.BackingOff() {
					status["degraded"] = true
				} else if indexed > 0 {
					status["mode"] = "hybrid"
				}
			} else {
				status["degraded"] = true
			}
		} else if recall && a.embeddingSource.Serves(p) {
			status["degraded"] = true
		}
		send(status, nil)
	case "audit-settings":
		if r.Method == "GET" {
			send(a.store.AuditSettings(ctx, p))
			return
		}
		var cfg db.AuditSettings
		if !aegissDecode(w, r, &cfg) {
			return
		}
		memory, err := a.store.KnowledgeSettings(ctx, p)
		if err != nil {
			send(nil, err)
			return
		}
		if !memory.Recall {
			send(nil, db.ErrMemoryDisabled)
			return
		}
		prev, err := a.store.AuditSettings(ctx, p)
		enabling := cfg.OnChange && !prev.OnChange || cfg.Daily && !prev.Daily ||
			cfg.Weekly && !prev.Weekly || cfg.Manual && !prev.Manual
		if canSave(err, prev.Revision, cfg.Revision, cfg.AIEnabled && (!prev.AIEnabled || enabling)) {
			send(a.store.SaveAuditSettings(ctx, p, cfg))
		}
	case "audit":
		if r.Method == "GET" {
			send(a.store.AuditOverview(ctx, p, q.Before, q.ID))
			return
		}
		var form struct {
			Target int64 `json:"target"`
		}
		if !aegissDecode(w, r, &form) {
			return
		}
		run, err := a.store.QueueAudit(ctx, p, form.Target)
		send(map[string]int64{"id": run}, err)
	case "dismiss":
		var pair struct {
			Hi int64 `json:"hi"`
			Lo int64 `json:"lo"`
		}
		if !aegissDecode(w, r, &pair) {
			return
		}
		send(map[string]bool{"dismissed": true}, a.store.DismissAudit(ctx, p, pair.Hi, pair.Lo))
	case "alignment-check":
		send(a.store.KnowledgeReviewIssues(ctx, p, q.Before))
	case "draft":
		var req agentrt.KnowledgeDraftRequest
		if id != 0 {
			var opts struct {
				Locale string `json:"locale"`
				Offset int    `json:"offset_minutes"`
			}
			if !aegissDecode(w, r, &opts) {
				return
			}
			draft, err := a.store.ExtractionDraft(ctx, p, id)
			if err != nil {
				send(nil, err)
				return
			}
			if draft != nil {
				send(agentrt.KnowledgeDraftResponse{Draft: draft}, nil)
				return
			}
			candidate, err := a.store.PendingKnowledge(ctx, p, id)
			if err != nil {
				send(nil, err)
				return
			}
			req.Locale, req.Offset, req.Candidate = opts.Locale, opts.Offset, &candidate
		} else {
			if !aegissDecode(w, r, &req) {
				return
			}
			if _, err := a.store.KnowledgeSettings(ctx, p); err != nil {
				send(nil, err)
				return
			}
		}
		engine := a.live.engine.Load()
		ctx, cancel := context.WithTimeout(ctx, engine.ModelCallTimeout())
		defer cancel()
		ctx, provider, clean, thinking, err := memoryAgent(ctx, engine, p)
		if memoryDependencyCode(err) != "" {
			aegissError(w, http.StatusServiceUnavailable, "no_llm_configured")
			return
		}
		if err != nil {
			send(nil, err)
			return
		}
		req.Thinking = thinking
		text := req.Message
		if req.Candidate != nil {
			text = req.Candidate.Body
		} else if req.Previous != nil {
			text += " " + req.Previous.Subject + " " + req.Previous.Body
		}
		if len(text) <= 16000 && !strings.ContainsRune(text, 0) {
			req.References, err = a.store.KnowledgeReferences(ctx, p, text, clean)
			if err != nil {
				send(nil, err)
				return
			}
		}
		out, err := agentrt.DraftKnowledge(ctx, provider, req, clean)
		if err != nil && !errors.Is(err, db.ErrKnowledge) {
			aegissDraftError(w, http.StatusBadGateway, "knowledge_draft_failed", err)
			return
		}
		send(out, err)
	case "settings":
		if r.Method == "GET" {
			send(a.store.KnowledgeSettings(ctx, p))
			return
		}
		var settings db.KnowledgeSettings
		if !aegissDecode(w, r, &settings) {
			return
		}
		prev, err := a.store.KnowledgeSettings(ctx, p)
		enabling := settings.Recall && (!prev.Recall || settings.Extract && !prev.Extract)
		if canSave(err, prev.Revision, settings.Revision, enabling) {
			saved, err := a.store.SaveKnowledgeSettings(ctx, p, settings)
			if err == nil && !saved.Recall {
				a.live.stopProjectAudit(p)
			}
			send(saved, err)
		}
	case "extract", "archive-copies":
		if r.Method == "GET" {
			send(a.store.ExtractionStatus(ctx, p, q.Task))
			return
		}
		var form struct {
			Task int64 `json:"task"`
		}
		if !aegissDecode(w, r, &form) {
			return
		}
		if path.Base(r.URL.Path) == "archive-copies" {
			n, err := a.store.ArchiveLegacyCopies(ctx, p, form.Task)
			send(map[string]int64{"archived": n}, err)
			return
		}
		if _, err := memoryModel(ctx, a.live.engine.Load()); err != nil {
			if code := memoryDependencyCode(err); code != "" {
				aegissError(w, 503, code)
			} else {
				send(nil, err)
			}
			return
		}
		send(map[string]string{"state": "queued"}, a.store.QueueExtraction(ctx, p, form.Task))
	case "uses":
		send(a.store.KnowledgeUses(ctx, p, id, q.Before))
	case "withdraw", "reject":
		send(map[string]int64{"id": id}, a.store.CloseKnowledge(ctx, p, id, strings.HasSuffix(r.URL.Path, "/reject")))
	case "merge":
		var form struct {
			Target int64 `json:"target"`
		}
		if !aegissDecode(w, r, &form) {
			return
		}
		send(map[string]int64{"id": id, "merged_into": form.Target}, a.store.MergeKnowledgeCandidate(ctx, p, id, form.Target))
	default:
		if r.Method == "GET" {
			q.Index = a.engine.KnowledgeIndex(p)
			send(a.store.Knowledge(ctx, p, q, nil))
			return
		}
		var f db.KnowledgeForm
		if !aegissDecode(w, r, &f) {
			return
		}
		var clean func(string) string
		if a.engine.Memory != nil {
			var err error
			clean, err = a.engine.Memory.ProjectRedactor(ctx, p)
			if err != nil {
				send(nil, err)
				return
			}
		}
		if err := f.Normalize(clean); err != nil {
			send(nil, err)
			return
		}
		if path.Base(r.URL.Path) == "align" {
			send(a.store.PreviewKnowledge(ctx, p, q.ID, f))
			return
		}
		next, err := a.store.VerifyKnowledge(ctx, p, id, f)
		send(map[string]int64{"id": next}, err)
	}
}
