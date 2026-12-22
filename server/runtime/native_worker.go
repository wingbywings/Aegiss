package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/harness"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	na "github.com/wingbywings/Aegiss/internal/nativeagent"
	pw "github.com/wingbywings/Aegiss/internal/priceworker"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

type nativeJob struct {
	Backend     string   `json:"backend"`
	Mode        string   `json:"mode"`
	Instruction string   `json:"instruction,omitempty"`
	Material    string   `json:"material,omitempty"`
	Currency    string   `json:"currency,omitempty"`
	Rows        []pw.Row `json:"rows,omitempty"`
}

func (j nativeJob) comparison() pw.Job {
	return pw.Job{Backend: pw.Native, Currency: j.Currency, Rows: j.Rows}
}
func (j nativeJob) valid() bool {
	switch j.Backend {
	case na.Claude, na.Codex, na.Grok:
	default:
		return false
	}
	switch j.Mode {
	case "price":
		return j.Instruction == "" && j.Material == "" && j.comparison().Validate() == nil
	case "draft":
		return j.Currency == "" && j.Rows == nil && strings.TrimSpace(j.Instruction) != "" && len(j.Instruction) <= 4096 && len(j.Material) <= 32768 && !strings.ContainsRune(j.Instruction+j.Material, 0)
	}
	return false
}
func (j nativeJob) prompt() string {
	if j.Mode == "price" {
		return pw.System + "\n" + j.comparison().Prompt()
	}
	return j.Instruction
}

