package runtimeapi

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/mcprpc"
)

type mcpCallerAuth struct {
	canRead        bool
	canWrite       bool
	canRunCtrl     bool
	canRunNew      bool
	actor          string
	token          *db.APIToken
	extension      *db.DomainExtension
	extensionToken string
}

func (a *aegissAPI) mcp(readToken, writeToken string) http.HandlerFunc {
	readHash := sha256.Sum256([]byte(readToken))
	writeHash := sha256.Sum256([]byte(writeToken))
	envActor := db.MCPControlActor(writeHash)
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r, a.trustProxy)
		if blocked, retryAfter := a.tokenFailLimiter.IsBlocked(ip); blocked {
			writeRateLimited(w, retryAfter)
			return
		}
		bearer := mcprpc.BearerToken(r)
		if bearer == "" {
			a.tokenFailLimiter.RecordFailure(ip)
			w.Header().Set("WWW-Authenticate", "Bearer")
			aegissError(w, http.StatusUnauthorized, "mcp_token_required")
			return
		}
		var caller mcpCallerAuth
		supplied := sha256.Sum256([]byte(bearer))
		envRead := len(readToken) >= 32 && subtle.ConstantTimeCompare(supplied[:], readHash[:]) == 1
		envWrite := len(writeToken) >= 32 && subtle.ConstantTimeCompare(supplied[:], writeHash[:]) == 1
		if envRead || envWrite {
			caller = mcpCallerAuth{
				canRead:    true,
				canWrite:   envWrite,
				canRunCtrl: envWrite,
				canRunNew:  envWrite,
				actor:      envActor,
			}
		} else if strings.HasPrefix(bearer, "ext_") {
			var ext db.DomainExtension
			var err error
			if a.store != nil {
				ext, err = a.store.ExtensionByToken(r.Context(), bearer)
			}
			if a.store == nil || err != nil {
				a.tokenFailLimiter.RecordFailure(ip)
				w.Header().Set("WWW-Authenticate", "Bearer")
				aegissError(w, http.StatusUnauthorized, "mcp_token_required")
				return
			}
			caller = mcpCallerAuth{
				actor:          fmt.Sprintf("extension:%d", ext.ID),
				extension:      &ext,
				extensionToken: bearer,
			}
		} else {
			var tok *db.APIToken
			var err error
			if a.store != nil {
				tok, err = a.store.APITokenByHash(r.Context(), db.HashAPIToken(bearer))
			}
			if a.store == nil || err != nil || tok == nil || !tok.Active(time.Now()) {
				a.tokenFailLimiter.RecordFailure(ip)
				w.Header().Set("WWW-Authenticate", "Bearer")
				aegissError(w, http.StatusUnauthorized, "mcp_token_required")
				return
			}
			caller = mcpCallerAuth{
				canRead:    tok.HasScope(db.APIScopeRead) || tok.HasScope(db.APIScopeRunCreate) || tok.HasScope(db.APIScopeRunCtrl),
				canWrite:   tok.HasScope(db.APIScopeWrite),
				canRunCtrl: tok.HasScope(db.APIScopeRunCtrl),
				canRunNew:  tok.HasScope(db.APIScopeRunCreate),
				actor:      "token:" + tok.Name,
				token:      tok,
			}
			_ = a.store.TouchAPIToken(r.Context(), tok.ID)
		}
		if !caller.canRead && !caller.canWrite && caller.extension == nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			aegissError(w, http.StatusForbidden, "mcp_scope_denied")
			return
		}

		var req mcprpc.Request
		if caller.extension != nil {
			if !aegissDecodeLimit(w, r, &req, 24<<10) {
				return
			}
		} else if !aegissDecode(w, r, &req) {
			return
		}
		if req.JSONRPC != "2.0" {
			mcprpc.WriteError(w, http.StatusBadRequest, req.ID, mcprpc.InvalidRequest, "expected JSON-RPC 2.0")
			return
		}
		if len(req.ID) == 0 || bytes.Equal(req.ID, []byte("null")) {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		switch req.Method {
		case "initialize":
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &params)
			protocol := mcprpc.ProtocolVersions[0]
			for _, version := range mcprpc.ProtocolVersions {
				if version == params.ProtocolVersion {
					protocol = version
				}
			}
			mcprpc.WriteResult(w, req.ID, map[string]any{
				"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "aegiss", "version": a.version},
			})
		case "ping":
			mcprpc.WriteResult(w, req.ID, map[string]any{})
		case "tools/list":
			tools := mcpToolsList(caller)
			mcprpc.WriteResult(w, req.ID, map[string]any{"tools": tools})
		case "tools/call":
			a.mcpRunTool(w, r, req, caller)
		default:
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.MethodNotFound, "method not found")
		}
	}
}

