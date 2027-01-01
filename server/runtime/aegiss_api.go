package runtimeapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/capability"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/objective"
	"github.com/wingbywings/Aegiss/internal/projectarchive"
	"github.com/wingbywings/Aegiss/internal/report"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/taskplan"
	"golang.org/x/crypto/bcrypt"
)

const aegissSessionCookie = "aegiss_session"

type aegissAPI struct {
	transfers          transferRegistry
	store              *db.AegissStore
	version            string
	dataDir            string
	engine             execution.Engine
	vault              *credential.Vault
	embeddingSource    *resource.EmbeddingSource
	vectorReady        bool
	archiveKey         *projectarchive.Key
	webhooks           map[int64][32]byte
	appCtx             context.Context
	broadcaster        *Broadcaster
	live               *LiveEngine
	startedAt          time.Time
	updateMgr          *systemUpdateManager
	requestRestart     func()
	trustProxy         bool
	loginLimiter       *authRateLimiter
	tokenFailLimiter   *authRateLimiter
	beforeRuntimeStart func()
}

type ResourceBindings struct {
	Maintenance    *MaintenanceState
	Settings       http.HandlerFunc
	Lookup         func(string) string
	Webhooks       map[int64][32]byte
	Embedding      *resource.EmbeddingSource
	VectorReady    bool
	ArchiveKey     *projectarchive.Key
	AppCtx         context.Context
	Broadcaster    *Broadcaster
	Live           *LiveEngine
	RequestRestart func()
	TrustProxy     bool
}

func parseEnvBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (a *aegissAPI) requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !a.trustProxy {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if first, _, ok := strings.Cut(proto, ","); ok {
		proto = first
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// NewAegissHandler exposes the standalone application without initializing the
// previous manager, background agents or update handlers.
func NewAegissHandler(engine execution.Engine, version string, vault *credential.Vault, bindings ResourceBindings) http.Handler {
	a := &aegissAPI{store: engine.Store, version: version, dataDir: engine.DataDir, engine: engine, vault: vault,
		embeddingSource: bindings.Embedding, vectorReady: bindings.VectorReady,
		archiveKey: bindings.ArchiveKey,
		appCtx:     bindings.AppCtx, broadcaster: bindings.Broadcaster, live: bindings.Live,
		startedAt: time.Now().UTC(), updateMgr: newSystemUpdateManager(), requestRestart: bindings.RequestRestart}
	if bindings.Maintenance != nil {
		a.startedAt = bindings.Maintenance.startedAt
		a.updateMgr = bindings.Maintenance.updates
	}
	if a.appCtx == nil {
		a.appCtx = context.Background()
	}
	if a.broadcaster == nil {
		a.broadcaster = NewBroadcaster()
	}
	if a.live == nil {
		a.live = NewLiveEngine(a.store, engine, a.broadcaster)
	}
	get := bindings.Lookup
	if get == nil {
		get = os.Getenv
	}
	a.trustProxy = bindings.TrustProxy || parseEnvBool(get("AEGISS_TRUST_PROXY"))
	a.loginLimiter = newAuthRateLimiter(10, time.Minute, 10, 5*time.Minute)
	a.tokenFailLimiter = newAuthRateLimiter(0, 0, 20, time.Minute)
	a.webhooks = bindings.Webhooks
	if a.webhooks == nil {
		project, err := strconv.ParseInt(get("AEGISS_WEBHOOK_PROJECT"), 10, 64)
		if token := get("AEGISS_WEBHOOK_TOKEN"); err == nil && project > 0 && len(token) >= 32 {
			a.webhooks = map[int64][32]byte{project: sha256.Sum256([]byte(token))}
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", a.health)
	if bindings.Settings != nil {
		mux.HandleFunc("POST /api/v1/settings/check", a.auth(a.checkResource))
		for _, route := range []string{"GET /api/v1/settings/paths", "GET /api/v1/settings", "PATCH /api/v1/settings", "POST /api/v1/settings/test"} {
			mux.HandleFunc(route, a.auth(bindings.Settings))
		}
	}
	mux.HandleFunc("POST /api/v1/setup", a.setup)
	mux.HandleFunc("POST /api/v1/sessions", a.login)
	mux.HandleFunc("DELETE /api/v1/sessions/current", a.auth(a.logout))
	a.workspaceRoutes(mux)
	a.transferRoutes(mux)
	mux.HandleFunc("GET /api/v1/activity", a.auth(func(w http.ResponseWriter, r *http.Request) {
		items, err := a.store.RecentTasks(r.Context())
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, items)
	}))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs", a.auth(a.runs))
	mux.HandleFunc("GET /api/v1/projects", a.auth(a.projects))
	mux.HandleFunc("POST /api/v1/projects", a.auth(a.createProject))
	mux.HandleFunc("GET /api/v1/projects/{project}", a.auth(a.project))
	mux.HandleFunc("GET /api/v1/projects/{project}/deletion-blockers", a.auth(a.projectDeletionBlockers))
	mux.HandleFunc("DELETE /api/v1/projects/{project}", a.auth(a.deleteProject))
	mux.HandleFunc("PATCH /api/v1/projects/{project}", a.auth(a.updateProject))
	mux.HandleFunc("GET /api/v1/projects/{project}/export", a.auth(a.exportProject))
	mux.HandleFunc("GET /api/v1/projects/{project}/export/archive", a.auth(a.exportProject))
	mux.HandleFunc("GET /api/v1/projects/{project}/index", a.auth(a.indexStatus))
	mux.HandleFunc("POST /api/v1/projects/{project}/index/documents", a.auth(a.indexDocument))
	mux.HandleFunc("POST /api/v1/projects/{project}/index/search", a.auth(a.searchIndex))
	mux.HandleFunc("GET /api/v1/projects/{project}/control-policy", a.auth(a.controlPolicy))
	mux.HandleFunc("GET /api/v1/projects/{project}/capabilities", a.auth(a.capabilities))
	for _, verb := range []string{"GET", "PUT"} {
		mux.HandleFunc(verb+" /api/v1/role-models/{role}/skills", a.auth(a.agentSkills))
		mux.HandleFunc(verb+" /api/v1/projects/{project}/chat-agents/{agent}/skills", a.auth(a.agentSkills))
	}
	mux.HandleFunc("GET /api/v1/skills", a.auth(a.listSkills))
	mux.HandleFunc("POST /api/v1/skills/inline", a.auth(a.createInlineSkill))
	mux.HandleFunc("GET /api/v1/skills/{skill}", a.auth(a.getSkill))
	mux.HandleFunc("DELETE /api/v1/skills/{skill}", a.auth(a.deleteSkill))
	mux.HandleFunc("GET /api/v1/skills/{skill}/content", a.auth(a.getSkillContent))
	mux.HandleFunc("PUT /api/v1/skills/{skill}/content", a.auth(a.updateInlineSkill))
	mux.HandleFunc("GET /api/v1/skills/{skill}/usage", a.auth(a.skillUsage))
	mux.HandleFunc("GET /api/v1/skills/{skill}/package", a.auth(a.downloadBuiltinSkill))
	mux.HandleFunc("POST /api/v1/skills", a.auth(a.importSkill))
	mux.HandleFunc("POST /api/v1/skills/{skill}/review", a.auth(a.reviewSkill))
	mux.HandleFunc("PUT /api/v1/projects/{project}/control-policy", a.auth(a.controlPolicy))
	mux.HandleFunc("GET /api/v1/projects/{project}/credentials", a.auth(a.credentials))
	mux.HandleFunc("POST /api/v1/projects/{project}/credentials", a.auth(a.credentials))
	mux.HandleFunc("PUT /api/v1/projects/{project}/credentials/{credential}", a.auth(a.rotateCredential))
	mux.HandleFunc("DELETE /api/v1/projects/{project}/credentials/{credential}", a.auth(a.revokeCredential))
	mux.HandleFunc("DELETE /api/v1/projects/{project}/credentials/{credential}/permanent", a.auth(a.deleteCredential))
	mux.HandleFunc("GET /api/v1/projects/{project}/tasks", a.auth(a.tasks))
	mux.HandleFunc("GET /api/v1/projects/{project}/public-sources", a.auth(func(w http.ResponseWriter, r *http.Request) {
		project, ok := aegissID(w, r, "project")
		if !ok {
			return
		}
		if _, err := a.store.GetProject(r.Context(), project); err != nil {
			aegissStoreError(w, err)
			return
		}
		sources, err := report.Catalog(a.dataDir, project)
		if err != nil {
			aegissError(w, 503, "public_source_catalog_unavailable")
			return
		}
		aegissJSON(w, 200, sources)
	}))
	mux.HandleFunc("POST /api/v1/projects/{project}/tasks/auto", a.auth(a.saveTask))
	mux.HandleFunc("POST /api/v1/projects/{project}/tasks", a.auth(a.saveTask))
	mux.HandleFunc("GET /api/v1/projects/{project}/tasks/{task}", a.auth(a.task))
	mux.HandleFunc("PATCH /api/v1/projects/{project}/tasks/{task}", a.auth(a.saveTask))
	mux.HandleFunc("POST /api/v1/projects/{project}/uploads", a.auth(a.withWorkspace(a.upload)))
	mux.HandleFunc("GET /api/v1/projects/{project}/uploads", a.auth(a.projectUploads))
	mux.HandleFunc("GET /api/v1/projects/{project}/uploads/{upload}", a.auth(a.projectUploads))
	mux.HandleFunc("GET /api/v1/projects/{project}/entities", a.auth(a.projectEntities))
	mux.HandleFunc("GET /api/v1/projects/{project}/entities/{entity}", a.auth(a.projectEntities))
	mux.HandleFunc("GET /api/v1/projects/{project}/entities/{entity}/neighbors", a.auth(a.entityNeighbors))
	mux.HandleFunc("POST /api/v1/projects/{project}/memory/notes", a.auth(a.saveMemoryNote))
	mux.HandleFunc("GET /api/v1/projects/{project}/chat", a.auth(a.projectChat))
	mux.HandleFunc("DELETE /api/v1/projects/{project}/chat", a.auth(a.projectChat))
	mux.HandleFunc("POST /api/v1/projects/{project}/chat", a.auth(a.projectChat))
	mux.HandleFunc("POST /api/v1/projects/{project}/tasks/{task}/runs", a.auth(a.startRun))
	mux.HandleFunc("GET /api/v1/projects/{project}/tasks/{task}/runs", a.auth(a.runs))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}", a.auth(a.run))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/controls", a.auth(a.controlRun))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/reconciliation", a.auth(a.externalReconciliation))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/reconciliation/{attempt}", a.auth(a.externalReconciliation))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/checkpoints", a.auth(a.checkpoints))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/checkpoints", a.auth(a.checkpoints))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/checkpoints/{checkpoint}/replay", a.auth(a.replayCheckpoint))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/events", a.auth(a.runEvents))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/plan", a.auth(a.runPlan))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/graph", a.auth(a.runGraph))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/artifacts", a.auth(a.artifacts))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/artifacts/{artifact}", a.auth(a.downloadArtifact))
	mux.HandleFunc("GET /api/v1/models", a.auth(a.models))
	mux.HandleFunc("POST /api/v1/projects/{project}/planner/preview", a.auth(a.previewPlan))
	mux.HandleFunc("GET /api/v1/projects/{project}/session-tools", a.auth(a.sessionTools))
	mux.HandleFunc("PUT /api/v1/projects/{project}/session-tools", a.auth(a.sessionTools))
	mux.HandleFunc("GET /api/v1/projects/{project}/tools", a.auth(a.agentTools))
	mux.HandleFunc("PUT /api/v1/projects/{project}/tools", a.auth(a.agentTools))
	mux.HandleFunc("GET /api/v1/projects/{project}/roles", a.auth(a.agentRoles))
	mux.HandleFunc("POST /api/v1/projects/{project}/roles", a.auth(a.agentRoles))
	mux.HandleFunc("GET /api/v1/role-models/{role}/tools", a.auth(a.globalTools))
	mux.HandleFunc("PUT /api/v1/role-models/{role}/tools", a.auth(a.globalTools))
	mux.HandleFunc("GET /api/v1/role-models", a.auth(a.roleModels))
	mux.HandleFunc("PATCH /api/v1/role-models", a.auth(a.roleModels))
	mux.HandleFunc("PUT /api/v1/projects/{project}/roles", a.auth(a.agentRoles))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/agents", a.auth(a.runAgents))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/agents/{session}/messages", a.auth(a.agentMessages))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/agents/{session}/messages", a.auth(a.agentMessages))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/agents/{session}/messages/{message}/ack", a.auth(a.agentMessages))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/trace", a.auth(a.agentTrace))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/model-calls", a.auth(a.modelCalls))
	mux.HandleFunc("GET /api/v1/projects/{project}/objectives", a.auth(a.projectObjectives))
	mux.HandleFunc("POST /api/v1/projects/{project}/objectives", a.auth(a.projectObjectives))
	mux.HandleFunc("GET /api/v1/projects/{project}/objectives/{objective}", a.auth(a.projectObjectives))
	mux.HandleFunc("PATCH /api/v1/projects/{project}/objectives/{objective}", a.auth(a.projectObjectives))
	mux.HandleFunc("POST /api/v1/projects/{project}/events", a.auth(a.ingestEvent))
	mux.HandleFunc("POST /api/v1/webhooks/projects/{project}", a.ingestEvent)
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/reviews", a.auth(a.evidenceReview))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/reviews", a.auth(a.evidenceReview))

	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/forks", a.auth(a.forks))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/forks", a.auth(a.forks))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/takeover", a.auth(a.takeover))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/takeover", a.auth(a.takeover))
	mux.HandleFunc("DELETE /api/v1/projects/{project}/runs/{run}/takeover/{lease}", a.auth(a.takeover))
	mux.HandleFunc("POST /api/v1/projects/{project}/runs/{run}/takeover/{lease}/inputs", a.auth(a.takeover))
	mux.HandleFunc("POST /api/v1/projects/{project}/research/market", a.auth(a.marketResearch))
	a.registerExperiments(mux)
	a.registerMemory(mux)
	a.registerEvolution(mux)
	a.registerPlannerProfiles(mux)
	a.registerSourceChanges(mux)
	// Read-only archive. No route opens a host repository or writes to it.
	const legacy = "GET /api/v1/projects/{project}/"
	mux.HandleFunc(legacy+"app/changes", a.auth(a.appChanges))
	mux.HandleFunc(legacy+"app/changes/{change}", a.auth(a.appChange))
	mux.HandleFunc(legacy+"app/changes/{change}/patch", a.auth(a.appPatch))
	const workspaces = legacy + "resources/git/workspaces"
	mux.HandleFunc(workspaces, a.auth(a.gitWorkspaces))
	mux.HandleFunc(workspaces+"/{workspace}/patch", a.auth(a.gitPatch))
	mux.HandleFunc(workspaces+"/{workspace}/direct/{write}", a.auth(a.gitDirectReceipt))
	a.registerLLM(mux)
	a.registerMCPServers(mux)
	a.registerDomains(mux)
	a.registerKnowledge(mux)
	a.registerSandbox(mux)
	a.registerAPITokens(mux)
	a.registerReactRuntime(mux)
	a.registerConversations(mux)
	a.registerApprovals(mux)
	a.registerWorkspaceFiles(mux)
	a.registerSystem(mux)

	mux.HandleFunc("GET /api/v1/projects/{project}/inbox", a.auth(a.inbox))
	mux.HandleFunc("POST /api/v1/projects/{project}/inbox/{item}/read", a.auth(a.inbox))

	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/activity", a.auth(a.runActivity))
	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/timeline", a.auth(a.timeline))

	mux.HandleFunc("GET /api/v1/projects/{project}/runs/{run}/reviews/{package}/artifacts/{artifact}", a.auth(a.reviewArtifact))

	mux.HandleFunc("GET /api/v1/inbox", a.auth(a.inbox))

	a.attachConsole(mux)
	readToken := get("AEGISS_MCP_READ_TOKEN")
	writeToken := get("AEGISS_MCP_WRITE_TOKEN")
	mux.HandleFunc("POST /api/v1/mcp", a.mcp(readToken, writeToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sb := a.engine.Sandbox
		if sb == nil {
			sb = sandbox.Default()
		}
		if sb != nil && sb.IsSandboxSourceIP(r.RemoteAddr) {
			aegissError(w, http.StatusForbidden, "sandbox_access_forbidden")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if w.Header().Get("Content-Security-Policy") == "" {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
			} else {
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' blob:; frame-src 'self' blob:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'")
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			scheme := "http"
			if a.requestIsHTTPS(r) {
				scheme = "https"
			}
			origin := r.Header.Get("Origin")
			if origin != "" && origin != scheme+"://"+r.Host {
				aegissError(w, http.StatusForbidden, "origin_denied")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *aegissAPI) capabilities(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		aegissStoreError(w, err)
		return
	}
	files := capability.Files()
	aegissJSON(w, http.StatusOK, map[string]any{"items": files})
}

func aegissJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func aegissError(w http.ResponseWriter, status int, code string) {
	aegissJSON(w, status, map[string]string{"code": code, "message": http.StatusText(status)})
}

func aegissStoreError(w http.ResponseWriter, err error) {
	if status, problem := controlProblem(err); status != 0 {
		aegissJSON(w, status, problem)
		return
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		aegissError(w, http.StatusNotFound, "not_found")
	default:
		log.Printf("Aegiss storage request failed: %v", err)
		aegissError(w, http.StatusInternalServerError, "storage_error")
	}
}

func aegissDecode(w http.ResponseWriter, r *http.Request, dst any) bool {
	return aegissDecodeLimit(w, r, dst, 128<<10)
}

func aegissDecodeLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		aegissError(w, http.StatusUnsupportedMediaType, "json_required")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		aegissError(w, http.StatusBadRequest, "invalid_json")
		return false
	}
	return true
}

func (a *aegissAPI) health(w http.ResponseWriter, r *http.Request) {
	status, err := a.store.SchemaStatus(r.Context())
	if err != nil {
		aegissError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	_, err = a.store.PasswordHash(r.Context())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		aegissError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"status": "ready", "product": status.Product, "version": a.version,
		"schema_version": status.Version, "setup_required": errors.Is(err, sql.ErrNoRows),
	})
}

