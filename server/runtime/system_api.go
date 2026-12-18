package runtimeapi

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/wingbywings/Aegiss/selfupdate"
)

const settingUpdateProxy = "update_proxy"

// MaintenanceState survives HTTP handler replacement on settings reload.
type MaintenanceState struct {
	startedAt time.Time
	updates   *systemUpdateManager
}

func NewMaintenanceState() *MaintenanceState {
	return &MaintenanceState{time.Now().UTC(), newSystemUpdateManager()}
}

type systemUpdateManager struct {
	mu            sync.Mutex
	phase         selfupdate.Phase
	progressPct   int
	message       string
	checking      bool
	staging       bool
	latest        *selfupdate.Release
	lastCheckedAt time.Time
	lastError     string
}

func newSystemUpdateManager() *systemUpdateManager {
	return &systemUpdateManager{
		phase:       selfupdate.PhaseIdle,
		progressPct: 0,
	}
}

func (a *aegissAPI) registerSystem(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v1/system/update/proxy", a.auth(a.saveUpdateProxy))
	mux.HandleFunc("GET /api/v1/system/metrics", a.auth(a.systemMetrics))
	mux.HandleFunc("GET /api/v1/system/update/status", a.auth(a.systemUpdateStatus))
	mux.HandleFunc("POST /api/v1/system/update/check", a.auth(a.checkSystemUpdate))
	mux.HandleFunc("POST /api/v1/system/update/apply", a.auth(a.applySystemUpdate))
}

