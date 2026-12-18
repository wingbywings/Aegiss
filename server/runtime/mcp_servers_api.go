package runtimeapi

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) registerMCPServers(mux *http.ServeMux) {
	for _, verb := range []string{"GET", "PUT"} {
		mux.HandleFunc(verb+" /api/v1/role-models/{role}/mcp", a.auth(a.agentMCP))
		mux.HandleFunc(verb+" /api/v1/projects/{project}/chat-agents/{agent}/mcp", a.auth(a.agentMCP))
	}
	mux.HandleFunc("POST /api/v1/mcp-servers/test", a.auth(a.testMCPServer))
	mux.HandleFunc("POST /api/v1/mcp-servers/{id}/test", a.auth(a.testMCPServer))
	mux.HandleFunc("PATCH /api/v1/mcp-servers/{id}", a.auth(a.toggleMCPServer))
	mux.HandleFunc("GET /api/v1/mcp-calls", a.auth(a.mcpCalls))
	mux.HandleFunc("GET /api/v1/mcp-servers", a.auth(a.listMCPServers))
	mux.HandleFunc("POST /api/v1/mcp-servers", a.auth(a.saveMCPServer))
	mux.HandleFunc("PUT /api/v1/mcp-servers/{id}", a.auth(a.saveMCPServer))
	mux.HandleFunc("DELETE /api/v1/mcp-servers/{id}", a.auth(a.deleteMCPServer))
	mux.HandleFunc("POST /api/v1/mcp-servers/{id}/discover", a.auth(a.discoverMCPServer))
}

