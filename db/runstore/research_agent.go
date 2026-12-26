package runstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// Expose references, never tool output or raw workspace targets. Only completed
// attempts on the current revision can supply a current observation.
type ResearchReceiptHint struct {
	ID         int64     `json:"receipt_id"`
	Attempt    int64     `json:"attempt_id"`
	Tool       string    `json:"tool"`
	At         time.Time `json:"collected_at"`
	Source     string    `json:"source_id,omitempty"`
	target     string
	request    string
	httpStatus *int
}

func (s *AegissStore) ResearchReceiptHints(ctx context.Context, project, task int64, scope ResearchScope, ids []int64) ([]ResearchReceiptHint, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT r.id,r.attempt_id,r.tool,r.finished_at,r.target,r.request_target,r.http_status FROM public.execution_receipts r
 JOIN public.explorations e ON e.id=r.exploration_id AND e.revision=r.revision
 JOIN public.exploration_attempts a ON a.id=r.attempt_id AND a.state='done'
 JOIN public.exploration_nodes n ON n.id=a.intent_id AND n.attempt_id=a.id AND n.state='done'
 WHERE e.project_id=$1 AND e.id=$2 AND r.state='ok' AND r.finished_at IS NOT NULL
 AND (r.tool<>'WebFetch' OR r.http_status BETWEEN 200 AND 299)
 AND (r.http_status IS NULL OR r.http_status BETWEEN 200 AND 299)
 AND ($3::bigint[] IS NULL OR r.id=ANY($3))
 ORDER BY (r.tool='WebFetch' OR r.tool IN ('kalshi_market','polymarket_market')) DESC,r.id DESC LIMIT CASE WHEN $3 IS NULL THEN 128 END`, project, task, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hints := []ResearchReceiptHint{}
	for rows.Next() {
		var h ResearchReceiptHint
		if err = rows.Scan(&h.ID, &h.Attempt, &h.Tool, &h.At, &h.target, &h.request, &h.httpStatus); err != nil {
			return nil, err
		}
		h.Source = matchResearchSourceForReceipt(scope.Sources, h.Tool, h.target, h.request, h.httpStatus)
		hints = append(hints, h)
	}
	return hints, rows.Err()
}

func cleanWorkspaceRelPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	p = strings.TrimPrefix(p, "/workspace/")
	p = strings.TrimPrefix(p, "./")
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) || strings.Contains(p, `\`) {
		return "", errors.New("must be a safe relative path inside the task workspace")
	}
	cleaned := filepath.ToSlash(filepath.Clean(p))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", errors.New("path traversal is not allowed")
	}
	return cleaned, nil
}

func readWorkspaceResearchFile(ctx context.Context, taskID int64, relPath string, maxBytes int) ([]byte, string, error) {
	clean, err := cleanWorkspaceRelPath(relPath)
	if err != nil {
		return nil, "", err
	}
	parent, _ := ctx.Value(reportDirectoryKey{}).(string)
	if parent == "" {
		return nil, "", errors.New("task workspace is unavailable in this context")
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, "", errors.New("task workspace unavailable")
	}
	defer root.Close()
	data, err := toolreceipt.ReadRoot(root, strconv.FormatInt(taskID, 10)+"/"+clean)
	if err != nil {
		return nil, "", fmt.Errorf("file %q not found or unreadable in task workspace", clean)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("file %q is empty", clean)
	}
	if len(data) > maxBytes {
		return nil, "", fmt.Errorf("file %q exceeds %d bytes limit", clean, maxBytes)
	}
	return data, clean, nil
}

func collectRecordReceiptIDs(records []map[string]any) []int64 {
	var ids []int64
	for _, rec := range records {
		if rec == nil {
			continue
		}
		ev, ok := rec["evidence"].(map[string]any)
		if !ok {
			continue
		}
		rawIDs, ok := ev["receipt_ids"].([]any)
		if !ok {
			continue
		}
		for _, v := range rawIDs {
			switch n := v.(type) {
			case float64:
				if n > 0 && n == float64(int64(n)) {
					ids = append(ids, int64(n))
				}
			case json.Number:
				if id, err := n.Int64(); err == nil && id > 0 {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

// resolveResearchArtifacts loads optional report_file and records_file from the task workspace.
func resolveResearchArtifacts(ctx context.Context, taskID int64, snap *ResearchSnapshot, fallbackReport string) (string, []ResearchIssue) {
	var issues []ResearchIssue
	add := func(path, code, msg string) {
		issues = append(issues, ResearchIssue{Path: path, Code: code, Message: msg})
	}
	if strings.TrimSpace(snap.RecordsFile) != "" {
		raw, clean, err := readWorkspaceResearchFile(ctx, taskID, snap.RecordsFile, maxResearchJSON)
		if err != nil {
			add("records_file", "invalid_records_file", err.Error())
		} else {
			var parsed []map[string]any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				add("records_file", "invalid_records_file", "records_file must contain a JSON array of objects")
			} else {
				snap.RecordsFile = clean
				snap.Records = parsed
			}
		}
	}
	resolvedReport := strings.TrimSpace(snap.ReportMarkdown)
	if strings.TrimSpace(snap.ReportFile) != "" {
		raw, clean, err := readWorkspaceResearchFile(ctx, taskID, snap.ReportFile, maxResearchReport)
		if err != nil {
			add("report_file", "invalid_report_file", err.Error())
		} else {
			snap.ReportFile = clean
			resolvedReport = string(raw)
		}
	}
	if resolvedReport == "" && strings.TrimSpace(fallbackReport) != "" {
		resolvedReport = fallbackReport
	}
	return resolvedReport, issues
}

func mergeResearchDraft(prev, next *ResearchSnapshot) {
	if strings.TrimSpace(next.Headline) == "" {
		next.Headline = prev.Headline
	}
	if len(next.Highlights) == 0 {
		next.Highlights = prev.Highlights
	}
	if strings.TrimSpace(next.ReportMarkdown) == "" && strings.TrimSpace(next.ReportFile) == "" {
		next.ReportMarkdown = prev.ReportMarkdown
		next.ReportFile = prev.ReportFile
	}
	if next.Records == nil && strings.TrimSpace(next.RecordsFile) == "" {
		next.Records = prev.Records
		next.RecordsFile = prev.RecordsFile
	}
	if next.Checks == nil {
		next.Checks = prev.Checks
	}
	if len(next.Evidence.ReceiptIDs) == 0 {
		next.Evidence.ReceiptIDs = prev.Evidence.ReceiptIDs
	}
	if len(next.Evidence.FactIDs) == 0 {
		next.Evidence.FactIDs = prev.Evidence.FactIDs
	}
	if next.Evidence.ArtifactID == 0 {
		next.Evidence.ArtifactID = prev.Evidence.ArtifactID
	}
	if next.Evidence.AttemptID == 0 {
		next.Evidence.AttemptID = prev.Evidence.AttemptID
	}
	if strings.TrimSpace(next.NextPeriodNotes) == "" {
		next.NextPeriodNotes = prev.NextPeriodNotes
	}
	if next.CollectedAt == "" {
		next.CollectedAt = prev.CollectedAt
	}
}

// A repair merges supplied fields onto the latest draft of the same period and revision.
func (s *AegissStore) prepareAgentResearch(ctx context.Context, period *ResearchPeriod, exp *Exploration, snap *ResearchSnapshot, repair int64) (string, []ResearchIssue, error) {
	var frozen FrozenResearchInput
	if err := json.Unmarshal(period.FrozenInput, &frozen); err != nil {
		return "", nil, err
	}
	var fallbackReport string
	if repair != 0 {
		v, err := s.LatestResearchVersion(ctx, period.ProjectID, period.ID)
		if err != nil || v.ID != repair || v.Revision != exp.Revision || v.Status != "draft" || v.ExplorationID == nil || *v.ExplorationID != exp.ID || v.WithdrawnAt != nil {
			return "", nil, ErrResearchConflict
		}
		var prev ResearchSnapshot
		if json.Unmarshal(v.Data, &prev) != nil {
			return "", nil, ErrResearch
		}
		mergeResearchDraft(&prev, snap)
		fallbackReport = v.Report
	}
	resolvedReport, fileIssues := resolveResearchArtifacts(ctx, exp.ID, snap, fallbackReport)
	ids := make([]int64, 0, len(snap.Evidence.ReceiptIDs)+len(snap.Checks))
	ids = append(ids, snap.Evidence.ReceiptIDs...)
	ids = append(ids, collectRecordReceiptIDs(snap.Records)...)
	for _, c := range snap.Checks {
		if c.ReceiptID > 0 {
			ids = append(ids, c.ReceiptID)
		}
	}
	receipts := map[int64]ResearchReceiptHint{}
	if len(ids) > 0 {
		hints, err := s.ResearchReceiptHints(ctx, period.ProjectID, exp.ID, frozen.Scope, ids)
		if err != nil {
			return resolvedReport, nil, err
		}
		for _, h := range hints {
			receipts[h.ID] = h
		}
	}
	issues := append(fileIssues, completeResearchSnapshot(snap, frozen.Scope, receipts, true)...)
	return resolvedReport, issues, nil
}

func completeResearchSnapshot(snap *ResearchSnapshot, scope ResearchScope, receipts map[int64]ResearchReceiptHint, requireEvidence bool) []ResearchIssue {
	var issues []ResearchIssue
	add := func(path, code, msg string) {
		issues = append(issues, ResearchIssue{Path: path, Code: code, Message: msg})
	}
	if snap.SchemaVersion == 0 {
		snap.SchemaVersion = ResearchSchemaVersion
	}
	if snap.Template == "" {
		snap.Template = ResearchTemplateGeneral
	}
	sources := map[string]ResearchSourceRef{}
	for _, src := range scope.Sources {
		sources[src.ID] = src
	}
	checked := map[string]bool{}
	var latest time.Time
	for i, c := range snap.Checks {
		if c.Status != "ok" && c.ReceiptID == 0 {
			continue
		}
		h, ok := receipts[c.ReceiptID]
		src, hasSrc := sources[c.SourceID]
		mismatch := false
		if ok && hasSrc {
			if src.NeedsCheck() {
				mismatch = !researchReceiptMatchesSource(src, h.Tool, h.target, h.request, h.httpStatus)
			} else if src.URL != "" && h.Tool == "WebFetch" {
				mismatch = !researchReceiptMatchesURL(src.URL, h.target, h.request)
			}
		}
		if !ok || mismatch {
			add(fmt.Sprintf("checks[%d].receipt_id", i), "invalid_receipt", "Use a successful current receipt matching this source")
			continue
		}
		if h.At.After(latest) {
			latest = h.At
		}
		if c.Status == "ok" {
			checked[c.SourceID] = true
		}
	}
	validEvidenceCount := 0
	for _, id := range snap.Evidence.ReceiptIDs {
		h, ok := receipts[id]
		if !ok || (snap.Evidence.AttemptID != 0 && snap.Evidence.AttemptID != h.Attempt) {
			add("evidence.receipt_ids", "invalid_receipt", "Choose receipt IDs from completed workers in this revision")
			continue
		}
		validEvidenceCount++
		if h.At.After(latest) {
			latest = h.At
		}
		if h.Source != "" && !checked[h.Source] {
			snap.Checks = append(snap.Checks, ResearchCheck{SourceID: h.Source, Status: "ok", CheckedAt: h.At.UTC().Format(time.RFC3339Nano), ReceiptID: id})
			checked[h.Source] = true
		}
	}
	for _, id := range collectRecordReceiptIDs(snap.Records) {
		h, ok := receipts[id]
		if !ok {
			add("records.evidence.receipt_ids", "invalid_receipt", "Record receipt IDs must come from completed workers in this revision")
			continue
		}
		validEvidenceCount++
		if h.At.After(latest) {
			latest = h.At
		}
		if h.Source != "" && !checked[h.Source] {
			snap.Checks = append(snap.Checks, ResearchCheck{SourceID: h.Source, Status: "ok", CheckedAt: h.At.UTC().Format(time.RFC3339Nano), ReceiptID: id})
			checked[h.Source] = true
		}
	}
	if snap.CollectedAt == "" && !latest.IsZero() {
		snap.CollectedAt = latest.UTC().Format(time.RFC3339Nano)
	}
	if requireEvidence && validEvidenceCount == 0 && len(checked) == 0 {
		add("evidence.receipt_ids", "missing_receipt", "Cite at least one successful current-revision worker receipt in evidence.receipt_ids or checks")
	}
	for _, src := range scope.Sources {
		if src.NeedsCheck() && !checked[src.ID] {
			add("checks", "required_source", "Provide a successful check and matching receipt for "+src.ID)
		}
	}
	return issues
}
