package runtimeapi

import (
	"errors"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/intercept"
)

func (a *aegissAPI) registerApprovals(mux *http.ServeMux) {
	for _, route := range []string{"GET /api/v1/approvals/jev", "POST /api/v1/approvals/jev", "PUT /api/v1/approvals/jev/{id}", "DELETE /api/v1/approvals/jev/{id}", "POST /api/v1/approvals/jev/test", "POST /api/v1/approvals/jev/models"} {
		mux.HandleFunc(route, a.auth(a.jevInstances))
	}
	mux.HandleFunc("POST /api/v1/approvals/jev/simulate", a.auth(a.simulateJev))
	mux.HandleFunc("GET /api/v1/approvals/usage", a.auth(a.approvalUsage))
	mux.HandleFunc("GET /api/v1/approvals/pending-summary", a.auth(a.approvalPending))
	mux.HandleFunc("GET /api/v1/approvals/requests/{id}/execution", a.auth(a.approvalDetail))
	mux.HandleFunc("GET /api/v1/approvals/config", a.auth(a.approvalConfig))
	mux.HandleFunc("PUT /api/v1/approvals/config", a.auth(a.approvalConfig))
	mux.HandleFunc("GET /api/v1/approvals/requests/{id}", a.auth(a.approvalDetail))
	mux.HandleFunc("GET /api/v1/approvals/rules", a.auth(a.listApprovalRules))
	mux.HandleFunc("POST /api/v1/approvals/rules", a.auth(a.saveApprovalRule))
	mux.HandleFunc("PUT /api/v1/approvals/rules/{id}", a.auth(a.saveApprovalRule))
	mux.HandleFunc("DELETE /api/v1/approvals/rules/{id}", a.auth(a.deleteApprovalRule))
	mux.HandleFunc("GET /api/v1/approvals/requests", a.auth(a.listApprovalRequests))
	mux.HandleFunc("POST /api/v1/approvals/requests/{id}/{decision}", a.auth(a.decideApprovalRequest))
}

func (a *aegissAPI) listApprovalRules(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListApprovalRules(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) saveApprovalRule(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("project_id") {
		aegissError(w, 400, "approval_rules_are_global")
		return
	}
	var id int64
	if raw := r.PathValue("id"); raw != "" {
		var ok bool
		if id, ok = aegissID(w, r, "id"); !ok {
			return
		}
	}
	rule := &db.ApprovalRule{Enabled: true, ToolMatch: "glob", MatchType: "regex", TimeoutEnabled: true, TimeoutSeconds: 600, TimeoutAction: "deny"}
	if !aegissDecode(w, r, rule) {
		return
	}
	rule.ID = id
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.ToolMatch == "glob" {
		rule.ToolPattern = strings.TrimSpace(rule.ToolPattern)
		if rule.ToolPattern == "" {
			rule.ToolPattern = "*"
		}
	} else if rule.ToolPattern == "" {
		aegissError(w, 400, "invalid_tool_pattern")
		return
	}
	if rule.MatchType == "legacy" && id != 0 {
		rule.MatchType = "regex"
		if _, err := regexp.Compile(rule.ArgPattern); err != nil {
			rule.MatchType = "string"
		}
	}
	if err := intercept.ValidateRule(rule); err != nil {
		aegissError(w, 400, err.Error())
		return
	}
	savedID, err := a.store.SaveApprovalRule(r.Context(), rule)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	rule.ID = savedID
	a.live.Coordinator().InvalidateCache()
	aegissJSON(w, http.StatusOK, rule)
}

func (a *aegissAPI) deleteApprovalRule(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.store.DeleteApprovalRule(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.live.Coordinator().InvalidateCache()
	aegissJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (a *aegissAPI) approvalUsage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	days := 30
	if raw := q.Get("days"); raw != "" {
		days, _ = strconv.Atoi(raw)
	}
	if days < 1 || days > 366 || len(q.Get("reviewer")) > 128 {
		aegissError(w, 400, "invalid_usage_filter")
		return
	}
	usage, err := a.store.JudgeUsageStats(r.Context(), days, q.Get("reviewer"))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, usage)
}
func (a *aegissAPI) approvalPending(w http.ResponseWriter, r *http.Request) {
	var project, task int64
	for name, dst := range map[string]*int64{"project_id": &project, "exploration_id": &task} {
		if raw := r.URL.Query().Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				aegissError(w, 400, "invalid_filter")
				return
			}
			*dst = n
		}
	}
	counts, err := a.store.PendingByWorker(r.Context(), project, task)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	aegissJSON(w, 200, map[string]any{"pending": total, "workers": counts})
}