func (caller mcpCallerAuth) scopedProject() *int64 {
	if caller.token == nil {
		return nil
	}
	return caller.token.ProjectID
}

func mcpToolsList(caller mcpCallerAuth) []map[string]any {
	if caller.extension != nil {
		return []map[string]any{emitEventToolSchema(*caller.extension)}
	}
	required := func(fields ...string) []string {
		keys := []string{}
		if caller.scopedProject() == nil {
			keys = append(keys, "project_id")
		}
		return append(keys, fields...)
	}
	var tools []map[string]any
	readOnly := map[string]bool{"readOnlyHint": true}
	tools = append(tools,
		map[string]any{
			"name":        "list_projects",
			"description": "List accessible Aegiss projects",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			"annotations": readOnly,
		},
		map[string]any{
			"name":        "list_project_tasks",
			"description": "List file workflow tasks for start_run. IDs are separate from ReAct tasks.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]string{"type": "string"},
				},
				"required": required(),
			},
			"annotations": readOnly,
		},
		map[string]any{
			"name":        "read_artifact",
			"description": "Read an artifact's contents from a run",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]string{"type": "string"},
					"run_id":     map[string]string{"type": "string"},
					"name":       map[string]string{"type": "string"},
				},
				"required": required("run_id", "name"),
			},
			"annotations": readOnly,
		},
	)
	for _, name := range []string{"get_run", "list_plan", "list_artifacts"} {
		tools = append(tools, map[string]any{
			"name": name,
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]string{"type": "string"},
					"run_id":     map[string]string{"type": "string"},
				},
				"required": required("run_id"),
			},
			"annotations": readOnly,
		})
	}
	if caller.canWrite || caller.canRunNew {
		tools = append(tools,
			map[string]any{
				"name":        "create_task",
				"description": "Create a file workflow task for start_run. Use spawn_task for ReAct.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"project_id": map[string]string{"type": "string"},
						"definition": map[string]any{"type": "object"},
						"key":        map[string]string{"type": "string"},
					},
					"required": required("definition"),
				},
			},
			map[string]any{
				"name":        "start_run",
				"description": "Start a file workflow run using an ID from list_project_tasks or create_task",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"project_id": map[string]string{"type": "string"},
						"task_id":    map[string]string{"type": "string"},
						"revision":   map[string]string{"type": "integer"},
						"mode":       map[string]any{"type": "string", "enum": []string{"auto", "execute"}},
						"key":        map[string]string{"type": "string"},
					},
					"required": required("task_id"),
				},
			},
		)
	}
	if caller.canWrite || caller.canRunCtrl {
		tools = append(tools, map[string]any{
			"name": "control_run",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]string{"type": "string"},
					"run_id":     map[string]string{"type": "string"},
					"revision":   map[string]string{"type": "integer"},
					"key":        map[string]string{"type": "string"},
					"action":     map[string]any{"type": "string", "enum": []string{"pause", "resume", "cancel"}},
					"reason":     map[string]string{"type": "string"},
				},
				"required": required("run_id", "revision", "key", "action"),
			},
		})
	}
	for _, t := range reactMCPTools {
		if t.allowed(caller) {
			tools = append(tools, t.schema(caller))
		}
	}
	return tools
}

// ReAct and file workflows have independent IDs. Preserve the wire type so
// passing a workbench ID to start_run cannot start a different file task.
type mcpTaskID struct {
	json.Number
	quoted bool
}

func (id *mcpTaskID) UnmarshalJSON(raw []byte) error {
	id.quoted = len(raw) > 0 && raw[0] == '"'
	id.Number = ""
	return json.Unmarshal(raw, &id.Number)
}

type mcpCallArgs struct {
	ProjectID    string          `json:"project_id"`
	TaskID       mcpTaskID       `json:"task_id,omitempty"`
	Goal         string          `json:"goal,omitempty"`
	Description  string          `json:"description,omitempty"`
	MaxWorkers   int             `json:"max_workers,omitempty"`
	DeadlineUnix int64           `json:"deadline_unix,omitempty"`
	AutoStart    *bool           `json:"auto_start,omitempty"`
	Summary      string          `json:"summary,omitempty"`
	RunID        string          `json:"run_id"`
	Name         string          `json:"name"`
	Mode         string          `json:"mode"`
	Revision     int64           `json:"revision"`
	Key          string          `json:"key"`
	Action       string          `json:"action"`
	Reason       string          `json:"reason"`
	Definition   json.RawMessage `json:"definition"`
}

