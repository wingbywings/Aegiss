package runtimeapi

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (a *aegissAPI) projectEntities(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.PathValue("entity") != "" {
		id, ok := aegissID(w, r, "entity")
		if !ok {
			return
		}
		item, err := a.store.GetEntity(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		links, err := a.store.ListEntityLinks(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"item": item, "links": links})
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListEntities(r.Context(), project, after, r.URL.Query().Get("kind"), aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.ProjectEntity) int64 { return item.ID })
}

func (a *aegissAPI) projectUploads(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.PathValue("upload") != "" {
		id, ok := aegissID(w, r, "upload")
		if !ok {
			return
		}
		upload, path, err := a.store.GetProjectUpload(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		body, err := execution.ReadProjectUpload(a.dataDir, project, path, upload, maxAegissUpload)
		if err != nil {
			aegissError(w, http.StatusConflict, "input_integrity_failed")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		name := upload.Name
		if name == "" {
			name = fmt.Sprintf("input-%d", id)
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("ETag", strconv.Quote(upload.SHA256))
		_, _ = w.Write(body)
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListUploads(r.Context(), project, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.ProjectUpload) int64 { return item.ID })
}

func (a *aegissAPI) saveMemoryNote(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var input struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Text = strings.TrimSpace(input.Text)
	if !boundedText(input.Title, 160) || !boundedText(input.Text, 4000) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_memory_note")
		return
	}
	redact, err := a.store.ProjectTextRedactor(r.Context(), a.vault, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	input.Title, input.Text = redact(input.Title), redact(input.Text)
	raw, err := json.Marshal(input)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	digest := appDigest(raw)
	note, err := a.store.SaveEntityGraph(r.Context(), project, db.ProjectEntity{
		Kind: "memory_note", Source: fmt.Sprintf("project:%d/note:%s", project, digest), Version: digest, Evidence: raw,
	}, nil)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, note)
}

func (a *aegissAPI) entityNeighbors(w http.ResponseWriter, r *http.Request) {
	project, entity, ok := aegissPair(w, r, "entity")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	if depth := query.Get("depth"); depth != "" && depth != "1" {
		aegissError(w, http.StatusUnprocessableEntity, "unsupported_graph_depth")
		return
	}
	items, err := a.store.EntityNeighbors(r.Context(), project, entity, after, query.Get("relation"), aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(item db.EntityNeighbor) int64 { return item.ID })
}

func (a *aegissAPI) runGraph(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	current, err := a.store.GetProjectRun(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	steps, err := a.store.ListRunPlan(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	inputs, err := a.store.ListRunInputVersions(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	artifacts, err := a.store.ListRunArtifacts(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	proposals, err := a.store.RunProposalSnapshot(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	def, err := a.store.RunDefinition(ctx, current)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	knowledge := []map[string]any{}
	for _, ref := range def.ContextEntities {
		id, err := strconv.ParseInt(ref, 10, 64)
		if err != nil {
			continue
		}
		item, err := a.store.GetEntity(ctx, project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		links, err := a.store.ListEntityLinks(ctx, project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		knowledge = append(knowledge, map[string]any{"item": item, "links": links})
	}
	parent, err := a.store.ParentFork(ctx, project, run)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{"run": current, "steps": steps, "inputs": inputs, "artifacts": artifacts,
		"proposals": proposals, "knowledge": knowledge, "fork": parent, "research": def.Research})
}
