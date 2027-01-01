package runtimeapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
	dt "github.com/wingbywings/Aegiss/internal/domaintransfer"
	"github.com/wingbywings/Aegiss/internal/execution"
)

const transferLifetime = 24 * time.Hour
const transferPrefix = ".aegiss-transfer-"

// Only remove directories explicitly marked as ours. A fresh process cannot
// resume a previous process's jobs. Keep the same TTL across restarts so a
// second process sharing the data directory never sweeps an active job.
func expireTransferDirs(ctx context.Context, data string) {
	if data == "" {
		return
	}
	entries, err := os.ReadDir(data)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), transferPrefix) {
			continue
		}
		dir := filepath.Join(data, entry.Name())
		marker := filepath.Join(dir, ".owner")
		st, err := os.Lstat(marker)
		if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(entry.Name())) {
			continue
		}
		raw, err := os.ReadFile(marker)
		if err != nil || string(raw) != entry.Name() {
			continue
		}
		remove := func() {
			if ctx.Err() != nil {
				return
			}
			if same, e := os.Lstat(marker); e == nil && os.SameFile(same, st) {
				_ = os.RemoveAll(dir)
			}
		}
		if left := time.Until(st.ModTime().Add(transferLifetime)); left <= 0 {
			remove()
		} else {
			time.AfterFunc(left, remove)
		}
	}
}

type transferRegistry struct {
	mu   sync.Mutex
	jobs map[string]*transferJob
}
type transferStatus struct {
	ID              string         `json:"id"`
	State           string         `json:"state"`
	Project         int64          `json:"project,omitempty,string"`
	Size            int64          `json:"size"`
	Offset          int64          `json:"offset"`
	Name            string         `json:"name,omitempty"`
	Tasks           int            `json:"tasks"`
	TurboTasks      int            `json:"turbo_tasks"`
	RestrictedTasks int            `json:"restricted_tasks"`
	TurboTriggers   int            `json:"turbo_triggers"`
	Chats           int            `json:"chats"`
	Files           int            `json:"files"`
	Artifacts       int            `json:"artifacts"`
	Knowledge       int            `json:"knowledge"`
	Warnings        map[string]int `json:"warnings,omitempty"`
	Code            string         `json:"code,omitempty"`
}
type transferJob struct {
	mu       sync.Mutex
	owner    [32]byte
	dir      string
	view     transferStatus
	ctx      context.Context
	cancel   context.CancelFunc
	manifest *dt.Manifest
}

