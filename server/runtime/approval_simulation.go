package runtimeapi

import (
	"net/http"
	"strings"
	"unicode"

	"github.com/wingbywings/Aegiss/internal/intercept"
)

// The argument text travels as a string so a JSON round trip in the browser
// cannot silently discard duplicate fields or round integer identifiers.
func (a *aegissAPI) simulateJev(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var sample struct {
		Mode       string           `json:"mode"`
		ProjectID  int64            `json:"project_id"`
		Config     intercept.Config `json:"config"`
		Tool       string           `json:"tool"`
		Arguments  string           `json:"arguments_json"`
		Background string           `json:"background"`
	}
	sample.Config = intercept.DefaultConfig()
	if !aegissDecodeLimit(w, r, &sample, 2<<20) {
		return
	}
	cfg := sample.Config
	cfg.Judge.Enabled = true // Test a draft before enabling live reviews.
	cfg.Judge.Prompt = intercept.NormalizeJudgePrompt(cfg.Judge.Prompt)
	sample.Tool = strings.TrimSpace(sample.Tool)
	args := strings.TrimSpace(sample.Arguments)
	if !cfg.Judge.Jev || sample.ProjectID < 0 || sample.Tool == "" || len(sample.Tool) > 256 || strings.IndexFunc(sample.Tool, unicode.IsControl) >= 0 || !strings.HasPrefix(args, "{") || (sample.Mode != "preview" && sample.Mode != "run") {
		aegissError(w, 400, "invalid_jev_sample")
		return
	}
	if err := cfg.Validate(); err != nil {
		aegissError(w, 400, err.Error())
		return
	}
	if sample.ProjectID > 0 {
		if _, err := a.store.GetProject(r.Context(), sample.ProjectID); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	// Never accept a caller-supplied working directory. No server or session files.
	ctx := intercept.WithContextInfo(r.Context(), intercept.ContextInfo{ProjectID: sample.ProjectID})
	ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: sample.Background})
	reviewer := a.live.jevReviewer(cfg.Judge, sample.Mode == "preview")
	d, attempts, err := a.live.Coordinator().Simulate(ctx, cfg, sample.Tool, []byte(args), reviewer)
	if err != nil {
		aegissError(w, 400, "invalid_sample_or_redaction_unavailable")
		return
	}
	if ctx.Err() != nil {
		return
	}
	source := "rule"
	if !d.Matched {
		source = "skipped"
	} else if d.ModelFallback {
		source = "model"
	}
	aegissJSON(w, 200, map[string]any{
		"source": source, "action": d.Action, "reason": d.Reason, "model": d.ModelName, "revision": d.JevRevision, "request": d.JevRequest,
		"request_digest": d.RequestDigest, "policy_digest": d.PolicyDigest, "evidence_notes": d.EvidenceNotes,
		"verdict": d.JevVerdict, "attempts": attempts, "phase": d.Phase, "failure": d.Failure,
	})
}
