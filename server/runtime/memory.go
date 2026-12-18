package runtimeapi

import (
	"database/sql"
	"errors"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/memory"
	"github.com/wingbywings/Aegiss/internal/resource"
)

func (a *aegissAPI) registerMemory(mux *http.ServeMux) {
	if a.engine.Memory == nil {
		return
	}
	const p = "/api/v1/projects/{project}"
	const item = p + "/memories/{memory}"
	mux.HandleFunc("GET "+p+"/memories", a.auth(a.memories))
	mux.HandleFunc("POST "+p+"/memories", a.auth(a.memories))
	mux.HandleFunc("GET "+item, a.auth(a.memory))
	mux.HandleFunc("PATCH "+item, a.auth(a.memory))
	mux.HandleFunc("GET "+item+"/versions", a.auth(a.memoryVersions))
	mux.HandleFunc("GET "+item+"/proposals", a.auth(a.memoryProposals))
	mux.HandleFunc("POST "+item+"/proposals", a.auth(a.memoryProposals))
	mux.HandleFunc("GET "+item+"/uses", a.auth(a.memoryImpacts))
	mux.HandleFunc("POST "+item+"/rechecks", a.auth(a.memoryRecheck))
	mux.HandleFunc("GET "+p+"/runs/{run}/memory", a.auth(a.runMemoryUses))
	mux.HandleFunc("POST "+p+"/search", a.auth(a.memorySearch))
	mux.HandleFunc("GET "+p+"/memory/settings", a.auth(a.memorySettings))
	mux.HandleFunc("PUT "+p+"/memory/settings", a.auth(a.memorySettings))
	mux.HandleFunc("POST "+p+"/memory/projection", a.auth(a.memoryProjection))
	mux.HandleFunc("POST "+p+"/memory/index", a.auth(a.memoryIndex))
}

func memoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, memory.ErrInvalid):
		aegissError(w, http.StatusBadRequest, "invalid_memory")
	case errors.Is(err, db.ErrVectorUnavailable):
		aegissError(w, http.StatusServiceUnavailable, "memory_index_unavailable")
	case errors.Is(err, resource.ErrEmbedding):
		aegissError(w, http.StatusBadGateway, "embedding_unavailable")
	default:
		aegissStoreError(w, err)
	}
}

func (a *aegissAPI) redactMemory(w http.ResponseWriter, r *http.Request, project int64) (func(*memory.Content), bool) {
	sanitize, err := a.engine.Memory.ProjectRedactor(r.Context(), project)
	if err != nil {
		memoryError(w, err)
		return nil, false
	}
	return func(c *memory.Content) {
		c.Title, c.Text, c.Conditions = sanitize(c.Title), sanitize(c.Text), sanitize(c.Conditions)
	}, true
}

func (a *aegissAPI) memories(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	clean, ok := a.redactMemory(w, r, project)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListMemories(r.Context(), project, after, aegissPageSize+1)
		if err != nil {
			memoryError(w, err)
			return
		}
		for i := range items {
			clean(&items[i].Content)
		}
		aegissPage(w, items, func(item db.Memory) int64 { return item.ID })
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var form db.MemoryCreate
	if !aegissDecode(w, r, &form) {
		return
	}
	clean(&form.Content)
	item, err := a.store.CreateMemory(r.Context(), project, key, form)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, item.Revision, item)
}

func (a *aegissAPI) memory(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "memory")
	if !ok {
		return
	}
	clean, ok := a.redactMemory(w, r, project)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		item, err := a.store.GetMemory(r.Context(), project, id)
		if err != nil {
			memoryError(w, err)
			return
		}
		clean(&item.Content)
		aegissResource(w, http.StatusOK, item.Revision, item)
		return
	}
	expected, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var form db.MemoryChange
	if !aegissDecode(w, r, &form) {
		return
	}
	if form.Content != nil {
		clean(form.Content)
	}
	item, err := a.store.ChangeMemory(r.Context(), project, id, expected, key, form)
	if err != nil {
		memoryError(w, err)
		return
	}
	clean(&item.Content)
	aegissResource(w, http.StatusOK, item.Revision, item)
}

func (a *aegissAPI) memoryVersions(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "memory")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	clean, ok := a.redactMemory(w, r, project)
	if !ok {
		return
	}
	items, err := a.store.MemoryVersions(r.Context(), project, id, int(after), aegissPageSize+1)
	if err != nil {
		memoryError(w, err)
		return
	}
	for i := range items {
		clean(&items[i].Content)
	}
	aegissPage(w, items, func(item db.Memory) int64 { return int64(item.Revision) })
}