type aegissPasswordRequest struct {
	Password string `json:"password"`
}

func (a *aegissAPI) setup(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, a.trustProxy)
	if allowed, retryAfter := a.loginLimiter.Allow(ip); !allowed {
		writeRateLimited(w, retryAfter)
		return
	}
	var req aegissPasswordRequest
	if !aegissDecode(w, r, &req) {
		return
	}
	if len(req.Password) > 72 || utf8.RuneCountInString(req.Password) < 10 {
		aegissError(w, http.StatusUnprocessableEntity, "password_length")
		return
	}
	if _, err := a.store.PasswordHash(r.Context()); err == nil {
		aegissError(w, http.StatusConflict, "already_configured")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		aegissStoreError(w, err)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err == nil {
		err = a.store.SetInitialPassword(r.Context(), hash)
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, map[string]string{"status": "configured"})
}

func (a *aegissAPI) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, a.trustProxy)
	if allowed, retryAfter := a.loginLimiter.Allow(ip); !allowed {
		writeRateLimited(w, retryAfter)
		return
	}
	var req aegissPasswordRequest
	if !aegissDecode(w, r, &req) {
		return
	}
	hash, err := a.store.PasswordHash(r.Context())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		aegissStoreError(w, err)
		return
	}
	if err != nil || bcrypt.CompareHashAndPassword(hash, []byte(req.Password)) != nil {
		a.loginLimiter.RecordFailure(ip)
		aegissError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	expiry := time.Now().Add(24 * time.Hour)
	if err := a.store.SaveSession(r.Context(), digest[:], expiry); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.loginLimiter.ResetFailures(ip)
	http.SetCookie(w, &http.Cookie{
		Name: aegissSessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: a.requestIsHTTPS(r), SameSite: http.SameSiteStrictMode, Expires: expiry,
	})
	aegissJSON(w, http.StatusCreated, map[string]time.Time{"expires_at": expiry})
}

