package runtimeapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func (a *aegissAPI) registerExtensions(mux *http.ServeMux) {
	const root = "/api/v1/projects/{project}/extensions"
	mux.HandleFunc("GET "+root, a.auth(a.extensions))
	mux.HandleFunc("POST "+root, a.auth(a.extensions))
	mux.HandleFunc("DELETE "+root+"/{extension}", a.auth(a.extensions))
	mux.HandleFunc("GET "+root+"/{extension}/events", a.auth(a.extensionEvents))
	mux.HandleFunc("POST "+root+"/{extension}/{action}", a.auth(a.extensions))
	mux.HandleFunc("POST /api/v1/extensions/{extension}/events", a.receiveExtensionEvent)
}

func extensionError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, db.ErrExtensionToken):
		aegissError(w, 401, "extension_token_required")
	case errors.Is(err, db.ErrExtensionEnvelope):
		aegissError(w, 422, "invalid_extension_request")
	case errors.Is(err, db.ErrExtensionRate):
		writeRateLimited(w, time.Minute)
	case errors.Is(err, db.ErrAegissConflict), errors.Is(err, db.ErrAegissStale):
		aegissError(w, 409, "extension_conflict")
	default:
		aegissStoreError(w, err)
	}
	return true
}

func (a *aegissAPI) extensions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == "GET" {
		entries, err := a.store.Extensions(ctx, p)
		if extensionError(w, err) {
			return
		}
		aegissJSON(w, 200, map[string]any{"extensions": entries})
		return
	}
	if r.Method == http.MethodDelete {
		id, ok := aegissID(w, r, "extension")
		if !ok {
			return
		}
		revision, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		if extensionError(w, a.store.DeleteExtension(ctx, p, id, int64(revision))) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var entry db.DomainExtension
	var secret string
	var err error
	switch action := r.PathValue("action"); action {
	case "":
		var req struct {
			Name  string `json:"name"`
			Topic string `json:"topic"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		entry, secret, err = a.store.CreateExtension(ctx, p, req.Name, req.Topic)
	case "rotate", "revoke":
		id, ok := aegissID(w, r, "extension")
		if !ok {
			return
		}
		var req struct {
			Revision int64 `json:"revision"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		entry, secret, err = a.store.ChangeExtension(ctx, p, id, req.Revision, action == "rotate")
	default:
		aegissError(w, 404, "unknown_action")
		return
	}
	if extensionError(w, err) {
		return
	}
	out := map[string]any{"extension": entry}
	if secret != "" {
		out["token"] = secret
	}
	aegissJSON(w, 200, out)
}

func (a *aegissAPI) extensionEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "extension")
	if !ok {
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	items, err := a.store.ListExtensionEvents(r.Context(), p, id, limit)
	if extensionError(w, err) {
		return
	}
	aegissJSON(w, 200, map[string]any{"events": items})
}

func (a *aegissAPI) receiveExtensionEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "extension")
	if !ok {
		return
	}
	ip := clientIP(r, a.trustProxy)
	if blocked, wait := a.tokenFailLimiter.IsBlocked(ip); blocked {
		writeRateLimited(w, wait)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		token = ""
	}
	var input db.ExtensionEnvelope
	if !aegissDecodeLimit(w, r, &input, 20<<10) {
		return
	}
	receipt, err := a.store.ReceiveExtensionEvent(r.Context(), id, token, input, time.Now())
	if errors.Is(err, db.ErrExtensionToken) {
		a.tokenFailLimiter.RecordFailure(ip)
	}
	if extensionError(w, err) {
		return
	}
	if receipt.Replay {
		aegissJSON(w, 200, receipt)
		return
	}
	if a.live != nil {
		select {
		case a.live.extensionWake <- struct{}{}:
		default:
		}
	}
	aegissJSON(w, 202, receipt)
}

// Signals are only a latency optimization. Queued events survive downtime.
// Wakeups never run the ordinary interval or research scheduler early.
func (le *LiveEngine) RunExtensionEvents(ctx context.Context) {
	if le == nil || le.store == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		pending, err := le.store.PendingExtensionFires(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("[extensions] list pending fires: %v", err)
		}
		for _, pair := range pending {
			if ctx.Err() != nil {
				return
			}
			le.lifecycle.RLock()
			engine := le.engine.Load()
			sb := engine.Sandbox
			if sb == nil {
				sb = sandbox.Default()
			}
			b := prepareTaskInputs(ctx, nil, func(task int64) string { return taskWorkspaceRoot(engine.DataDir, sb, task) })
			fire, err := le.store.DispatchExtensionFire(ctx, pair[0], pair[1], time.Now(), &b.TaskFileBatch)
			b.finish(err == nil && !fire.Replay && fire.Task > 0)
			if err == nil {
				le.launchOrdinary(ctx, fire)
			} else if ctx.Err() == nil {
				log.Printf("[extensions] dispatch %d failed", pair[1])
			}
			le.lifecycle.RUnlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-le.extensionWake:
		}
	}
}
