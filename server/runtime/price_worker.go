package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/harness"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	pw "github.com/wingbywings/Aegiss/internal/priceworker"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func priceEnabled(backend string) bool {
	if backend == pw.Native {
		return true
	}
	path := os.Getenv("AEGISS_CLAUDE_CODE_BIN")
	info, err := os.Stat(path)
	return backend == pw.Claude && filepath.IsAbs(path) && err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func (a *aegissAPI) priceComparisons(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	g := a.store.ExplorationGraph(id)
	if r.Method == http.MethodGet {
		if exp, err := a.store.GetExploration(r.Context(), id); err != nil {
			aegissStoreError(w, err)
			return
		} else if exp == nil {
			aegissError(w, 404, "not_found")
			return
		}
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		items, err := g.PriceRuns(r.Context(), before)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissJSON(w, 200, map[string]any{"items": items, "claude_enabled": priceEnabled(pw.Claude)})
		return
	}
	var body struct {
		Revision int64 `json:"revision"`
		pw.Job
	}
	if !aegissDecodeLimit(w, r, &body, 8192) {
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if body.Revision < 1 || key == "" || len(key) > 128 || body.Validate() != nil {
		aegissError(w, 422, "invalid_price_comparison")
		return
	}
	if !priceEnabled(body.Backend) {
		aegissError(w, 409, "worker_unavailable")
		return
	}
	if !priceInputAllowed(r.Context(), a.live.engine.Load(), id, body.Job) {
		aegissError(w, 409, "price_dispatch_blocked")
		return
	}
	raw, _ := json.Marshal(body.Job)
	node, err := g.QueuePriceIntent(r.Context(), body.Revision, toolreceipt.Hash([]byte(key)), raw)
	if errors.Is(err, db.ErrOperatorDispatch) {
		aegissError(w, 409, "price_dispatch_blocked")
		return
	}
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.live.mu.Lock()
	rt := a.live.runtimes[id]
	a.live.mu.Unlock()
	if rt != nil {
		a.live.wakeWorkers(rt)
	}
	aegissJSON(w, 202, map[string]any{"intent_id": node, "backend": body.Backend, "revision": body.Revision})
}

func priceInputAllowed(ctx context.Context, eng *execution.Engine, id int64, job pw.Job) bool {
	return operatorTextAllowed(ctx, eng, id, job.Prompt())
}

func operatorTextAllowed(ctx context.Context, eng *execution.Engine, id int64, prompt string) bool {
	if eng.ProjectRedactor == nil {
		return true
	}
	exp, err := eng.Store.GetExploration(ctx, id)
	if err != nil || exp == nil {
		return false
	}
	redact, err := eng.ProjectRedactor(ctx, exp.ProjectID)
	if err != nil || redact == nil {
		return false
	}
	return redact(prompt) == prompt
}

type priceExecutor struct {
	model *execution.PlanningModel
	le    *LiveEngine
	limit time.Duration
}

func (w *priceExecutor) authorize(ctx context.Context, exp *db.Exploration, job pw.Job, file string) error {
	if !priceEnabled(job.Backend) || w.le.coordinator == nil || w.le.coordinator.InitErr != nil {
		return db.ErrOperatorDispatch
	}
	allowed, err := w.le.store.EffectiveSessionTools(ctx, exp.ProjectID, "worker")
	if err != nil || !allowed.Allows("Write") || !allowed.Allows("record_fact") {
		return db.ErrOperatorDispatch
	}
	cfg, err := w.le.coordinator.Config(ctx)
	if err != nil || cfg.Judge.Enabled {
		return db.ErrOperatorDispatch
	}
	report, _ := job.Report()
	checks := map[string]any{
		"price_comparison": job,
		"Write":            map[string]string{"file_path": file, "content": string(report)},
		"record_fact":      map[string]string{"delivery": file, "evidence": string(report)},
	}
	if job.Backend == pw.Claude {
		if !allowed.Allows("Bash") {
			return db.ErrOperatorDispatch
		}
		checks["Bash"] = map[string]string{"command": os.Getenv("AEGISS_CLAUDE_CODE_BIN") + " -p --bare --restricted"}
	}
	for name, input := range checks {
		raw, _ := json.Marshal(input)
		if decision := w.le.coordinator.Evaluate(ctx, name, raw); decision.Matched && decision.Action != "allow" {
			return db.ErrOperatorDispatch
		}
	}
	return nil
}

func (w *priceExecutor) Execute(parent context.Context, exp *db.Exploration, n *db.ExplorationNode, owner string, emit func(db.Activity)) (summary string, facts int, reason harness.TerminalReason, runErr error) {
	start := time.Now()
	duration := pw.Timeout
	if w.limit > 0 {
		duration = min(duration, w.limit)
	}
	if exp.DeadlineUnix > 0 {
		duration = min(duration, time.Until(time.Unix(exp.DeadlineUnix, 0)))
	}
	ctx, cancel := context.WithTimeout(db.WithExecution(parent, n.Revision, n.AttemptID), duration)
	defer cancel()
	var spec struct {
		Job pw.Job `json:"comparison"`
	}
	if n.Origin != db.PriceIntentOrigin || n.Owner != owner || n.Revision != exp.Revision || n.ExplorationID != exp.ID || json.Unmarshal(n.Payload, &spec) != nil || spec.Job.Validate() != nil {
		return "", 0, "", db.ErrOperatorDispatch
	}
	job := spec.Job
	file := fmt.Sprintf("prices-%d-a%d.md", n.ID, n.AttemptID)
	eng := w.le.engine.Load()
	g := w.le.store.ExplorationGraph(exp.ID)
	if err := w.authorize(ctx, exp, job, file); err != nil {
		return "", 0, "", err
	}
	model := w.model
	if model == nil || model.Provider == nil {
		return "", 0, "", errors.New("comparison needs a Worker model")
	}
	if !priceInputAllowed(ctx, eng, exp.ID, job) {
		return "", 0, "", db.ErrOperatorDispatch
	}
	if err := g.CheckOperatorClaim(ctx, n, true); err != nil {
		return "", 0, "", err
	}
	result := pw.Result{Backend: job.Backend, Attempt: n.AttemptID, Model: model.Name}
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && runErr != nil {
			reason = harness.ReasonTimeout
		}
		result.Elapsed = time.Since(start).Milliseconds()
		u := result.Usage
		result.Cost = model.Price.UsageCost(int64(u.InputTokens)+int64(u.CacheReadTokens)+int64(u.CacheWriteTokens), int64(u.OutputTokens))
		raw, _ := json.Marshal(result)
		emit(db.Activity{Kind: "price_run", Worker: "system", NodeID: &n.ID, AttemptID: n.AttemptID, Summary: job.Backend + " comparison", Detail: string(raw), IsError: runErr != nil})
		if result.Calls > 0 {
			emit(db.Activity{Kind: "usage", Worker: owner, NodeID: &n.ID, AttemptID: n.AttemptID, InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens, CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens})
		}
	}()
	text, err := pw.Run(ctx, job, os.Getenv("AEGISS_CLAUDE_CODE_BIN"), model.Provider, &result)
	if err != nil {
		return "", 0, "", err
	}
	result.Claimed = true
	report, err := job.Verify(text)
	if err != nil {
		return "", 0, "", err
	}
	if err = w.authorize(ctx, exp, job, file); err != nil {
		return "", 0, "", err
	}
	if err = g.CheckOperatorClaim(ctx, n, false); err != nil {
		return "", 0, "", err
	}
	ctx = execution.WithTaskReports(ctx, eng.DataDir, eng.Sandbox)
	receipt, observed, err := publishOperatorFile(ctx, eng, g, exp.ID, n.ID, file, report)
	result.Receipt = receipt
	if err != nil {
		return "", 0, "", err
	}
	result.Delivery = file
	fact, err := g.RecordVerifiedDelivery(ctx, n.ID, owner, file, string(report), observed.Digest, receipt)
	if err != nil {
		return "", 0, "", err
	}
	result.Verified = true
	result.Fact = fact
	return fmt.Sprintf("Locally checked %d price differences, %s, fact #%d", len(job.Rows), file, fact), 1, harness.ReasonCompleted, nil
}