func (a *aegissAPI) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(aegissSessionCookie)
		if err != nil || cookie.Value == "" {
			aegissError(w, http.StatusUnauthorized, "login_required")
			return
		}
		hash := sha256.Sum256([]byte(cookie.Value))
		valid, err := a.store.SessionValid(r.Context(), hash[:])
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if !valid {
			aegissError(w, http.StatusUnauthorized, "login_required")
			return
		}
		next(w, r)
	}
}

func (a *aegissAPI) logout(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie(aegissSessionCookie)
	hash := sha256.Sum256([]byte(cookie.Value))
	if err := a.store.DeleteSession(r.Context(), hash[:]); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.transfers.releaseSession(hash)
	http.SetCookie(w, &http.Cookie{
		Name: aegissSessionCookie, Path: "/", HttpOnly: true, MaxAge: -1,
		Secure: a.requestIsHTTPS(r), SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Clear-Site-Data", `"cache"`)
	w.WriteHeader(http.StatusNoContent)
}

func aegissID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		aegissError(w, http.StatusNotFound, "not_found")
		return 0, false
	}
	return id, true
}

func aegissExpected(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.Header.Get("If-Match")
	ver, err := strconv.Atoi(strings.Trim(raw, "\""))
	if err != nil || ver < 1 || raw != strconv.Quote(strconv.Itoa(ver)) {
		aegissError(w, http.StatusPreconditionRequired, "revision_required")
		return 0, false
	}
	return ver, true
}