func (a *aegissAPI) memoryProposals(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "memory")
	if !ok {
		return
	}
	clean, ok := a.redactMemory(w, r, project)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.MemoryProposals(r.Context(), project, id, after, aegissPageSize+1)
		if err != nil {
			memoryError(w, err)
			return
		}
		for i := range items {
			clean(&items[i].Content)
		}
		aegissPage(w, items, func(item db.MemoryProposal) int64 { return item.ID })
		return
	}
	expected, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var form db.MemoryObservation
	if !aegissDecode(w, r, &form) {
		return
	}
	clean(&form.Content)
	row, err := a.store.ProposeMemory(r.Context(), project, id, expected, key, form)
	if err != nil {
		memoryError(w, err)
		return
	}
	clean(&row.Content)
	aegissJSON(w, http.StatusCreated, row)
}

func (a *aegissAPI) memoryImpacts(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "memory")
	if !ok {
		return
	}
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.MemoryImpacts(r.Context(), project, id, after, aegissPageSize+1)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissPage(w, items, func(item db.MemoryUse) int64 { return item.Run })
}

func (a *aegissAPI) memoryRecheck(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "memory")
	if !ok {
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
	var form struct {
		Run int64 `json:"run_id,string"`
	}
	if !aegissDecode(w, r, &form) {
		return
	}
	if form.Run <= 0 {
		memoryError(w, memory.ErrInvalid)
		return
	}
	run, err := a.store.RecheckMemoryRun(r.Context(), project, id, form.Run, revision, key)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissJSON(w, http.StatusAccepted, run)
}

func (a *aegissAPI) runMemoryUses(w http.ResponseWriter, r *http.Request) {
	project, run, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	if _, err := a.store.GetProjectRun(r.Context(), project, run); err != nil {
		memoryError(w, err)
		return
	}
	clean, ok := a.redactMemory(w, r, project)
	if !ok {
		return
	}
	items, err := a.store.RunMemories(r.Context(), project, run, 0, false)
	if err != nil {
		memoryError(w, err)
		return
	}
	for i := range items {
		clean(&items[i].Content)
	}
	aegissJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *aegissAPI) memorySearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var query db.MemoryQuery
	if !aegissDecode(w, r, &query) {
		return
	}
	result, err := a.engine.Memory.Search(r.Context(), project, query)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, result)
}

func (a *aegissAPI) memorySettings(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodPut {
		var form struct {
			Enabled *bool `json:"curator_enabled"`
		}
		if !aegissDecode(w, r, &form) {
			return
		}
		if form.Enabled == nil {
			memoryError(w, memory.ErrInvalid)
			return
		}
		if err := a.store.SetMemoryCurator(r.Context(), project, *form.Enabled); err != nil {
			memoryError(w, err)
			return
		}
	}
	settings, err := a.store.MemorySettings(r.Context(), project)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, struct {
		db.MemorySettings
		Models      []db.MemoryIndexConfig `json:"available_indexes"`
		VectorReady bool                   `json:"vector_ready"`
	}{settings, a.engine.Memory.ProjectProfiles(project), a.engine.Memory.VectorReady})
}

func (a *aegissAPI) memoryProjection(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if err := a.engine.Memory.WriteProjection(r.Context(), project); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if _, scopeErr := a.store.GetProject(r.Context(), project); scopeErr != nil {
				memoryError(w, scopeErr)
				return
			}
			aegissError(w, http.StatusConflict, "projection_busy")
			return
		}
		memoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *aegissAPI) memoryIndex(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		memoryError(w, err)
		return
	}
	var form struct {
		Binding string                  `json:"binding"`
		Probes  []execution.MemoryProbe `json:"probes,omitempty"`
	}
	if !aegissDecode(w, r, &form) {
		return
	}
	if form.Probes != nil {
		if err := a.engine.Memory.ActivateIndex(r.Context(), project, form.Binding, form.Probes); err != nil {
			memoryError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	count, err := a.engine.Memory.IndexBatch(r.Context(), project, form.Binding, 4)
	if err != nil {
		memoryError(w, err)
		return
	}
	aegissJSON(w, http.StatusOK, map[string]int{"indexed": count})
}
