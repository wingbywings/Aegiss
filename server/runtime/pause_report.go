package runtimeapi

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (a *aegissAPI) pauseReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	q := r.URL.Query()
	project := queryProjectID(r)
	if q.Has("project_id") && project == 0 {
		aegissError(w, 400, "invalid_project")
		return
	}
	offset := 0
	if q.Has("offset") {
		n, err := strconv.ParseInt(q.Get("offset"), 10, 32)
		if err != nil || n < 0 {
			aegissError(w, 400, "invalid_offset")
			return
		}
		offset = int(n)
	}
	report, err := a.store.ExplorationGraph(id).PauseReport(r.Context(), project, q.Get("incident"), offset)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, report)
}

func (a *aegissAPI) pauseMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	q := r.URL.Query()
	until := time.Now().UTC()
	var err error
	if q.Has("until") {
		until, err = time.Parse(time.RFC3339, q.Get("until"))
		if err != nil {
			aegissError(w, 400, "invalid_until")
			return
		}
	}
	from := until.Add(-24 * time.Hour)
	if q.Has("from") {
		from, err = time.Parse(time.RFC3339, q.Get("from"))
	}
	if err != nil || !from.Before(until) {
		aegissError(w, 400, "invalid_interval")
		return
	}
	var task int64
	if q.Has("task_id") {
		task, err = strconv.ParseInt(q.Get("task_id"), 10, 64)
		if err != nil || task < 1 {
			aegissError(w, 400, "invalid_task")
			return
		}
	}
	if _, err = a.store.GetProject(r.Context(), project); err != nil {
		aegissStoreError(w, err)
		return
	}
	body, err := a.store.PauseMetrics(r.Context(), project, task, from, until)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, body)
}

func (le *LiveEngine) auditControl(id int64, when time.Time, actor, action string, intent, attempt int64, reason string, accepted bool) {
	if le.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := le.store.ExplorationGraph(id).RecordControl(ctx, when, actor, action, intent, attempt, reason, accepted); err != nil {
		log.Printf("[pause] task %d control audit: %v", id, err)
	}
}

// Only inspect the existing sandbox. A Docker state flag is not a timestamped
// event. Stop sampling on a change of container instance, resume or timeout.
func (le *LiveEngine) observePauseResources(task int64, key string) {
	sb := le.taskSandbox()
	if key == "" || sb == nil || !sb.Enabled() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		g := le.store.ExplorationGraph(task)
		var samples []db.PauseResource
		for _, wait := range []time.Duration{0, 3 * time.Second, 5 * time.Second} {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			info, err := sb.Inspect(ctx, taskSandboxTarget(task), false)
			if err != nil || info.ShortID == "" {
				return
			}
			if len(samples) > 0 && (info.ShortID != samples[0].Container || info.StartedAt != samples[0].Started) {
				return
			}
			samples = append(samples, db.PauseResource{At: time.Now().UTC(), Container: info.ShortID, State: info.State, Memory: info.MemLimitBytes, Started: info.StartedAt, Finished: info.FinishedAt, OOM: info.OOMKilled, Exit: info.ExitCode})
			if err = g.SavePauseResources(ctx, key, samples); err != nil {
				log.Printf("[pause] task %d resource audit: %v", task, err)
				return
			}
			if info.State != "running" {
				return
			}
		}
	}()
}
