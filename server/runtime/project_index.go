package runtimeapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func (a *aegissAPI) projectVector(w http.ResponseWriter, r *http.Request) (int64, bool) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return 0, false
	}
	if !a.embeddingSource.Serves(project) {
		aegissError(w, http.StatusNotFound, "not_found")
		return 0, false
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		aegissStoreError(w, err)
		return 0, false
	}
	return project, true
}

func (a *aegissAPI) indexStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.projectVector(w, r); !ok {
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"available": a.vectorReady, "model": a.embeddingSource.Model, "dimensions": a.embeddingSource.Dimensions,
	})
}

func (a *aegissAPI) indexDocument(w http.ResponseWriter, r *http.Request) {
	project, ok := a.projectVector(w, r)
	if !ok {
		return
	}
	if !a.vectorReady {
		aegissError(w, http.StatusServiceUnavailable, "vector_extension_unavailable")
		return
	}
	var req struct {
		Upload string `json:"input_version"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	id, err := strconv.ParseInt(req.Upload, 10, 64)
	if err != nil || id <= 0 || req.Upload != strconv.FormatInt(id, 10) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_input_version")
		return
	}
	ctx := r.Context()
	prior, err := a.store.GetIndexDocument(ctx, project, id, a.embeddingSource.Binding)
	switch {
	case err == nil:
		prior.Text, err = a.store.RedactProjectText(ctx, a.vault, project, prior.Text)
		if err != nil {
			aegissError(w, http.StatusServiceUnavailable, "project_sanitization_unavailable")
			return
		}
		aegissJSON(w, http.StatusOK, prior)
		return
	case !errors.Is(err, sql.ErrNoRows):
		aegissStoreError(w, err)
		return
	}
	upload, file, err := a.store.GetProjectUpload(ctx, project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	raw, err := execution.ReadProjectUpload(a.dataDir, project, file, upload, resource.MaxIndexText)
	if err != nil || !validIndexText(string(raw)) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_index_text")
		return
	}
	clean, err := a.store.RedactProjectText(ctx, a.vault, project, string(raw))
	if err != nil {
		aegissError(w, http.StatusServiceUnavailable, "project_sanitization_unavailable")
		return
	}
	embedding, err := a.embeddingSource.Embed(ctx, clean)
	if err != nil {
		aegissError(w, http.StatusBadGateway, "embedding_unavailable")
		return
	}
	item, err := a.store.SaveIndexDocument(ctx, project, id, a.embeddingSource.Binding, clean, embedding)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, item)
}

func (a *aegissAPI) searchIndex(w http.ResponseWriter, r *http.Request) {
	project, ok := a.projectVector(w, r)
	if !ok {
		return
	}
	if !a.vectorReady {
		aegissError(w, http.StatusServiceUnavailable, "vector_extension_unavailable")
		return
	}
	var req struct {
		Query string `json:"query"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if !validIndexText(req.Query) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_index_text")
		return
	}
	ctx := r.Context()
	redact, err := a.store.ProjectTextRedactor(ctx, a.vault, project)
	if err != nil {
		aegissError(w, http.StatusServiceUnavailable, "project_sanitization_unavailable")
		return
	}
	embedding, err := a.embeddingSource.Embed(ctx, redact(req.Query))
	if err != nil {
		aegissError(w, http.StatusBadGateway, "embedding_unavailable")
		return
	}
	results, err := a.store.SearchIndexDocuments(ctx, project, a.embeddingSource.Binding, embedding)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	for i := range results {
		results[i].Text = redact(results[i].Text)
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": results})
}

func validIndexText(s string) bool {
	return len(s) <= resource.MaxIndexText && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && strings.TrimSpace(s) != ""
}