func queryProjectID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func (a *aegissAPI) listMCPServers(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListMCPServers(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	for _, srv := range items {
		srv.Discovery = a.live.discovery.status(srv)
		redactMCP(srv)
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

type mcpServerPayload struct {
	BearerID      int64             `json:"bearer_id"`
	BearerVersion int64             `json:"bearer_version"`
	ProjectIDs    []int64           `json:"project_ids"`
	SaveSnapshots *bool             `json:"save_snapshots"`
	Headers       map[string]string `json:"headers"`
	KeepEndpoint  bool              `json:"keep_endpoint"`
	UpdatedAt     time.Time         `json:"updated_at"`
	Name          string            `json:"name"`
	Transport     string            `json:"transport"`
	URL           string            `json:"url"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	Insecure      bool              `json:"insecure"`
	Enabled       *bool             `json:"enabled"`
}

func (a *aegissAPI) readMCPDefinition(w http.ResponseWriter, r *http.Request) *db.MCPServer {
	var id int64
	if raw := r.PathValue("id"); raw != "" {
		var ok bool
		if id, ok = aegissID(w, r, "id"); !ok {
			return nil
		}
	}
	var req mcpServerPayload
	if !aegissDecode(w, r, &req) {
		return nil
	}
	var previous *db.MCPServer
	if id != 0 {
		var err error
		previous, err = a.store.GetMCPServer(r.Context(), id)
		if err != nil {
			aegissStoreError(w, err)
			return nil
		}
		if previous == nil {
			aegissError(w, 404, "not_found")
			return nil
		}
		if !req.UpdatedAt.IsZero() && !previous.UpdatedAt.Equal(req.UpdatedAt) {
			aegissError(w, 409, "mcp_changed")
			return nil
		}
	}
	item, problem := req.definition(previous)
	if problem != "" {
		aegissError(w, 422, problem)
		return nil
	}
	return item
}

func (a *aegissAPI) testMCPServer(w http.ResponseWriter, r *http.Request) {
	item := a.readMCPDefinition(w, r)
	if item == nil {
		return
	}
	tools, ok := a.probeMCP(w, r, item)
	if ok {
		aegissJSON(w, 200, map[string]any{"tools": tools})
	}
}

func (a *aegissAPI) saveMCPServer(w http.ResponseWriter, r *http.Request) {
	item := a.readMCPDefinition(w, r)
	if item == nil {
		return
	}
	if _, err := a.engine.MCPConnection(r.Context(), item); err != nil {
		aegissError(w, 422, "invalid_mcp_credential")
		return
	}
	savedID, err := a.store.SaveMCPServer(r.Context(), item)
	if err != nil {
		aegissError(w, 409, "invalid_or_duplicate_mcp")
		return
	}
	saved, err := a.store.GetMCPServer(r.Context(), savedID)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if saved == nil {
		aegissError(w, 404, "not_found")
		return
	}
	a.live.discovery.enqueue(saved)
	saved.Discovery = a.live.discovery.status(saved)
	redactMCP(saved)
	aegissJSON(w, http.StatusOK, saved)
}

func (a *aegissAPI) deleteMCPServer(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	err := a.store.DeleteMCPServer(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.live.discovery.forget(id)
	aegissJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (a *aegissAPI) discoverMCPServer(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	srv, err := a.store.GetMCPServer(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if srv == nil || !srv.Enabled {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	tools, ok := a.probeMCP(w, r, srv)
	if !ok {
		return
	}
	err = a.store.CacheMCPTools(r.Context(), srv, tools)
	if err != nil {
		aegissError(w, 409, "mcp_changed")
		return
	}
	a.live.discovery.forget(id)
	srv.Tools = tools
	redactMCP(srv)
	aegissJSON(w, 200, map[string]any{"server": srv, "tools": tools})
}

func redactMCP(m *db.MCPServer) {
	m.Args = nil
	m.Env = nil
	m.Command = ""
	u, err := url.Parse(m.URL)
	m.URL = ""
	if err == nil && u.Host != "" {
		m.URL = u.Scheme + "://" + u.Host
	}
}

func agentBindingTarget(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	agent := db.SessionAgentKey(r.PathValue("role"))
	var project int64
	if r.PathValue("project") != "" {
		var ok bool
		project, ok = aegissID(w, r, "project")
		if !ok {
			return 0, "", false
		}
		agent = r.PathValue("agent")
		if !db.ValidAgentTemplateKey(agent) {
			aegissError(w, 422, "invalid_agent")
			return 0, "", false
		}
	}
	if agent == "" {
		aegissError(w, 422, "invalid_agent")
		return 0, "", false
	}
	return project, agent, true
}

func (a *aegissAPI) agentMCP(w http.ResponseWriter, r *http.Request) {
	project, agent, ok := agentBindingTarget(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPut {
		expected, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var req struct {
			Services []db.MCPGrant `json:"services"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		err := a.store.SaveMCPSelection(r.Context(), project, agent, expected, req.Services)
		if errors.Is(err, db.ErrInvalidMCPGrant) {
			aegissError(w, 422, "invalid_mcp_grant")
			return
		}
		if err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	data, err := a.store.MCPSelection(r.Context(), project, agent)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, 200, data.Revision, data)
}

func (a *aegissAPI) mcpCalls(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.RecentMCPCalls(r.Context())
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, map[string]any{"items": items})
}

func (a *aegissAPI) toggleMCPServer(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		aegissError(w, 422, "invalid_mcp_status")
		return
	}
	if err := a.store.SetMCPEnabled(r.Context(), id, *req.Enabled); err != nil {
		aegissStoreError(w, err)
		return
	}
	if *req.Enabled {
		if s, err := a.store.GetMCPServer(r.Context(), id); err == nil {
			a.live.discovery.enqueue(s)
		}
	} else {
		a.live.discovery.forget(id)
	}
	aegissJSON(w, 200, map[string]any{"id": id})
}

