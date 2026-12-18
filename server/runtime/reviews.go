package runtimeapi

import (
	"mime"
	"net/http"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func (a *aegissAPI) evidenceReview(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		items, err := a.store.ListEvidence(ctx, project, run)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var decision db.ReviewDecision
	if !aegissDecode(w, r, &decision) {
		return
	}
	decision.Note = strings.TrimSpace(decision.Note)
	if decision.Evidence == "" || !validDigest(decision.Evidence) || !boundedText(decision.Note, 3000) ||
		(decision.Action != "reject" && decision.Action != "rework") ||
		(decision.Action != "rework" && (decision.Step != "" || decision.Text != nil)) ||
		(decision.Step != "" && !taskplan.ValidRoleKey(decision.Step)) ||
		(decision.Text != nil && (decision.Step == "" || len(*decision.Text) > 48<<10 || strings.ContainsRune(*decision.Text, 0))) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_review")
		return
	}
	var err error
	decision.Note, err = a.store.RedactProjectText(ctx, a.vault, project, decision.Note)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	result, err := a.store.ReviewEvidence(ctx, project, run, int64(revision), key, decision)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, int(result.Revision), result)
}

func (a *aegissAPI) reviewArtifact(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	id, ok := aegissID(w, r, "package")
	if !ok {
		return
	}
	record, err := a.store.EvidenceByID(r.Context(), project, run, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	name := r.PathValue("artifact")
	for _, file := range record.Evidence.Artifacts {
		if file.ID != "artifact:"+name {
			continue
		}
		data, err := execution.ReadArtifact(a.dataDir, project, run, db.RunArtifact{
			Name: name, Size: file.Size, SHA256: file.SHA256, AttemptID: file.AttemptID, StorageRun: file.SourceRun, StorageAttempt: file.SourceAttempt,
		})
		if err != nil {
			aegissError(w, http.StatusConflict, "artifact_integrity_error")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		_, _ = w.Write(data)
		return
	}
	aegissError(w, http.StatusNotFound, "not_found")
}
