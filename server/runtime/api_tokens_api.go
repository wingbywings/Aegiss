package runtimeapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (a *aegissAPI) registerAPITokens(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/tokens", a.auth(a.listAPITokens))
	mux.HandleFunc("POST /api/v1/tokens", a.auth(a.createAPIToken))
	mux.HandleFunc("POST /api/v1/tokens/{id}/revoke", a.auth(a.revokeAPIToken))
	mux.HandleFunc("DELETE /api/v1/tokens/{id}", a.auth(a.deleteAPIToken))
	mux.HandleFunc("GET /api/v1/mcp/audit", a.auth(a.listMCPAudit))
}

func (a *aegissAPI) listAPITokens(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListAPITokens(r.Context(), queryProjectID(r))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) createAPIToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID     *int64   `json:"project_id"`
		Name          string   `json:"name"`
		Scopes        []string `json:"scopes"`
		MaxActiveRuns int      `json:"max_active_runs"`
		ExpiresInDays int      `json:"expires_in_days"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	tok, plaintext, err := a.store.CreateAPIToken(r.Context(), req.ProjectID, req.Name, req.Scopes, req.MaxActiveRuns, expiresAt)
	if err != nil {
		aegissError(w, http.StatusBadRequest, err.Error())
		return
	}
	aegissJSON(w, http.StatusCreated, map[string]any{
		"token":     tok,
		"plaintext": plaintext,
	})
}

func (a *aegissAPI) revokeAPIToken(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.store.RevokeAPIToken(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"revoked": id})
}

func (a *aegissAPI) deleteAPIToken(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if err := a.store.DeleteAPIToken(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (a *aegissAPI) listMCPAudit(w http.ResponseWriter, r *http.Request) {
	var tokenID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("token_id")); raw != "" {
		tokenID, _ = strconv.ParseInt(raw, 10, 64)
	}
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	items, err := a.store.ListMCPAudit(r.Context(), queryProjectID(r), tokenID, limit)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}