func (a *aegissAPI) nativeJobs(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	exp, err := a.store.GetExploration(ctx, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if exp == nil {
		aegissError(w, 404, "not_found")
		return
	}
	g := a.store.ExplorationGraph(id)
	if r.Method == http.MethodGet {
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		items, err := g.NativeRuns(ctx, before)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		response := map[string]any{"items": items}
		if r.URL.Query().Get("status") == "1" {
			agents := []na.Agent{}
			for _, backend := range []string{na.Claude, na.Codex, na.Grok} {
				agents = append(agents, na.Config(backend).Inspect(ctx))
			}
			response["agents"] = agents
		}
		w.Header().Set("Cache-Control", "no-store")
		aegissJSON(w, 200, response)
		return
	}
	var body struct {
		Revision int64 `json:"revision"`
		Confirm  bool  `json:"confirm_external"`
		nativeJob
	}
	if !aegissDecodeLimit(w, r, &body, 96<<10) {
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	j := body.nativeJob
	if !body.Confirm || body.Revision < 1 || key == "" || len(key) > 128 || !j.valid() {
		aegissError(w, 422, "invalid_native_job")
		return
	}
	if body.Revision != exp.Revision {
		aegissError(w, 409, "native_dispatch_blocked")
		return
	}
	if !operatorTextAllowed(ctx, a.live.engine.Load(), id, j.prompt()+"\n"+j.Material) {
		aegissError(w, 409, "native_dispatch_blocked")
		return
	}
	agent := na.Config(j.Backend).Inspect(ctx)
	if !agent.Available() {
		aegissError(w, 409, "native_"+agent.Status)
		return
	}
	raw, _ := json.Marshal(j)
	node, err := g.QueueNativeIntent(ctx, body.Revision, toolreceipt.Hash([]byte(key)), raw)
	if errors.Is(err, db.ErrOperatorDispatch) {
		aegissError(w, 409, "native_dispatch_blocked")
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
	aegissJSON(w, 202, map[string]any{"intent_id": node, "backend": j.Backend, "revision": body.Revision})
}

type nativeExecutor struct {
	le    *LiveEngine
	limit time.Duration
}

type nativeResult struct {
	Backend  string   `json:"backend"`
	Mode     string   `json:"mode"`
	Attempt  int64    `json:"attempt_id"`
	Elapsed  int64    `json:"elapsed_ms"`
	Launched bool     `json:"launched"`
	Stats    na.Stats `json:"usage"`
	Verified bool     `json:"verified"`
	Receipt  int64    `json:"receipt_id,omitempty"`
	Delivery string   `json:"delivery,omitempty"`
	Fact     int64    `json:"fact_id,omitempty"`
}

func (w *nativeExecutor) authorize(ctx context.Context, exp *db.Exploration, j nativeJob, agent na.Agent, file, content string) error {
	c := w.le.coordinator
	if c == nil || c.InitErr != nil {
		return db.ErrOperatorDispatch
	}
	cfg, err := c.Config(ctx)
	if err != nil || cfg.Judge.Enabled {
		return db.ErrOperatorDispatch
	}
	allowed, err := w.le.store.EffectiveSessionTools(ctx, exp.ProjectID, "worker")
	if err != nil {
		return db.ErrOperatorDispatch
	}
	checks := map[string]any{
		"native_agent": j,
		"Bash":         map[string]string{"command": agent.CommandLabel(j.Mode == "draft")},
		"Write":        map[string]string{"file_path": file, "content": content},
	}
	if j.Mode == "price" {
		checks["record_fact"] = map[string]string{"delivery": file, "evidence": content}
		checks["price_comparison"] = j
	} else {
		checks["Read"] = map[string]string{"file_path": "input.txt"}
		if j.Backend != na.Grok {
			write, _ := json.Marshal(map[string]string{"file_path": "deliverable.md", "content": content})
			if d := c.Evaluate(ctx, "Write", write); d.Matched && d.Action != "allow" {
				return db.ErrOperatorDispatch
			}
			checks["Edit"] = map[string]string{"file_path": "deliverable.md", "new_string": content}
		}
	}
	for name, input := range checks {
		if name != "native_agent" && name != "price_comparison" && !allowed.Allows(name) {
			return db.ErrOperatorDispatch
		}
		raw, _ := json.Marshal(input)
		if d := c.Evaluate(ctx, name, raw); d.Matched && d.Action != "allow" {
			return db.ErrOperatorDispatch
		}
	}
	return nil
}

func (w *nativeExecutor) Execute(parent context.Context, exp *db.Exploration, n *db.ExplorationNode, owner string, emit func(db.Activity)) (summary string, facts int, reason harness.TerminalReason, runErr error) {
	var spec struct {
		Job        nativeJob `json:"native_job"`
		Authorized int64     `json:"authorized_attempt"`
	}
	if n.Origin != db.NativeIntentOrigin || n.Owner != owner || n.ExplorationID != exp.ID || n.Revision != exp.Revision || json.Unmarshal(n.Payload, &spec) != nil || !spec.Job.valid() {
		return "", 0, "", db.ErrOperatorDispatch
	}
	if spec.Authorized != 0 {
		return "", 0, "", errors.New("external authorization already used; check the previous attempt before submitting again")
	}
	j := spec.Job
	start := time.Now()
	draft := j.Mode == "draft"
	file := fmt.Sprintf("native-%d-a%d.txt", n.ID, n.AttemptID)
	duration := 5 * time.Minute
	var report []byte
	if !draft {
		file = fmt.Sprintf("prices-%d-a%d.md", n.ID, n.AttemptID)
		duration = 2 * time.Minute
		report, _ = j.comparison().Report()
	}
	if w.limit > 0 {
		duration = min(duration, w.limit)
	}
	if exp.DeadlineUnix > 0 {
		duration = min(duration, time.Until(time.Unix(exp.DeadlineUnix, 0)))
	}
	ctx, cancel := context.WithTimeout(db.WithExecution(parent, n.Revision, n.AttemptID), duration)
	defer cancel()
	result := nativeResult{Backend: j.Backend, Mode: j.Mode, Attempt: n.AttemptID}
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && runErr != nil {
			reason = harness.ReasonTimeout
		}
		result.Elapsed = time.Since(start).Milliseconds()
		raw, _ := json.Marshal(result)
		emit(db.Activity{Kind: "native_run", Worker: "system", NodeID: &n.ID, AttemptID: n.AttemptID, Summary: j.Backend + " " + j.Mode, Detail: string(raw), IsError: runErr != nil})
	}()
	agent := na.Config(j.Backend)
	eng := w.le.engine.Load()
	g := w.le.store.ExplorationGraph(exp.ID)
	if !operatorTextAllowed(ctx, eng, exp.ID, j.prompt()+"\n"+j.Material) {
		return "", 0, "", db.ErrOperatorDispatch
	}
	if err := w.authorize(ctx, exp, j, agent, file, string(report)); err != nil {
		return "", 0, "", err
	}
	if err := agent.Check(ctx); err != nil {
		return "", 0, "", err
	}
	if err := g.CheckOperatorClaim(ctx, n, true); err != nil {
		return "", 0, "", err
	}
	result.Launched = true
	text, stats, err := agent.Run(ctx, j.prompt(), j.Material, draft)
	result.Stats = stats
	if err != nil {
		return "", 0, "", err
	}
	if draft {
		report = []byte(text)
	} else if report, err = j.comparison().Verify(text); err != nil {
		return "", 0, "", err
	}
	if !operatorTextAllowed(ctx, eng, exp.ID, string(report)) {
		return "", 0, "", db.ErrOperatorDispatch
	}
	if err = w.authorize(ctx, exp, j, agent, file, string(report)); err != nil {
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
	// A successful Write receipt proves the bytes alone. Drafts never confer
	// observed facts or count as verified claims from the external agent.
	if draft {
		return "External draft pending human review: " + file, 0, harness.ReasonCompleted, nil
	}
	fact, err := g.RecordVerifiedDelivery(ctx, n.ID, owner, file, string(report), observed.Digest, receipt)
	if err != nil {
		return "", 0, "", err
	}
	result.Fact = fact
	result.Verified = true
	return fmt.Sprintf("Locally checked %d price differences, %s, fact #%d", len(j.Rows), file, fact), 1, harness.ReasonCompleted, nil
}