func (caller mcpCallerAuth) resolveProject(argProject string) (int64, error) {
	if strings.TrimSpace(argProject) != "" {
		id, err := strconv.ParseInt(strings.TrimSpace(argProject), 10, 64)
		if err != nil || id <= 0 {
			return 0, fmt.Errorf("invalid project id")
		}
		if caller.token != nil && !caller.token.AllowsProject(id) {
			return 0, fmt.Errorf("project forbidden for token")
		}
		return id, nil
	}
	if scoped := caller.scopedProject(); scoped != nil {
		return *scoped, nil
	}
	return 0, fmt.Errorf("project_id is required")
}

func (a *aegissAPI) mcpRunTool(w http.ResponseWriter, r *http.Request, req mcprpc.Request, caller mcpCallerAuth) {
	if caller.extension != nil {
		a.mcpRunExtensionTool(w, r, req, caller)
		return
	}
	start := time.Now()
	var env struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	decoder := json.NewDecoder(bytes.NewReader(req.Params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&env); err != nil {
		mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid tool parameters")
		return
	}

	var call struct {
		Name      string
		Arguments mcpCallArgs
	}
	call.Name = env.Name

	audit := func(projID int64, ok bool, resText string) {
		if caller.token == nil {
			return
		}
		var pid *int64
		if projID > 0 {
			p := projID
			pid = &p
		}
		// Task contents, hints, credentials and artifact data do not belong in the audit trail.
		argsRaw, _ := json.Marshal(map[string]any{"task_id": call.Arguments.TaskID.String(), "run_id": call.Arguments.RunID, "action": call.Arguments.Action})
		if ok {
			resText = "ok"
		}
		if len(resText) > 2000 {
			resText = resText[:2000]
		}
		_ = a.store.InsertMCPAudit(r.Context(), db.MCPAuditEntry{
			ProjectID:  pid,
			TokenID:    caller.token.ID,
			TokenName:  caller.token.Name,
			Tool:       call.Name,
			Args:       string(argsRaw),
			OK:         ok,
			Result:     resText,
			RemoteAddr: r.RemoteAddr,
			DurationMS: time.Since(start).Milliseconds(),
		})
	}

	authorized := false
	switch call.Name {
	case "list_projects", "list_project_tasks", "create_task", "start_run", "control_run", "get_run", "list_plan", "list_artifacts", "read_artifact":
		authorized = true
	default:
		for i := range reactMCPTools {
			if reactMCPTools[i].name == call.Name {
				authorized = reactMCPTools[i].allowed(caller)
				break
			}
		}
	}
	if !authorized {
		audit(0, false, "unknown or unauthorized tool")
		mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "unknown or unauthorized tool")
		return
	}

	rawArgs := bytes.TrimSpace(env.Arguments)
	if len(rawArgs) > 0 && !bytes.Equal(rawArgs, []byte("null")) {
		argDecoder := json.NewDecoder(bytes.NewReader(rawArgs))
		argDecoder.DisallowUnknownFields()
		if err := argDecoder.Decode(&call.Arguments); err != nil {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid tool parameters")
			return
		}
	}

	var (
		data      any
		err       error
		projectID int64
	)
	// Check visibility on every call, including scoped tokens that omit project_id.
	if call.Name != "list_projects" {
		projectID, err = caller.resolveProject(call.Arguments.ProjectID)
		if err != nil {
			audit(0, false, err.Error())
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, err.Error())
			return
		}
		project, err := a.store.GetProject(r.Context(), projectID)
		if err != nil || !project.MCPVisible {
			audit(0, false, "project unavailable")
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "project unavailable")
			return
		}
	}
	switch call.Name {
	case "list_projects":
		if scoped := caller.scopedProject(); scoped != nil {
			var project db.Project
			project, err = a.store.GetProject(r.Context(), *scoped)
			projects := []db.Project{}
			if err == nil && project.MCPVisible {
				projects = append(projects, project)
			}
			data = projects
		} else {
			data, err = a.store.ListMCPProjects(r.Context(), 0, 100)
		}
	case "list_project_tasks":
		data, err = a.store.ListProjectTasks(r.Context(), projectID, 0, 100)
	case "create_task":
		if !caller.canWrite && !caller.canRunNew {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "write or run_create scope required")
			return
		}
		if len(call.Arguments.Definition) == 0 {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "definition is required")
			return
		}
		key := strings.TrimSpace(call.Arguments.Key)
		if key == "" {
			key = fmt.Sprintf("mcp-task-%d", time.Now().UnixNano())
		}
		data, err = a.store.SaveProjectTask(r.Context(), projectID, 0, 0, call.Arguments.Definition, key)
	case "start_run":
		if !caller.canWrite && !caller.canRunNew {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "write or run_create scope required")
			return
		}
		tid, perr := strconv.ParseInt(strings.TrimSpace(call.Arguments.TaskID.String()), 10, 64)
		if !call.Arguments.TaskID.quoted || perr != nil || tid <= 0 {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid task id")
			return
		}
		rev := int(call.Arguments.Revision)
		if rev <= 0 {
			if t, terr := a.store.GetProjectTask(r.Context(), projectID, tid); terr == nil {
				rev = t.Revision
			} else {
				rev = 1
			}
		}
		key := strings.TrimSpace(call.Arguments.Key)
		if key == "" {
			key = fmt.Sprintf("mcp-run-%d", time.Now().UnixNano())
		}
		if call.Arguments.Mode == "execute" {
			data, err = a.store.CreateProjectRun(r.Context(), projectID, tid, rev, key)
		} else {
			data, err = a.store.CreateAutoProjectRun(r.Context(), projectID, tid, rev, key)
		}
	case "control_run":
		id, perr := strconv.ParseInt(call.Arguments.RunID, 10, 64)
		if perr != nil || id <= 0 {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid run id")
			return
		}
		control := db.RunControl{
			Actor:    caller.actor,
			Revision: call.Arguments.Revision,
			Key:      call.Arguments.Key,
			Action:   call.Arguments.Action,
			Reason:   call.Arguments.Reason,
		}
		if (!caller.canWrite && !caller.canRunCtrl) || !control.Valid() {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "control unavailable or invalid")
			return
		}
		data, err = a.store.ControlQueuedRun(r.Context(), projectID, id, control)
	case "get_run", "list_plan", "list_artifacts", "read_artifact":
		id, perr := strconv.ParseInt(call.Arguments.RunID, 10, 64)
		if perr != nil || id <= 0 {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid run id")
			return
		}
		switch call.Name {
		case "get_run":
			data, err = a.store.GetProjectRun(r.Context(), projectID, id)
		case "list_plan":
			data, err = a.store.ListRunPlan(r.Context(), projectID, id)
		case "list_artifacts":
			data, err = a.store.ListRunArtifacts(r.Context(), projectID, id)
		case "read_artifact":
			item, aerr := a.store.GetRunArtifact(r.Context(), projectID, id, call.Arguments.Name)
			if aerr != nil {
				err = aerr
			} else {
				raw, rerr := execution.ReadArtifact(a.dataDir, projectID, id, item)
				if rerr != nil {
					err = rerr
				} else if utf8.Valid(raw) {
					data = map[string]any{"name": item.Name, "encoding": "utf8", "content": string(raw)}
				} else {
					data = map[string]any{"name": item.Name, "encoding": "base64", "content": base64.StdEncoding.EncodeToString(raw)}
				}
			}
		}
	default:
		var tool *reactMCPTool
		for i := range reactMCPTools {
			if reactMCPTools[i].name == call.Name {
				tool = &reactMCPTools[i]
				break
			}
		}
		if tool == nil || !tool.allowed(caller) {
			audit(0, false, "unknown or unauthorized tool")
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "unknown or unauthorized tool")
			return
		}
		if !tool.validInput(req.Params, call.Arguments) {
			audit(projectID, false, "invalid ReAct arguments")
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid ReAct arguments")
			return
		}
		data, err = a.callReAct(r.Context(), projectID, *tool, call.Arguments)
	}

	text := "run not available in this project"
	result := map[string]any{"isError": err != nil}
	if err == nil {
		raw, _ := json.Marshal(data)
		text = string(raw)
	} else if _, problem := controlProblem(err); problem != nil {
		result["structuredContent"] = problem
		raw, _ := json.Marshal(problem)
		text = string(raw)
	} else if call.Name != "get_run" && call.Name != "list_plan" && call.Name != "list_artifacts" {
		text = err.Error()
	}
	audit(projectID, err == nil, text)
	result["content"] = []map[string]string{{"type": "text", "text": text}}
	mcprpc.WriteResult(w, req.ID, result)
}