func transferOwner(r *http.Request) [32]byte {
	c, _ := r.Cookie(aegissSessionCookie)
	return sha256.Sum256([]byte(c.Value))
}
func (a *aegissAPI) transferRoutes(mux *http.ServeMux) {
	expireTransferDirs(a.appCtx, a.dataDir)
	for pattern, handler := range map[string]http.HandlerFunc{
		"GET /api/v1/projects/{project}/transfer-pins": a.transferPins,
		"PUT /api/v1/projects/{project}/transfer-pins": a.transferPins,
		"POST /api/v1/projects/{project}/exports":      a.startTransfer,
		"POST /api/v1/imports":                         a.startTransfer,
		"GET /api/v1/transfers":                        a.listTransfers,
		"GET /api/v1/transfers/{job}":                  a.transfer,
		"DELETE /api/v1/transfers/{job}":               a.transfer,
		"GET /api/v1/transfers/{job}/download":         a.transfer,
		"PUT /api/v1/imports/{job}/parts/{offset}":     a.transfer,
		"POST /api/v1/imports/{job}/preview":           a.transfer,
		"POST /api/v1/imports/{job}/commit":            a.transfer,
	} {
		mux.HandleFunc(pattern, a.auth(handler))
	}
}
func (a *aegissAPI) transferPins(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	var req struct {
		Pin  dt.Pin `json:"pin"`
		Keep bool   `json:"keep"`
	}
	var pin *dt.Pin
	if r.Method == "PUT" {
		if !aegissDecode(w, r, &req) {
			return
		}
		pin = &req.Pin
	}
	pins, err := a.store.TransferPins(r.Context(), id, pin, req.Keep)
	if err != nil {
		aegissError(w, 422, "invalid_transfer_pin")
		return
	}
	aegissJSON(w, 200, pins)
}
func (a *aegissAPI) transferSandbox() bool { sb := a.activeSandbox(); return sb != nil && sb.Enabled() }
func (a *aegissAPI) startTransfer(w http.ResponseWriter, r *http.Request) {
	status, err := a.store.SchemaStatus(r.Context())
	if err != nil || execution.VerifyWorkspace(a.dataDir, status.InstanceID) != nil {
		aegissError(w, 409, "workspace_mismatch")
		return
	}
	view := transferStatus{ID: rand.Text(), State: "uploading"}
	var secret string
	var recipient age.Recipient
	if r.PathValue("project") != "" {
		project, ok := aegissID(w, r, "project")
		if !ok {
			return
		}
		key, err := age.GenerateX25519Identity()
		if err != nil {
			aegissError(w, 500, "transfer_key_failed")
			return
		}
		recipient = key.Recipient()
		secret = key.String()
		view.Project = project
		view.State = "packing"
	} else {
		var req struct {
			Size int64 `json:"size"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		if req.Size < 1 || req.Size > dt.MaxBytes {
			aegissError(w, 413, "invalid_transfer_size")
			return
		}
		if dt.CheckSpace(a.dataDir, req.Size) != nil {
			aegissError(w, 507, "space")
			return
		}
		view.Size = req.Size
	}
	reg := &a.transfers
	reg.mu.Lock()
	if len(reg.jobs) >= 12 {
		reg.mu.Unlock()
		aegissError(w, 429, "transfer_limit")
		return
	}
	dir, err := os.MkdirTemp(a.dataDir, transferPrefix)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, ".owner"), []byte(filepath.Base(dir)), 0600)
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}
	if err != nil {
		reg.mu.Unlock()
		aegissError(w, 503, "transfer_storage")
		return
	}
	ctx, cancel := context.WithCancel(a.appCtx)
	j := &transferJob{owner: transferOwner(r), dir: dir, view: view, ctx: ctx, cancel: cancel}
	if reg.jobs == nil {
		reg.jobs = map[string]*transferJob{}
	}
	reg.jobs[view.ID] = j
	reg.mu.Unlock()
	timer := time.AfterFunc(transferLifetime, cancel)
	context.AfterFunc(ctx, func() { timer.Stop(); reg.discard(view.ID, j) })
	w.Header().Set("Cache-Control", "no-store")
	if recipient != nil {
		go a.packTransfer(j, view.Project, recipient)
	}
	aegissJSON(w, 202, struct {
		transferStatus
		Key string `json:"key,omitempty"`
	}{view, secret})
}
func (reg *transferRegistry) releaseSession(owner [32]byte) {
	reg.mu.Lock()
	discard := map[string]*transferJob{}
	for id, j := range reg.jobs {
		if j.owner == owner {
			discard[id] = j
		}
	}
	reg.mu.Unlock()
	for id, j := range discard {
		reg.discard(id, j)
	}
}
func (reg *transferRegistry) discard(id string, j *transferJob) {
	reg.mu.Lock()
	if reg.jobs[id] != j {
		reg.mu.Unlock()
		return
	}
	delete(reg.jobs, id)
	reg.mu.Unlock()
	j.cancel()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.view.State = "cancelled"
	j.manifest = nil
	_ = os.RemoveAll(j.dir)
}
func (j *transferJob) archive() string { return filepath.Join(j.dir, "package") }
func (j *transferJob) finish(m *dt.Manifest, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ctx.Err() != nil {
		_ = os.RemoveAll(j.dir)
		return
	}
	if err != nil {
		j.view.State = "failed"
		switch {
		case errors.Is(err, dt.ErrSpace):
			j.view.Code = "space"
		case errors.Is(err, dt.ErrBusy):
			j.view.Code = "active_work"
		case errors.Is(err, dt.ErrChanged):
			j.view.Code = "changed"
		case errors.Is(err, dt.ErrLimit):
			j.view.Code = "limit"
		case errors.Is(err, dt.ErrInvalid):
			j.view.Code = "invalid_package"
		default:
			j.view.Code = "transfer_failed"
		}
		_ = os.RemoveAll(j.dir)
		return
	}
	v := &j.view
	v.Name = m.Name
	v.Tasks = len(m.Rows["explorations"])
	for _, task := range m.Rows["explorations"] {
		if task["turbo_mode"] == true {
			v.TurboTasks++
		}
		if task["restricted_writes"] == true {
			v.RestrictedTasks++
		}
	}
	for _, trigger := range m.Rows["workbench_triggers"] {
		cfg, _ := trigger["config"].(dt.Row)
		if cfg["turbo_mode"] == true {
			v.TurboTriggers++
		}
	}
	v.Chats = len(m.Rows["conversations"])
	v.Files = len(m.Files)
	v.Artifacts = len(m.Rows["domain_artifacts"])
	v.Knowledge = len(m.Rows["knowledge_versions"])
	v.Warnings = m.Warnings
	if v.State == "packing" {
		st, e := os.Stat(j.archive())
		if e != nil {
			v.State = "failed"
			v.Code = "transfer_storage"
			return
		}
		v.Size = st.Size()
		v.State = "ready"
	} else {
		v.State = "preview"
		j.manifest = m
	}
}
func (a *aegissAPI) packTransfer(j *transferJob, id int64, recipient age.Recipient) {
	f, err := os.OpenFile(j.archive(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		j.finish(nil, err)
		return
	}
	var m *dt.Manifest
	busy := func(o dt.Owner) bool {
		return o.Scope == "conversation" && a.live.IsConversationRunning(o.ID) || o.Scope == "exploration" && a.live.IsMainAgentRunning(o.ID)
	}
	err = dt.Write(j.ctx, f, recipient, func(w *dt.Writer) (*dt.Manifest, error) {
		var e error
		m, e = a.store.ExportDomain(j.ctx, id, a.vault, w, a.dataDir, a.transferSandbox(), busy)
		return m, e
	})
	j.finish(m, errors.Join(err, f.Close()))
}
func (j *transferJob) preview(key age.Identity) {
	f, err := os.Open(j.archive())
	if err != nil {
		j.finish(nil, err)
		return
	}
	m, err := dt.Read(j.ctx, f, key, j.dir)
	f.Close()
	if err == nil {
		err = m.Stage(j.ctx, j.dir)
	}
	j.finish(m, err)
}
func (a *aegissAPI) listTransfers(w http.ResponseWriter, r *http.Request) {
	owner := transferOwner(r)
	reg := &a.transfers
	reg.mu.Lock()
	jobs := []*transferJob{}
	for _, j := range reg.jobs {
		if j.owner == owner {
			jobs = append(jobs, j)
		}
	}
	reg.mu.Unlock()
	views := []transferStatus{}
	for _, j := range jobs {
		j.mu.Lock()
		views = append(views, j.view)
		j.mu.Unlock()
	}
	aegissJSON(w, 200, views)
}
func (a *aegissAPI) transfer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("job")
	reg := &a.transfers
	reg.mu.Lock()
	j := reg.jobs[id]
	reg.mu.Unlock()
	if j == nil || j.owner != transferOwner(r) {
		aegissError(w, 404, "transfer_not_found")
		return
	}
	if r.Method == "DELETE" {
		reg.discard(id, j)
		w.WriteHeader(204)
		return
	}
	if r.Pattern == "GET /api/v1/transfers/{job}/download" {
		j.download(w, r, id)
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	v := &j.view
	if j.ctx.Err() != nil {
		aegissError(w, 410, "expired")
		return
	}
	switch r.Pattern {
	case "GET /api/v1/transfers/{job}":
		if v.State == "packing" {
			if st, err := os.Stat(j.archive()); err == nil {
				v.Offset = st.Size()
			}
		}
	case "PUT /api/v1/imports/{job}/parts/{offset}":
		off, err := strconv.ParseInt(r.PathValue("offset"), 10, 64)
		if err != nil || v.State != "uploading" || off != v.Offset {
			aegissError(w, 409, "transfer_offset")
			return
		}
		if r.ContentLength <= 0 || r.ContentLength > 16<<20 || r.ContentLength > v.Size-off {
			aegissError(w, 413, "invalid_part_size")
			return
		}
		f, err := os.OpenFile(j.archive(), os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			aegissError(w, 503, "transfer_storage")
			return
		}
		_, err = f.Seek(off, 0)
		if err == nil {
			_, err = io.CopyN(f, r.Body, r.ContentLength)
		}
		if errors.Join(err, f.Close()) != nil {
			aegissError(w, 503, "transfer_storage")
			return
		}
		v.Offset += r.ContentLength
	case "POST /api/v1/imports/{job}/preview":
		if v.State != "uploading" || v.Offset != v.Size {
			aegissError(w, 409, "incomplete_upload")
			return
		}
		var req struct {
			Key string `json:"key"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		key, err := age.ParseX25519Identity(req.Key)
		if err != nil {
			aegissError(w, 422, "invalid_transfer_key")
			return
		}
		v.State = "checking"
		go j.preview(key)
	case "POST /api/v1/imports/{job}/commit":
		if v.State == "imported" {
			aegissJSON(w, 200, v)
			return
		}
		if v.State != "preview" {
			aegissError(w, 409, "preview_required")
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		status, err := a.store.SchemaStatus(r.Context())
		if err != nil || execution.VerifyWorkspace(a.dataDir, status.InstanceID) != nil {
			aegissError(w, 409, "workspace_mismatch")
			return
		}
		p, err := a.store.ImportDomain(r.Context(), j.manifest, req.Name, j.dir, a.dataDir, a.transferSandbox())
		if err != nil {
			aegissError(w, 422, "domain_import_failed")
			return
		}
		v.State = "imported"
		v.Project = p
		j.manifest = nil
		_ = os.RemoveAll(j.dir)
	}
	aegissJSON(w, 200, v)
}

// The open descriptor stays valid on Unix even if cleanup removes the name.
// A slow range transfer must not block polling, logout, or other downloads.
func (j *transferJob) download(w http.ResponseWriter, r *http.Request, id string) {
	j.mu.Lock()
	if j.view.State != "ready" || j.ctx.Err() != nil {
		j.mu.Unlock()
		aegissError(w, 409, "transfer_not_ready")
		return
	}
	f, err := os.Open(j.archive())
	project := j.view.Project
	j.mu.Unlock()
	if err != nil {
		aegissError(w, 410, "expired")
		return
	}
	defer f.Close()
	name := fmt.Sprintf("domain-%d-%s.aegiss-domain", project, id[:8])
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", strconv.Quote(id))
	http.ServeContent(w, r, name, time.Time{}, f)
}