func (a *aegissAPI) listApprovalRequests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for _, key := range []string{"from", "to"} {
		if day := q.Get(key); day != "" {
			if _, err := time.Parse(time.DateOnly, day); err != nil || strings.HasPrefix(day, "0000") {
				aegissError(w, 400, "invalid_date")
				return
			}
		}
	}
	if q.Get("to") != "" && q.Get("from") > q.Get("to") {
		aegissError(w, 400, "invalid_date_range")
		return
	}
	f := db.ApprovalFilter{From: q.Get("from"), To: q.Get("to"), Status: q.Get("status"), Source: q.Get("source"), Query: q.Get("q"), Page: 1, Size: 100}
	for key, ptr := range map[string]*int64{"project_id": &f.Project, "exploration_id": &f.Exploration, "conversation_id": &f.Conversation} {
		if q.Get(key) != "" {
			n, err := strconv.ParseInt(q.Get(key), 10, 64)
			if err != nil || n < 0 {
				aegissError(w, 400, "invalid_filter")
				return
			}
			*ptr = n
		}
	}
	for key, ptr := range map[string]*int{"page": &f.Page, "size": &f.Size} {
		if q.Get(key) != "" {
			n, err := strconv.Atoi(q.Get(key))
			if err != nil || n < 1 || n > 10000000 {
				aegissError(w, 400, "invalid_page")
				return
			}
			*ptr = n
		}
	}
	page, err := a.store.ApprovalHistory(r.Context(), f)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, page)
}

func (a *aegissAPI) approvalDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	item, err := a.store.GetApprovalRequest(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if item == nil {
		aegissError(w, 404, "not_found")
		return
	}
	if strings.HasSuffix(r.Pattern, "/execution") {
		au := item.Audit
		if au == nil || au.Correlation != "exact" || au.RunID == "" || au.ToolUseID == "" {
			aegissError(w, 409, "execution_unavailable")
			return
		}
		aegissJSON(w, 200, map[string]any{"id": item.ID, "project_id": item.ProjectID, "exploration_id": item.ExplorationID, "conversation_id": item.ConversationID, "worker": item.Worker, "run_id": au.RunID, "tool_use_id": au.ToolUseID, "tool": item.Tool, "input": item.Input, "status": au.ExecutionStatus, "output": au.Output, "truncated": au.OutputTruncated, "action": au.EffectiveAction})
		return
	}
	if item.Audit != nil && item.Audit.ReviewID != "" {
		item.JudgeAttempts, err = a.store.JudgeAttempts(r.Context(), item.Audit.ReviewID)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	aegissJSON(w, 200, item)
}

func (a *aegissAPI) approvalConfig(w http.ResponseWriter, r *http.Request) {
	c := a.live.Coordinator()
	if r.Method == http.MethodPut {
		cfg := intercept.DefaultConfig()
		if !aegissDecode(w, r, &cfg) {
			return
		}
		if err := cfg.Validate(); err != nil {
			aegissError(w, 400, err.Error())
			return
		}
		a.live.jevMu.Lock()
		defer a.live.jevMu.Unlock()
		if cfg.Judge.JevID != "" {
			if _, err := a.live.jevConfig(cfg.Judge.JevID); err != nil {
				aegissError(w, 400, "jev_missing")
				return
			}
		} else if cfg.Judge.Enabled && cfg.Judge.Jev && strings.TrimSpace(os.Getenv("AEGISS_JEV_API_KEY")) == "" {
			aegissError(w, 400, "AEGISS_JEV_API_KEY required")
			return
		}
		if cfg.Judge.Enabled && !cfg.Judge.Jev && cfg.Judge.ProfileID > 0 {
			found := false
			for _, m := range a.engine.ResolveAllPlanningModels(r.Context()) {
				if m.ProfileID == cfg.Judge.ProfileID {
					found = true
					break
				}
			}
			if !found {
				aegissError(w, 400, "approval_model_unavailable")
				return
			}
		}
		if err := c.SaveConfig(r.Context(), cfg); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	cfg, err := c.Config(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	usage, err := a.store.ApprovalJudgeUsage(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"config": cfg, "usage": usage, "default_prompt": intercept.DefaultJudgePrompt, "jev_available": strings.TrimSpace(os.Getenv("AEGISS_JEV_API_KEY")) != ""})
}

func (a *aegissAPI) decideApprovalRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	decision := r.PathValue("decision")
	if decision != "approve" && decision != "deny" {
		aegissError(w, http.StatusNotFound, "unknown_decision")
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	updated, err := a.live.coordinator.Resolve(r.Context(), id, decision == "approve", req.Note)
	if err != nil {
		if errors.Is(err, db.ErrApprovalRequestNotFound) {
			aegissError(w, http.StatusNotFound, "not_found")
			return
		}
		if errors.Is(err, db.ErrApprovalAlreadyDecided) {
			aegissError(w, http.StatusConflict, "already_decided")
			return
		}
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, updated)
}