func publishOperatorFile(ctx context.Context, eng *execution.Engine, g *db.ExplorationStore, task, intent int64, file string, report []byte) (int64, toolreceipt.Result, error) {
	dir := taskWorkspaceRoot(eng.DataDir, eng.Sandbox, task)
	receipt, err := g.BeginReceipt(ctx, intent, "Write")
	if err != nil {
		return receipt, toolreceipt.Result{}, err
	}

	observed, err := writeOperatorFile(ctx, dir, file, report)
	state := "ok"
	if err != nil {
		state = "failed"
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if e := g.FinishReceipt(finish, receipt, state, observed); e != nil {
		return receipt, observed, e
	}
	return receipt, observed, err
}

// Only the host can publish a report. The name contains both intent and
// attempt IDs. Never overwrite another attempt, follow a symlink or import an
// executor-supplied path. Observe the bytes after close, before issuing proof.
func writeOperatorFile(ctx context.Context, dir, name string, data []byte) (toolreceipt.Result, error) {
	r := toolreceipt.Result{Target: name}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return r, err
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return r, err
	}
	defer parent.Close()
	st, err := parent.Lstat(filepath.Base(dir))
	if err != nil || !st.IsDir() {
		return r, errors.New("invalid task directory")
	}
	root, err := parent.OpenRoot(filepath.Base(dir))
	if err != nil {
		return r, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return r, err
	}
	_, err = f.Write(data)
	closed := f.Close()
	if err != nil || closed != nil {
		return r, errors.New("could not write operator report")
	}
	actual, err := toolreceipt.ReadRoot(root, name)
	if err != nil || !bytes.Equal(actual, data) {
		return r, errors.New("operator report changed during delivery")
	}
	r.Data(actual)
	return r, ctx.Err()
}
