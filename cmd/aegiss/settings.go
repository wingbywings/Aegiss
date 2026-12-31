package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/modelprovider"
	"github.com/wingbywings/Aegiss/internal/settings"
	"github.com/wingbywings/Aegiss/llmpool"
	"github.com/wingbywings/Aegiss/server/runtime"
)

// A generation owns its open directory and clients until all work that
// acquired it has finished. Building a replacement never holds the read lock.
type generation struct {
	webhooks       map[int64][32]byte
	resourceErrors map[string]string
	warnings       []string
	initialized    map[string]bool
	handler        http.Handler
	engine         execution.Engine
	cleanup        []func()
	refs           atomic.Int64
}

func (g *generation) release() {
	if g.refs.Add(-1) == 0 {
		for _, close := range g.cleanup {
			close()
		}
	}
}

type runtimeManager struct {
	maintenance *runtimeapi.MaintenanceState
	// ReAct sessions and subscriptions outlive individual settings revisions.
	live           *runtimeapi.LiveEngine
	auditWG        sync.WaitGroup
	liveCtx        context.Context
	stopLive       context.CancelCauseFunc
	store          *db.AegissStore
	file           settings.File
	host           settings.Values
	llmHealth      *llmpool.Registry
	llmLimiters    *execution.LimiterCache
	requestRestart func()
	edit           sync.Mutex
	doc            settings.Document
	mu             sync.RWMutex
	current        *generation
}

func (m *runtimeManager) acquire() *generation {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g := m.current
	g.refs.Add(1)
	return g
}
func (m *runtimeManager) acquireEngine() (execution.Engine, func()) {
	g := m.acquire()
	return g.engine, g.release
}
func (m *runtimeManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g := m.acquire()
	defer g.release()
	g.handler.ServeHTTP(w, r)
}
func (m *runtimeManager) close() {
	m.edit.Lock()
	defer m.edit.Unlock()
	m.live.Shutdown()
	if m.stopLive != nil {
		m.stopLive(agentrt.AbortServerShutdown)
	}
	m.auditWG.Wait()
	if m.current != nil {
		if sb := m.current.engine.Sandbox; sb != nil && sb.Enabled() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			sb.Shutdown(ctx)
		}
		m.current.release()
	}
}

func (m *runtimeManager) start(ctx context.Context, probe bool) error {
	d, err := m.file.Load()
	if err != nil {
		return err
	}
	const key = "AEGISS_CREDENTIAL_KEY"
	if d.Values[key] == "" && os.Getenv(key) == "" && m.host[key] == "" {
		create := !probe
		if create && m.store != nil {
			used, err := m.store.HasCredentialData(ctx)
			if err != nil {
				return fmt.Errorf("check credential history: %w", err)
			}
			create = !used
		}
		local, err := m.file.CredentialKey(create)
		if err != nil {
			return fmt.Errorf("load credential vault key: %w", err)
		}
		if local != "" {
			if m.host == nil {
				m.host = settings.Values{}
			}
			m.host[key] = local
		} else if !probe {
			log.Print("Existing credential data found. Restore the original .credential-key or supply AEGISS_CREDENTIAL_KEY to enable the vault.")
		}
	}
	return m.activate(ctx, d, false, nil)
}

var errSave = errors.New("settings_write_failed")

func (m *runtimeManager) activate(ctx context.Context, d settings.Document, persist bool, edit *db.LinkedModelSettings) error {
	v, snapshot := d.Resolve(m.host)
	if err := d.CheckPaths(v); err != nil {
		return err
	}
	next := &generation{webhooks: d.WebhookHashes(v)}
	next.refs.Store(1)
	save := func() error {
		if persist && (ctx.Err() != nil || m.file.Save(d) != nil) {
			return errSave
		}
		return nil
	}
	prepare := func(profiles []db.LLMProfile) error {
		for i := range profiles {
			p := &profiles[i]
			p.FromEnvironment = slices.ContainsFunc(snapshot.Fields, func(f settings.Field) bool {
				return f.Group == p.InstanceModelID && f.Source == "env"
			})
		}
		changed := len(profiles) > 0 && (m.current == nil || !slices.Equal(profiles, m.current.engine.InstanceProfiles))
		if m.store != nil && (edit != nil || changed) {
			return m.store.SyncInstanceModels(ctx, profiles, edit, save)
		}
		return save()
	}
	if err := (runtimeValues{v}).build(ctx, m, next, prepare); err != nil {
		next.release()
		return err
	}
	m.mu.Lock()
	previous := m.current
	egressproxy.SetGlobal(next.engine.GlobalProxy)
	m.live.ApplyEngine(next.engine)
	m.current = next
	m.doc = d
	m.mu.Unlock()
	if previous != nil {
		previous.release()
	}
	return nil
}

func (m *runtimeManager) settingsSnapshot() settings.Snapshot {
	_, s := m.doc.Resolve(m.host)
	if m.current != nil {
		s.ResourceErrors = m.current.resourceErrors
		s.Warnings = m.current.warnings
		s.Initialized = m.current.initialized
	}
	return s
}

