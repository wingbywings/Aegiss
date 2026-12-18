package runtimeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

const settingSandboxOverrides = "sandbox_runtime_overrides"

// LoadSandboxOverrides restores persisted sandbox overrides from PostgreSQL.
func LoadSandboxOverrides(ctx context.Context, store *db.AegissStore, sb *sandbox.Manager) {
	if store == nil || sb == nil {
		return
	}
	raw, ok, err := store.GetSystemSetting(ctx, settingSandboxOverrides)
	if err != nil || !ok || raw == "" {
		return
	}
	var overrides sandbox.RuntimeOverrides
	if json.Unmarshal([]byte(raw), &overrides) == nil {
		sb.ApplyOverrides(overrides)
	}
}

func (a *aegissAPI) registerSandbox(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sandbox/status", a.auth(a.sandboxStatus))
	mux.HandleFunc("PUT /api/v1/sandbox/config", a.auth(a.sandboxUpdateConfig))
	mux.HandleFunc("GET /api/v1/sandbox/containers", a.auth(a.sandboxContainers))
	mux.HandleFunc("POST /api/v1/tasks/{id}/sandbox/{action}", a.auth(a.withWorkspace(a.taskSandboxAction)))
}

func (a *aegissAPI) activeSandbox() *sandbox.Manager {
	if a.engine.Sandbox != nil {
		return a.engine.Sandbox
	}
	return sandbox.Default()
}

func (a *aegissAPI) sandboxStatus(w http.ResponseWriter, r *http.Request) {
	sb := a.activeSandbox()
	if sb == nil {
		aegissError(w, 503, "sandbox_uninitialized")
		return
	}
	aegissJSON(w, http.StatusOK, sb.StatusWithStats(r.Context(), r.URL.Query().Get("stats") == "1"))
}

func (a *aegissAPI) sandboxContainers(w http.ResponseWriter, r *http.Request) {
	sb := a.activeSandbox()
	if sb == nil {
		aegissJSON(w, http.StatusOK, map[string]any{"containers": []sandbox.ContainerInfo{}})
		return
	}
	st := sb.StatusWithStats(r.Context(), r.URL.Query().Get("stats") == "1")
	aegissJSON(w, http.StatusOK, map[string]any{"containers": st.Containers})
}

var sandboxSettingsMu sync.Mutex

func (a *aegissAPI) sandboxUpdateConfig(w http.ResponseWriter, r *http.Request) {
	sb := a.activeSandbox()
	if sb == nil {
		aegissError(w, http.StatusServiceUnavailable, "sandbox_uninitialized")
		return
	}
	var overrides sandbox.RuntimeOverrides
	if !aegissDecode(w, r, &overrides) {
		return
	}
	for _, v := range []*string{overrides.Image, overrides.Network} {
		if v != nil && (*v != strings.TrimSpace(*v) || strings.ContainsAny(*v, " \t\r\n\x00") || len(*v) > 512) {
			aegissError(w, 422, "invalid_sandbox_override")
			return
		}
	}
	if a.store == nil {
		aegissError(w, 503, "settings_unavailable")
		return
	}
	if err := persistSandbox(r.Context(), a.store, sb, overrides); err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, sb.Status(r.Context()))
}

func persistSandbox(ctx context.Context, store *db.AegissStore, sb *sandbox.Manager, next sandbox.RuntimeOverrides) error {
	sandboxSettingsMu.Lock()
	defer sandboxSettingsMu.Unlock()
	var cur sandbox.RuntimeOverrides
	raw, ok, err := store.GetSystemSetting(ctx, settingSandboxOverrides)
	if err != nil {
		return err
	}
	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &cur); err != nil {
			return err
		}
	}
	if next.Image != nil {
		cur.Image = next.Image
	}
	if next.Network != nil {
		cur.Network = next.Network
	}
	if next.MemoryMB != nil {
		cur.MemoryMB = next.MemoryMB
	}
	if next.CPUs != nil {
		cur.CPUs = next.CPUs
	}
	if next.PidsLimit != nil {
		cur.PidsLimit = next.PidsLimit
	}
	if next.ShmSizeMB != nil {
		cur.ShmSizeMB = next.ShmSizeMB
	}
	if next.Runtime != nil {
		cur.Runtime = next.Runtime
	}
	if next.AutoStopOnComplete != nil {
		cur.AutoStopOnComplete = next.AutoStopOnComplete
	}
	if next.SessionIdleMinutes != nil {
		cur.SessionIdleMinutes = next.SessionIdleMinutes
	}
	data, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	if err := store.SetSystemSetting(ctx, settingSandboxOverrides, string(data)); err != nil {
		return err
	}
	sb.ApplyOverrides(next)
	return nil
}

func (a *aegissAPI) taskSandboxAction(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	if item, err := a.store.GetExploration(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	} else if item == nil {
		aegissError(w, http.StatusNotFound, "not_found")
		return
	}
	sb := a.activeSandbox()
	if sb == nil || !sb.Enabled() {
		aegissError(w, http.StatusConflict, "sandbox_docker_disabled")
		return
	}
	target := sandbox.Target{Scope: sandbox.ScopeTask, OwnerID: strconv.FormatInt(id, 10)}
	switch r.PathValue("action") {
	case "start":
		cid, err := sb.Ensure(r.Context(), target)
		if err != nil {
			aegissError(w, http.StatusInternalServerError, err.Error())
			return
		}
		info, _ := sb.Inspect(r.Context(), target, false)
		aegissJSON(w, http.StatusOK, map[string]any{"container_id": cid, "container": info})
	case "stop":
		if err := sb.Stop(r.Context(), target); err != nil {
			aegissError(w, http.StatusInternalServerError, err.Error())
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"stopped": true})
	case "remove":
		if err := sb.Remove(r.Context(), target); err != nil {
			aegissError(w, http.StatusInternalServerError, err.Error())
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"removed": true})
	case "reset", "recreate":
		info, err := sb.Recreate(r.Context(), target, false)
		if err != nil {
			aegissError(w, http.StatusInternalServerError, err.Error())
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"container": info})
	default:
		aegissError(w, http.StatusNotFound, "unknown_sandbox_action")
	}
}
