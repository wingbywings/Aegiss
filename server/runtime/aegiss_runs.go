package runtimeapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

const maxAegissUpload = 64 << 20

func (a *aegissAPI) upload(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/octet-stream" {
		aegissError(w, http.StatusUnsupportedMediaType, "octet_stream_required")
		return
	}
	if _, err := a.store.GetProject(r.Context(), project); err != nil {
		aegissStoreError(w, err)
		return
	}
	name, err := url.PathUnescape(r.Header.Get("X-File-Name"))
	if err != nil || (name != "" && (!boundedText(name, 255) || strings.ContainsAny(name, "\\/\r\n\t"))) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_upload_name")
		return
	}

	staged, err := a.stageUpload(project, http.MaxBytesReader(w, r.Body, maxAegissUpload), nil)
	if err != nil {
		uploadError(w, err)
		return
	}
	// Completed bytes survive an ambiguous database reply.
	upload, err := a.store.RegisterNamedUpload(r.Context(), project, staged.path, staged.sha, staged.size, name)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, http.StatusCreated, upload)
}

type stagedUpload struct {
	path string
	sha  string
	size int64
}

var errUploadLarge = errors.New("project input exceeds file size limit")

func (a *aegissAPI) stageUpload(project int64, source io.Reader, verify func() error) (stagedUpload, error) {
	rel := filepath.Join("projects", strconv.FormatInt(project, 10), "inputs")
	dir := filepath.Join(a.dataDir, rel)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return stagedUpload{}, err
	}
	file, err := os.CreateTemp(dir, "input-*")
	if err != nil {
		return stagedUpload{}, err
	}
	preserve := false
	defer func() {
		if !preserve {
			_ = os.Remove(file.Name())
		}
	}()
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(source, maxAegissUpload+1))
	if copyErr == nil && size > maxAegissUpload {
		copyErr = errUploadLarge
	}
	if copyErr == nil && verify != nil {
		copyErr = verify()
	}
	if copyErr == nil {
		copyErr = file.Chmod(0o400)
	}
	if copyErr == nil {
		copyErr = file.Sync()
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return stagedUpload{}, err
	}
	preserve = true
	return stagedUpload{path: filepath.ToSlash(filepath.Join(rel, filepath.Base(file.Name()))), sha: hex.EncodeToString(hash.Sum(nil)), size: size}, nil
}

func uploadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.Is(err, errUploadLarge) || errors.As(err, &tooLarge) {
		aegissError(w, http.StatusRequestEntityTooLarge, "upload_too_large")
		return
	}
	aegissStoreError(w, err)
}

func (a *aegissAPI) startRun(w http.ResponseWriter, r *http.Request) {
	project, task, ok := aegissPair(w, r, "task")
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Revision int    `json:"task_revision"`
		Mode     string `json:"mode"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Revision < 1 || (req.Mode != "execute" && req.Mode != "auto") {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_run_configuration")
		return
	}
	if req.Mode == "execute" {
		saved, err := a.store.GetProjectTask(r.Context(), project, task)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		var def taskplan.Definition
		if saved.Revision == req.Revision && (json.Unmarshal(saved.Definition, &def) != nil || !taskplan.StaticPlan(def)) {
			aegissError(w, http.StatusUnprocessableEntity, "confirmed_plan_required")
			return
		}
	}
	start := a.store.CreateProjectRun
	if req.Mode == "auto" {
		start = a.store.CreateAutoProjectRun
	}
	item, err := start(r.Context(), project, task, req.Revision, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, int(item.Revision), item)
}

func aegissPair(w http.ResponseWriter, r *http.Request, name string) (int64, int64, bool) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return 0, 0, false
	}
	id, ok := aegissID(w, r, name)
	return project, id, ok
}

func (a *aegissAPI) runs(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var task int64
	if r.PathValue("task") != "" {
		task, ok = aegissID(w, r, "task")
		if !ok {
			return
		}
	}
	cursor, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	items, err := a.store.ListProjectRuns(r.Context(), project, task, cursor, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, items, func(run db.ProjectRun) int64 { return run.ID })
}

func (a *aegissAPI) run(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	item, err := a.store.GetProjectRun(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	def, err := a.store.RunDefinition(r.Context(), item)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	var reason string
	var needsInput bool
	if item.State == "waiting" {
		wait, err := a.store.GetRunWait(r.Context(), project, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if wait != nil {
			reason = wait.Reason
			if wait.NeedsInput {
				policy, err := a.store.GetControlPolicy(r.Context(), project)
				if err != nil {
					aegissStoreError(w, err)
					return
				}
				needsInput = policy.Resume == "allow"
			}
		}
	}
	aegissResource(w, http.StatusOK, int(item.Revision), struct {
		db.ProjectRun
		Comparison   bool   `json:"comparison,omitempty"`
		WaitReason   string `json:"wait_reason,omitempty"`
		ReplyResumes bool   `json:"reply_resumes,omitempty"`
		Goal         string `json:"goal"`
		Description  string `json:"description"`
		FileRunner   string `json:"current_file_runner"`
		App          bool   `json:"app,omitempty"`
	}{item, def.IsReport(), reason, needsInput, def.Goal, def.Description, "builtin", def.App != nil})
}

func (a *aegissAPI) controlRun(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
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
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	control := db.RunControl{Actor: db.OwnerControlActor, Revision: int64(revision), Key: key, Action: req.Action, Reason: req.Reason}
	if !control.Valid() {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_control")
		return
	}
	item, err := a.store.ControlQueuedRun(r.Context(), project, id, control)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusAccepted, int(item.Revision), item)
}

func aegissEventCursor(r *http.Request, id int64) (int64, error) {
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		prefix, suffix, found := strings.Cut(raw, ":")
		if !found || prefix != strconv.FormatInt(id, 10) {
			return 0, errors.New("event cursor belongs to another run")
		}
		return strconv.ParseInt(suffix, 10, 64)
	}
	if raw := r.URL.Query().Get("after"); raw != "" {
		return strconv.ParseInt(raw, 10, 64)
	}
	return 0, nil
}

func (a *aegissAPI) runEvents(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "run")
	if !ok {
		return
	}
	run, err := a.store.GetProjectRun(r.Context(), project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	after, err := aegissEventCursor(r, id)
	if err != nil || after < 0 || after > run.LastSeq {
		aegissError(w, http.StatusBadRequest, "invalid_event_cursor")
		return
	}
	cookie, _ := r.Cookie(aegissSessionCookie)
	hash := sha256.Sum256([]byte(cookie.Value))
	w.Header().Set("Content-Type", "text/event-stream")
	response := http.NewResponseController(w)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		valid, err := a.store.SessionValid(r.Context(), hash[:])
		if err != nil || !valid {
			return
		}
		events, err := a.store.RunEvents(r.Context(), project, id, after, 100)
		if err != nil {
			return
		}
		_ = response.SetWriteDeadline(time.Now().Add(5 * time.Second))
		for _, event := range events {
			data, err := json.Marshal(struct {
				Version   int   `json:"v"`
				ProjectID int64 `json:"project_id,string"`
				RunID     int64 `json:"run_id,string"`
				db.RunEvent
			}{1, project, id, event})
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d:%d\nevent: %s\ndata: %s\n\n", id, event.Seq, event.Kind, data); err != nil {
				return
			}
			after = event.Seq
		}
		if err := response.Flush(); err != nil {
			return
		}
		if len(events) == 100 {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		case <-heartbeat.C:
			_ = response.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil || response.Flush() != nil {
				return
			}
		}
	}
}