type settingsRequest struct {
	Webhook     *settings.WebhookEdit   `json:"webhook,omitempty"`
	Revision    *int                    `json:"revision"`
	Changes     settings.Values         `json:"changes"`
	Model       string                  `json:"model,omitempty"`
	LinkedModel *db.LinkedModelSettings `json:"linked_model,omitempty"`
}

func (m *runtimeManager) settings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	reply := func(status int, v any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(v) }
	fail := func(status int, code string) {
		reply(status, map[string]string{"code": code, "message": http.StatusText(status)})
	}
	if r.URL.Path == "/api/v1/settings/paths" {
		m.edit.Lock()
		v, _ := m.doc.Resolve(m.host)
		m.edit.Unlock()
		root, err := filepath.EvalSymlinks(v["AEGISS_SETTINGS_ROOT"])
		if err != nil || !filepath.IsAbs(root) {
			fail(422, "invalid_settings_path")
			return
		}
		if kind := r.URL.Query().Get("kind"); kind != "" && kind != "file" {
			fail(422, "invalid_settings_path")
			return
		}
		items := []string{}
		visited := 0
		err = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
			visited++
			if visited > 2048 || len(items) >= 200 {
				return filepath.SkipAll
			}
			if e != nil || path == root {
				return e
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			info, e := d.Info()
			if e != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
				return nil
			}
			items = append(items, path)
			return nil
		})
		if err != nil {
			fail(422, "invalid_settings_path")
			return
		}
		reply(200, map[string]any{"items": items})
		return
	}
	var req settingsRequest
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if media != "application/json" || dec.Decode(&req) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || req.Revision == nil || (req.Changes == nil && req.Webhook == nil) {
			fail(400, "invalid_settings")
			return
		}
	}
	m.edit.Lock()
	if req.Revision == nil {
		state := m.settingsSnapshot()
		m.edit.Unlock()
		reply(200, state)
		return
	}
	if *req.Revision != m.doc.Revision {
		m.edit.Unlock()
		fail(409, "settings_conflict")
		return
	}
	if edit := req.LinkedModel; edit != nil {
		if r.Method != http.MethodPatch || m.store == nil || edit.ID <= 0 || !settings.ValidModelID(edit.InstanceModelID) {
			m.edit.Unlock()
			fail(422, "invalid_llm_profile")
			return
		}
		fields := m.settingsSnapshot().Fields
		for key := range req.Changes {
			if !slices.ContainsFunc(fields, func(f settings.Field) bool {
				return f.Key == key && f.Group == edit.InstanceModelID
			}) {
				m.edit.Unlock()
				fail(422, "invalid_settings")
				return
			}
		}
	}
	var next settings.Document
	var err error
	if hook := req.Webhook; hook != nil {
		if r.Method != http.MethodPatch || req.Model != "" || req.LinkedModel != nil || len(req.Changes) != 0 || m.store == nil {
			m.edit.Unlock()
			fail(422, "invalid_settings")
			return
		}
		next, err = m.doc.PatchWebhook(m.host, *hook)
		if err == nil && !hook.Revoke {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			_, lookupErr := m.store.GetProject(ctx, hook.Project)
			cancel()
			if lookupErr != nil {
				m.edit.Unlock()
				fail(422, "webhook_project_unavailable")
				return
			}
		}
	} else {
		next, err = m.doc.Patch(m.host, req.Changes)
	}
	if err != nil {
		m.edit.Unlock()
		fail(422, err.Error())
		return
	}
	if r.Method == http.MethodPost {
		m.edit.Unlock()
		v, _ := next.Resolve(m.host)
		if !slices.Contains(settings.SchemaModelIDs(v), req.Model) {
			fail(422, "invalid_settings")
			return
		}
		provider, _, err := modelprovider.Planner(v.Get, "AEGISS_"+req.Model, true)
		if err != nil || provider == nil {
			fail(422, "invalid_model")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), modelprovider.ConnectionTestTimeout)
		defer cancel()
		msg, stop, _, err := provider.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("Reply with OK.")}, MaxTokens: 32})
		if err != nil || strings.TrimSpace(msg.Text()) == "" {
			reason, message := modelTestFailure(err, stop)
			reply(http.StatusBadGateway, map[string]string{"code": "model_test_failed", "reason": reason, "message": message})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer m.edit.Unlock()
	if req.Model != "" || (len(req.Changes) == 0 && req.LinkedModel == nil && req.Webhook == nil) {
		fail(422, "invalid_settings")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if len(req.Changes) == 0 && req.Webhook == nil {
		// A routing or limit edit needs no settings file write or client rebuild.
		err = m.store.SyncInstanceModels(ctx, m.current.engine.InstanceProfiles, req.LinkedModel, nil)
	} else {
		err = m.activate(ctx, next, true, req.LinkedModel)
	}
	if err != nil {
		// Provider and connector errors can contain URLs, passwords or proxy details.
		switch {
		case errors.Is(err, db.ErrLockedModel):
			fail(409, db.ErrLockedModel.Error())
		case errors.Is(err, db.ErrModelConflict):
			fail(409, "model_conflict")
		case errors.Is(err, errSave):
			fail(500, errSave.Error())
		case errors.Is(err, settings.ErrPath):
			fail(422, settings.ErrPath.Error())
		default:
			fail(422, "settings_unavailable")
		}
		return
	}
	state := m.settingsSnapshot()
	reply(200, state)
}
