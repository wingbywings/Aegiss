package runtimeapi

import (
	"net/http"
	"strings"

	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/projectarchive"
)

func (a *aegissAPI) exportProject(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	encrypted := strings.HasSuffix(r.URL.Path, "/archive")
	if encrypted && a.archiveKey == nil {
		aegissError(w, http.StatusServiceUnavailable, "archive_key_unavailable")
		return
	}
	ctx := r.Context()
	raw, err := a.store.ProjectSummary(ctx, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if len(raw) > projectarchive.MaxBytes {
		aegissError(w, http.StatusRequestEntityTooLarge, "project_summary_too_large")
		return
	}
	redact, err := a.store.ProjectTextRedactor(ctx, a.vault, project)
	if err != nil {
		aegissError(w, http.StatusServiceUnavailable, "project_sanitization_unavailable")
		return
	}
	summary, err := credential.RedactJSONStrings(raw, redact)
	if err != nil {
		aegissError(w, http.StatusServiceUnavailable, "project_sanitization_unavailable")
		return
	}
	if len(summary) > projectarchive.MaxBytes {
		aegissError(w, http.StatusRequestEntityTooLarge, "project_summary_too_large")
		return
	}
	if encrypted {
		sealed, err := a.archiveKey.Seal(summary)
		if err != nil {
			aegissError(w, http.StatusServiceUnavailable, "archive_unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="project-summary.aegiss"`)
		_, _ = w.Write(sealed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="project-summary.json"`)
	_, _ = w.Write(summary)
}