func aegissResource(w http.ResponseWriter, status, revision int, data any) {
	w.Header().Set("ETag", strconv.Quote(strconv.Itoa(revision)))
	aegissJSON(w, status, data)
}

func aegissRequestKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		aegissError(w, http.StatusBadRequest, "idempotency_key_required")
		return "", false
	}
	return key, true
}

const aegissPageSize = 50

func aegissCursor(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.URL.Query().Get("cursor")
	if raw == "" {
		return 0, true
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	value, parseErr := strconv.ParseInt(string(decoded), 10, 64)
	if err != nil || parseErr != nil || value < 1 {
		aegissError(w, http.StatusBadRequest, "invalid_cursor")
		return 0, false
	}
	return value, true
}

func aegissPage[T any](w http.ResponseWriter, rows []T, key func(T) int64) {
	var next string
	if len(rows) > aegissPageSize {
		rows = rows[:aegissPageSize]
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(key(rows[len(rows)-1]), 10)))
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": rows, "next_cursor": next})
}

func (a *aegissAPI) projects(w http.ResponseWriter, r *http.Request) {
	cursor, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Has("kind") {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_project_filter")
		return
	}
	items, err := a.store.ListProjects(r.Context(), cursor, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(p db.Project) int64 { return p.ID })
}

func (a *aegissAPI) project(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	item, err := a.store.GetProject(r.Context(), project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, item.Revision, item)
}