func (a *aegissAPI) systemMetrics(w http.ResponseWriter, r *http.Request) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	samples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(samples)
	liveHeap := samples[0].Value.Uint64()

	var openConns, inUse, idle, maxOpen int
	var waitCount, waitDurationMs int64
	if a.store != nil {
		st := a.store.DBStats()
		openConns = st.OpenConnections
		inUse = st.InUse
		idle = st.Idle
		waitCount = st.WaitCount
		waitDurationMs = st.WaitDuration.Milliseconds()
		maxOpen = st.MaxOpenConnections
	}

	var activeExp, activeConv, activeMain int
	if a.live != nil {
		activeExp, activeConv, activeMain = a.live.RuntimeCounts()
	}

	sbMode := "unknown"
	sbEnabled := false
	if sb := a.activeSandbox(); sb != nil {
		cfg := sb.Config()
		sbMode = string(cfg.Mode)
		sbEnabled = sb.Enabled()
	}

	startedAt := a.startedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	uptime := int64(time.Since(startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	aegissJSON(w, http.StatusOK, map[string]any{
		"version":        a.version,
		"uptime_seconds": uptime,
		"started_at":     startedAt.UTC().Format(time.RFC3339),
		"go_version":     runtime.Version(),
		"goos":           runtime.GOOS,
		"goarch":         runtime.GOARCH,
		"num_cpu":        runtime.NumCPU(),
		"goroutines":     runtime.NumGoroutine(),
		"memory": map[string]any{
			"alloc_bytes":       mem.Alloc,
			"total_alloc_bytes": mem.TotalAlloc,
			"heap_inuse_bytes":  mem.HeapInuse,
			"live_heap_bytes":   liveHeap,
			"sys_bytes":         mem.Sys,
			"num_gc":            mem.NumGC,
		},
		"db": map[string]any{
			"open_connections":     openConns,
			"in_use":               inUse,
			"idle":                 idle,
			"wait_count":           waitCount,
			"wait_duration_ms":     waitDurationMs,
			"max_open_connections": maxOpen,
		},
		"runtime": map[string]any{
			"active_explorations":  activeExp,
			"active_conversations": activeConv,
			"active_main_agents":   activeMain,
			"sandbox_mode":         sbMode,
			"sandbox_enabled":      sbEnabled,
		},
	})
}

func (a *aegissAPI) storedUpdateProxy(ctx context.Context) string {
	if a.store == nil {
		return ""
	}
	raw, ok, err := a.store.GetSystemSetting(ctx, settingUpdateProxy)
	if err != nil || !ok {
		return ""
	}
	return strings.TrimSpace(raw)
}

func (a *aegissAPI) buildUpdateStatus(ctx context.Context) map[string]any {
	m := a.updateMgr
	if m == nil {
		m = newSystemUpdateManager()
	}
	m.mu.Lock()
	phase := m.phase
	pct := m.progressPct
	msg := m.message
	checking := m.checking
	staging := m.staging
	rel := m.latest
	checkedAt := m.lastCheckedAt
	lastErr := m.lastError
	m.mu.Unlock()

	updateAvailable := false
	var latestView any
	if rel != nil {
		cmp, comparable := selfupdate.CompareVersions(a.version, rel.TagName)
		updateAvailable = comparable && cmp < 0
		latestView = map[string]any{
			"tag_name":     rel.TagName,
			"name":         rel.Name,
			"body":         rel.Body,
			"published_at": rel.PublishedAt.UTC().Format(time.RFC3339),
			"html_url":     rel.HTMLURL,
		}
	}

	selfUpdateEnabled := os.Getenv("AEGISS_SELFUPDATE") == "1"
	_, versionComparable := selfupdate.CompareVersions(a.version, "0.0.0")
	var lastCheckedStr string
	if !checkedAt.IsZero() {
		lastCheckedStr = checkedAt.UTC().Format(time.RFC3339)
	}

	return map[string]any{
		"current_version":    a.version,
		"in_docker":          selfupdate.InDocker(),
		"selfupdate_enabled": selfUpdateEnabled,
		"can_apply":          selfUpdateEnabled && versionComparable && updateAvailable && !staging && !checking && lastErr == "" && phase != selfupdate.PhaseStaged,
		"repo":               selfupdate.Repo,
		"phase":              string(phase),
		"progress_pct":       pct,
		"message":            msg,
		"checking":           checking,
		"staging":            staging,
		"update_available":   updateAvailable,
		"latest_release":     latestView,
		"last_checked_at":    lastCheckedStr,
		"last_error":         lastErr,
		"proxy_set":          a.storedUpdateProxy(ctx) != "", "comparable": versionComparable,
	}
}

func (a *aegissAPI) saveUpdateProxy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy *string `json:"proxy"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Proxy == nil {
		aegissError(w, 422, "invalid_proxy")
		return
	}
	proxy := strings.TrimSpace(*req.Proxy)
	if _, err := selfupdate.ParseProxy(proxy); err != nil {
		aegissError(w, 422, "invalid_proxy")
		return
	}
	if err := a.store.SetSystemSetting(r.Context(), settingUpdateProxy, proxy); err != nil {
		aegissStoreError(w, err)
		return
	}
	a.systemUpdateStatus(w, r)
}

func (a *aegissAPI) systemUpdateStatus(w http.ResponseWriter, r *http.Request) {
	aegissJSON(w, http.StatusOK, a.buildUpdateStatus(r.Context()))
}

func (a *aegissAPI) checkSystemUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy *string `json:"proxy"`
	}
	if r.ContentLength > 0 && !aegissDecode(w, r, &req) {
		return
	}

	proxy := a.storedUpdateProxy(r.Context())
	if req.Proxy != nil {
		trimmed := strings.TrimSpace(*req.Proxy)
		if _, err := selfupdate.ParseProxy(trimmed); err != nil {
			aegissError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		proxy = trimmed

	}

	client, err := selfupdate.NewClient(proxy)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	m := a.updateMgr
	m.mu.Lock()
	if m.checking || m.staging || m.phase == selfupdate.PhaseStaged {
		m.mu.Unlock()
		aegissError(w, http.StatusConflict, "update_operation_in_progress")
		return
	}
	m.checking = true
	m.lastError = ""
	m.mu.Unlock()

	rel, fetchErr := selfupdate.FetchLatest(r.Context(), client)
	m.mu.Lock()
	m.checking = false
	m.lastCheckedAt = time.Now().UTC()
	if fetchErr != nil {
		m.latest = nil
		m.lastError = "update_check_failed"
	} else {
		m.latest = rel
		m.phase = selfupdate.PhaseIdle
		m.progressPct = 0
		m.message = ""
		m.lastError = ""
	}
	m.mu.Unlock()

	if fetchErr != nil {
		aegissJSON(w, http.StatusBadGateway, a.buildUpdateStatus(r.Context()))
		return
	}
	aegissJSON(w, http.StatusOK, a.buildUpdateStatus(r.Context()))
}

func (a *aegissAPI) applySystemUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy *string `json:"proxy"`
	}
	if r.ContentLength > 0 && !aegissDecode(w, r, &req) {
		return
	}
	if os.Getenv("AEGISS_SELFUPDATE") != "1" {
		aegissError(w, http.StatusConflict, "selfupdate_disabled")
		return
	}
	if _, ok := selfupdate.CompareVersions(a.version, "0.0.0"); !ok {
		aegissError(w, http.StatusConflict, "non_release_version")
		return
	}

	proxy := a.storedUpdateProxy(r.Context())
	if req.Proxy != nil {
		trimmed := strings.TrimSpace(*req.Proxy)
		if _, err := selfupdate.ParseProxy(trimmed); err != nil {
			aegissError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		proxy = trimmed

	}
	client, err := selfupdate.NewClient(proxy)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	m := a.updateMgr
	m.mu.Lock()
	if m.checking || m.staging || m.phase == selfupdate.PhaseStaged {
		m.mu.Unlock()
		aegissError(w, http.StatusConflict, "update_already_staging")
		return
	}
	rel := m.latest
	if rel == nil {
		m.mu.Unlock()
		aegissError(w, http.StatusConflict, "check_update_first")
		return
	}
	if cmp, ok := selfupdate.CompareVersions(a.version, rel.TagName); !ok || cmp >= 0 {
		m.mu.Unlock()
		aegissError(w, http.StatusConflict, "already_up_to_date")
		return
	}
	m.staging = true
	m.phase = selfupdate.PhaseDownload
	m.progressPct = 0
	m.message = "starting update"
	m.lastError = ""
	m.mu.Unlock()

	go func(target *selfupdate.Release) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := selfupdate.Stage(ctx, client, target, a.version, func(ph selfupdate.Phase, pct int, msg string) {
			m.mu.Lock()
			m.phase = ph
			if pct >= 0 {
				m.progressPct = pct
			}
			if msg != "" {
				m.message = msg
			}
			m.mu.Unlock()
		})
		m.mu.Lock()
		m.staging = false
		if err != nil {
			m.phase = selfupdate.PhaseFailed
			m.lastError = "update_stage_failed"
			m.message = "update_stage_failed"
			m.mu.Unlock()
			return
		}
		m.phase = selfupdate.PhaseStaged
		m.progressPct = 100
		m.mu.Unlock()

		if a.requestRestart != nil {
			time.Sleep(500 * time.Millisecond)
			a.requestRestart()
		}
	}(rel)

	aegissJSON(w, http.StatusAccepted, map[string]any{
		"started": true,
		"status":  a.buildUpdateStatus(r.Context()),
	})
}