var mcpEnvKey = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func (req mcpServerPayload) definition(old *db.MCPServer) (*db.MCPServer, string) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 || strings.ContainsAny(name, "\r\n\x00") {
		return nil, "invalid_mcp_name"
	}
	m := &db.MCPServer{Name: name, Transport: req.Transport, Enabled: true,
		URL: strings.TrimSpace(req.URL), Command: strings.TrimSpace(req.Command), Args: req.Args, Env: req.Env, Insecure: req.Insecure}
	if old != nil {
		m.ID, m.UpdatedAt, m.Enabled = old.ID, old.UpdatedAt, old.Enabled
		m.ProjectIDs, m.SaveSnapshots = old.ProjectIDs, old.SaveSnapshots
	}
	// A legacy client omitting scope must never broaden an existing grant.
	if req.ProjectIDs != nil {
		m.ProjectIDs = req.ProjectIDs
	}
	if req.SaveSnapshots != nil {
		m.SaveSnapshots = *req.SaveSnapshots
	}
	if len(m.ProjectIDs) == 0 && m.SaveSnapshots {
		return nil, "invalid_mcp_scope"
	}
	seenProjects := map[int64]bool{}
	for _, id := range m.ProjectIDs {
		if id <= 0 || seenProjects[id] {
			return nil, "invalid_mcp_scope"
		}
		seenProjects[id] = true
	}
	if req.Enabled != nil {
		m.Enabled = *req.Enabled
	}
	if req.Headers != nil {
		if m.Env != nil || m.Transport == "stdio" {
			return nil, "invalid_mcp_headers"
		}
		m.Env = req.Headers
	}
	// Masked fields are never sent back to the browser. Secret values can only be
	// retained with the original destination and transport, including TLS policy.
	if req.KeepEndpoint {
		if old == nil || m.Transport != old.Transport || m.URL != "" || m.Command != "" || m.Args != nil || m.Insecure != old.Insecure {
			return nil, "invalid_mcp_endpoint"
		}
		m.URL, m.Command, m.Args = old.URL, old.Command, old.Args
		if m.Env == nil {
			m.Env = old.Env
			if old.BearerID != 0 && (len(m.ProjectIDs) != 1 || m.ProjectIDs[0] != old.ProjectIDs[0]) {
				return nil, "invalid_mcp_credential"
			}
			m.BearerID, m.BearerVersion = old.BearerID, old.BearerVersion
		}
	}
	if req.BearerID != 0 || req.BearerVersion != 0 {
		if req.BearerID <= 0 || req.BearerVersion <= 0 || len(m.ProjectIDs) != 1 || m.Insecure || !strings.HasPrefix(strings.ToLower(m.URL), "https://") || (req.KeepEndpoint && req.Headers == nil) {
			return nil, "invalid_mcp_credential"
		}
		for key := range m.Env {
			if strings.EqualFold(key, "authorization") {
				return nil, "invalid_mcp_credential"
			}
		}
		m.BearerID, m.BearerVersion = req.BearerID, req.BearerVersion
	}
	switch m.Transport {
	case "stdio":
		if m.Command == "" || m.URL != "" || m.Insecure || strings.ContainsAny(m.Command, "\r\n\x00") {
			return nil, "invalid_mcp_command"
		}
		for _, arg := range m.Args {
			if strings.ContainsRune(arg, 0) {
				return nil, "invalid_mcp_command"
			}
		}
		for k, v := range m.Env {
			if !mcpEnvKey.MatchString(k) || strings.ContainsRune(v, 0) {
				return nil, "invalid_mcp_env"
			}
		}
	case "http", "sse":
		u, err := url.Parse(m.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" || m.Command != "" || len(m.Args) > 0 || (m.Insecure && u.Scheme != "https") {
			return nil, "invalid_mcp_endpoint"
		}
		seen := map[string]bool{}
		for k, v := range m.Env {
			key := strings.ToLower(k)
			if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(v) || seen[key] {
				return nil, "invalid_mcp_headers"
			}
			seen[key] = true
		}
	default:
		return nil, "invalid_mcp_transport"
	}
	return m, ""
}

func (a *aegissAPI) probeMCP(w http.ResponseWriter, r *http.Request, srv *db.MCPServer) ([]db.MCPToolCache, bool) {
	tools, problem := probeMCPTools(r.Context(), a.engine, srv)
	if problem != "" {
		code := map[string]int{"workspace_unavailable": 500, "invalid_mcp_credential": 422, "discovery_failed": 502}[problem]
		aegissError(w, code, problem)
		return nil, false
	}
	return tools, true
}
