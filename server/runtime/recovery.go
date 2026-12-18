package runtimeapi

import (
	"net/http"

	"github.com/wingbywings/Aegiss/internal/execution"
)

// A restored instance serves its retained evidence with background dispatch
// stopped. The login endpoints authenticate access to that evidence.
func NewRecoveryHandler(engine execution.Engine, version string) http.Handler {
	return readOnlyHandler(engine, version, "X-Aegiss-Recovery", "recovery_hold")
}

func NewUpgradeHandler(engine execution.Engine, version string) http.Handler {
	return readOnlyHandler(engine, version, "X-Aegiss-Upgrade", "upgrade_pending")
}

func readOnlyHandler(engine execution.Engine, version, header, reason string) http.Handler {
	next := NewAegissHandler(engine, version, nil, ResourceBindings{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(header, "read-only")
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case r.Method == http.MethodGet || r.Method == http.MethodHead,
			r.Method == http.MethodPost && (r.URL.Path == "/api/v1/setup" || r.URL.Path == "/api/v1/sessions"),
			r.Method == http.MethodDelete && r.URL.Path == "/api/v1/sessions/current":
			next.ServeHTTP(w, r)
		default:
			aegissError(w, http.StatusLocked, reason)
		}
	})
}