func (a *aegissAPI) createProject(w http.ResponseWriter, r *http.Request) {
	a.saveProject(w, r, 0, 0)
}

func (a *aegissAPI) updateProject(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	revision, ok := aegissExpected(w, r)
	if ok {
		a.saveProject(w, r, project, revision)
	}
}

func (a *aegissAPI) saveProject(w http.ResponseWriter, r *http.Request, project int64, revision int) {
	var req struct {
		Name       *string `json:"name"`
		MCPVisible *bool   `json:"mcp_visible"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if *req.Name == "" || utf8.RuneCountInString(*req.Name) > 120 || strings.ContainsRune(*req.Name, 0) {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_project")
			return
		}
	}
	if (req.Name == nil && req.MCPVisible == nil) || (project == 0 && req.MCPVisible != nil) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_project")
		return
	}
	if project == 0 {
		key, ok := aegissRequestKey(w, r)
		if !ok {
			return
		}
		item, err := a.store.CreateProject(r.Context(), *req.Name, key)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissResource(w, http.StatusCreated, item.Revision, item)
		return
	}
	item, err := a.store.UpdateProject(r.Context(), project, revision, req.Name, req.MCPVisible)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, item.Revision, item)
}

func (a *aegissAPI) tasks(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	cursor, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListProjectTasks(r.Context(), project, cursor, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(t db.ProjectTask) int64 { return t.ID })
}

func (a *aegissAPI) task(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	task, ok := aegissID(w, r, "task")
	if !ok {
		return
	}
	item, err := a.store.GetProjectTask(r.Context(), project, task)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, item.Revision, item)
}

func (a *aegissAPI) saveTask(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var task int64
	var revision int
	var key string
	status := http.StatusCreated
	if r.Method == http.MethodPatch {
		task, ok = aegissID(w, r, "task")
		if !ok {
			return
		}
		revision, ok = aegissExpected(w, r)
		if !ok {
			return
		}
		status = http.StatusOK
	} else {
		key, ok = aegissRequestKey(w, r)
		if !ok {
			return
		}
	}
	var input struct {
		taskplan.Definition
		Schedule     *objective.Schedule `json:"schedule,omitempty"`
		ScheduleName string              `json:"schedule_name,omitempty"`
		Immediate    bool                `json:"immediate,omitempty"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	definition := input.Definition
	if definition.App != nil || definition.Workers < 0 || definition.Workers > 2 || len(definition.Description) > 12000 || len(definition.Goal) > 12000 || len(definition.Inputs) > 64 {
		aegissError(w, 422, "invalid_task_scope")
		return
	}
	if len(definition.Sources) > 0 && (!definition.IsReport() || !report.Allowed(a.dataDir, project, definition.Sources)) {
		aegissError(w, 422, "invalid_public_sources")
		return
	}
	if opt := definition.Options; opt != nil {
		if !a.validOptions(opt.Name, opt.Remark, opt.Category, opt.Chain, opt.Timeout) || len(opt.Related) > 10 {
			aegissError(w, 422, "invalid_task_options")
			return
		}
		for _, raw := range opt.Related {
			ref, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || ref <= 0 || ref == task {
				aegissError(w, 422, "invalid_related_task")
				return
			}
			if _, err = a.store.GetProjectTask(r.Context(), project, ref); err != nil {
				aegissStoreError(w, err)
				return
			}
		}
	}
	definition.Goal = strings.TrimSpace(definition.Goal)
	if definition.Goal == "" || strings.ContainsRune(definition.Goal, 0) {
		aegissError(w, http.StatusUnprocessableEntity, "goal_required")
		return
	}
	inputs := make(map[int64]bool)
	for _, input := range definition.Inputs {
		id, err := strconv.ParseInt(input, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != input || inputs[id] {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_input_versions")
			return
		}
		if _, _, err := a.store.GetProjectUpload(r.Context(), project, id); err != nil {
			aegissStoreError(w, err)
			return
		}
		inputs[id] = true
	}
	if !a.validateTaskContext(w, r, project, definition) {
		return
	}
	if len(definition.Steps) != 0 && len(definition.Delegations) == 0 {
		steps, err := taskplan.Validate(definition, definition.Steps)
		if err != nil {
			aegissJSON(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_plan", "message": err.Error()})
			return
		}
		definition.Steps = steps
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		aegissError(w, http.StatusBadRequest, "invalid_definition")
		return
	}
	if task != 0 && (len(definition.Steps) > 0 || len(definition.Delegations) > 0 || len(definition.Criteria) > 0) {
		prior, err := a.store.GetProjectTask(r.Context(), project, task)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		var old taskplan.Definition
		if prior.Revision == revision && json.Unmarshal(prior.Definition, &old) == nil {
			unchanged := taskplan.SameActions(old.Steps, definition.Steps) && reflect.DeepEqual(old.Delegations, definition.Delegations)
			// The same goal and requirements can be saved after a purely cosmetic edit.
			requirements := definition
			old.Steps, requirements.Steps = nil, nil
			if unchanged && !reflect.DeepEqual(old, requirements) && r.URL.Query().Get("reviewed_revision") != strconv.Itoa(revision) {
				aegissError(w, 422, "plan_reconfirmation_required")
				return
			}
		}
	}
	if strings.HasSuffix(r.URL.Path, "/tasks/auto") {
		if input.Schedule != nil {
			if !input.Schedule.Valid() || !boundedText(input.ScheduleName, 160) {
				aegissError(w, 422, "invalid_schedule")
				return
			}
			item, err := a.store.CreateScheduledTask(r.Context(), project, raw, input.ScheduleName, *input.Schedule, input.Immediate, key)
			if err != nil {
				aegissStoreError(w, err)
				return
			}
			aegissJSON(w, 201, item)
			return
		}
		run, err := a.store.StartAutoTask(r.Context(), project, raw, "auto:"+key)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissResource(w, http.StatusCreated, int(run.Revision), run)
		return
	}
	item, err := a.store.SaveProjectTask(r.Context(), project, task, revision, raw, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, status, item.Revision, item)
}
