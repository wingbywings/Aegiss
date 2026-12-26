package runstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ResearchTemplateGeneral       = "general_v1"
	ResearchSchemaVersion         = 1
	ResearchSourceKindWebpage     = "webpage"
	ResearchSourceKindTool        = "tool"
	ResearchSourceKindReference   = "reference"
	ResearchContinuityCarryover   = "carryover"
	ResearchContinuityIndependent = "independent"
	ResearchAdvanceAuto           = "auto"
	ResearchAdvanceManual         = "manual"
	MaxResearchTitle              = 160
	MaxResearchObjective          = 2000
	MaxResearchDeliverable        = 4000
	MaxResearchInstructions       = 8000
	MaxResearchHeadline           = 500
	MaxResearchHighlights         = 20
	MaxResearchHighlightLen       = 500
	MaxResearchRecords            = 500
	MaxResearchNextNotes          = 4000
	MaxResearchItemName           = 160
	MaxResearchSources            = 128
	MaxResearchSourceURL          = 512
	maxResearchJSON               = 1 << 20
	maxResearchReport             = 1 << 20
	maxResearchSources            = MaxResearchSources
	maxResearchChecks             = 256
	maxResearchText               = MaxResearchSourceURL
	researchIDPattern             = `^[A-Za-z][A-Za-z0-9._-]{0,63}$`
	researchRecordKeyPattern      = `^[A-Za-z_][A-Za-z0-9._-]{0,63}$`
)

var (
	ErrResearch          = errors.New("invalid research request")
	ErrResearchConflict  = errors.New("research baseline conflict")
	ErrResearchWithdrawn = errors.New("research source withdrawn")
	researchID           = regexp.MustCompile(researchIDPattern)
	researchRecordKeyRe  = regexp.MustCompile(researchRecordKeyPattern)
)

// ResearchScope defines the reusable contract for a universal continuous research series.
// It imposes no domain-specific product/metric grid; optional RecordKey enables keyed JSON diffing.
type ResearchScope struct {
	Objective       string              `json:"objective"`
	DeliverableSpec string              `json:"deliverable_spec,omitempty"`
	Methodology     string              `json:"methodology,omitempty"`
	RecordKey       string              `json:"record_key,omitempty"`
	ContinuityMode  string              `json:"continuity_mode,omitempty"`
	AdvancementMode string              `json:"advancement_mode,omitempty"`
	TurboMode       bool                `json:"turbo_mode,omitempty"`
	Sources         []ResearchSourceRef `json:"sources,omitempty"`
}

func (s ResearchScope) EffectiveContinuity() string {
	if strings.TrimSpace(s.ContinuityMode) == ResearchContinuityIndependent {
		return ResearchContinuityIndependent
	}
	return ResearchContinuityCarryover
}

func (s ResearchScope) EffectiveAdvancement() string {
	if strings.TrimSpace(s.AdvancementMode) == ResearchAdvanceManual {
		return ResearchAdvanceManual
	}
	return ResearchAdvanceAuto
}

type ResearchSourceRef struct {
	ID           string `json:"id"`
	URL          string `json:"url,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Tool         string `json:"tool,omitempty"`
	Label        string `json:"label,omitempty"`
	Required     bool   `json:"required"`
	Waived       bool   `json:"waived,omitempty"`
	WaivedReason string `json:"waived_reason,omitempty"`
	WaivedBy     string `json:"waived_by,omitempty"`
	WaivedAt     string `json:"waived_at,omitempty"`
}

func (s ResearchSourceRef) EffectiveKind() string {
	switch strings.TrimSpace(s.Kind) {
	case ResearchSourceKindWebpage, ResearchSourceKindTool, ResearchSourceKindReference:
		return strings.TrimSpace(s.Kind)
	}
	if strings.TrimSpace(s.Tool) != "" {
		return ResearchSourceKindTool
	}
	if strings.TrimSpace(s.URL) != "" {
		return ResearchSourceKindWebpage
	}
	return ResearchSourceKindReference
}

func (s ResearchSourceRef) NeedsCheck() bool {
	return s.Required && !s.Waived && s.EffectiveKind() != ResearchSourceKindReference
}

// ResearchSnapshot stores the universal submission for one continuous research period.
type ResearchSnapshot struct {
	SchemaVersion   int              `json:"schema_version"`
	Template        string           `json:"template"`
	SeriesID        int64            `json:"series_id,omitempty"`
	PeriodNo        int              `json:"period_no,omitempty"`
	CollectedAt     string           `json:"collected_at"`
	Headline        string           `json:"headline"`
	Highlights      []string         `json:"highlights,omitempty"`
	ReportMarkdown  string           `json:"report_markdown,omitempty"`
	ReportFile      string           `json:"report_file,omitempty"`
	Records         []map[string]any `json:"records,omitempty"`
	RecordsFile     string           `json:"records_file,omitempty"`
	Checks          []ResearchCheck  `json:"checks,omitempty"`
	Evidence        ResearchEvidence `json:"evidence"`
	NextPeriodNotes string           `json:"next_period_notes,omitempty"`
}

type ResearchEvidence struct {
	ReceiptIDs    []int64 `json:"receipt_ids,omitempty"`
	FactIDs       []int64 `json:"fact_ids,omitempty"`
	ExplorationID int64   `json:"exploration_id,omitempty"`
	Revision      int64   `json:"revision,omitempty"`
	AttemptID     int64   `json:"attempt_id,omitempty"`
	ArtifactID    int64   `json:"artifact_id,omitempty"`
}

type ResearchCheck struct {
	SourceID  string `json:"source_id"`
	CheckedAt string `json:"checked_at"`
	Status    string `json:"status"`
	ReceiptID int64  `json:"receipt_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type ResearchIssue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ResearchValidation struct {
	OK       bool            `json:"ok"`
	Issues   []ResearchIssue `json:"issues,omitempty"`
	Gaps     []ResearchIssue `json:"gaps,omitempty"`
	Optional []ResearchIssue `json:"optional,omitempty"`
}

func researchDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func canonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw, nil
	}
	return buf.Bytes(), nil
}

func parseResearchTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("missing time")
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, value)
	}
	return t, err
}

func boundedResearchText(s string, limit int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= limit
}

func validResearchID(id string) bool        { return researchID.MatchString(id) }
func validResearchRecordKey(k string) bool { return researchRecordKeyRe.MatchString(k) }

func decodeResearchSnapshot(raw []byte) (ResearchSnapshot, error) {
	if len(raw) == 0 || len(raw) > maxResearchJSON || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || !json.Valid(raw) {
		return ResearchSnapshot{}, fmt.Errorf("%w: expected a single snapshot object up to 1 MiB", ErrResearch)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var snap ResearchSnapshot
	if err := dec.Decode(&snap); err != nil {
		return ResearchSnapshot{}, fmt.Errorf("%w: %v", ErrResearch, err)
	}
	return snap, nil
}

// ValidateResearchSnapshot checks structural and evidence rules for a general_v1 snapshot.
func ValidateResearchSnapshot(snap ResearchSnapshot, scope ResearchScope, resolvedReport string, currentExploration, currentRevision int64) ResearchValidation {
	out := ResearchValidation{OK: true}
	add := func(path, code, message string) {
		out.OK = false
		out.Issues = append(out.Issues, ResearchIssue{Path: path, Code: code, Message: message})
	}
	if snap.SchemaVersion != ResearchSchemaVersion {
		add("schema_version", "incompatible_schema", "schema_version must be 1")
	}
	if snap.Template != ResearchTemplateGeneral {
		add("template", "unknown_template", "only general_v1 is supported")
	}
	if _, err := parseResearchTime(snap.CollectedAt); err != nil {
		add("collected_at", "invalid_time", "collected_at must be RFC 3339")
	}
	headline := strings.TrimSpace(snap.Headline)
	if headline == "" {
		add("headline", "missing_headline", "headline is required")
	} else if !boundedResearchText(headline, MaxResearchHeadline) {
		add("headline", "invalid_headline", fmt.Sprintf("headline must be valid UTF-8 up to %d characters", MaxResearchHeadline))
	}
	if strings.TrimSpace(resolvedReport) == "" {
		add("report_markdown", "missing_report", "provide report_file or report_markdown")
	} else if !utf8.ValidString(resolvedReport) || strings.ContainsRune(resolvedReport, 0) || len(resolvedReport) > maxResearchReport {
		add("report_markdown", "invalid_report", "report must be valid UTF-8 up to 1 MiB")
	}
	if len(snap.Highlights) > MaxResearchHighlights {
		add("highlights", "invalid_count", fmt.Sprintf("highlights must contain at most %d items", MaxResearchHighlights))
	}
	for i, h := range snap.Highlights {
		if strings.TrimSpace(h) == "" || !boundedResearchText(h, MaxResearchHighlightLen) {
			add(fmt.Sprintf("highlights[%d]", i), "invalid_highlight", fmt.Sprintf("highlight must be non-empty UTF-8 up to %d characters", MaxResearchHighlightLen))
		}
	}
	if len(snap.Records) > MaxResearchRecords {
		add("records", "invalid_count", fmt.Sprintf("records must contain at most %d items", MaxResearchRecords))
	}
	recordKey := strings.TrimSpace(scope.RecordKey)
	if recordKey != "" && len(snap.Records) > 0 {
		seenKeys := make(map[string]bool, len(snap.Records))
		for i, rec := range snap.Records {
			if rec == nil {
				add(fmt.Sprintf("records[%d]", i), "invalid_record", "record must be a JSON object")
				continue
			}
			keyVal, ok := recordScalarKey(rec[recordKey])
			if !ok {
				add(fmt.Sprintf("records[%d].%s", i, recordKey), "missing_record_key", fmt.Sprintf("record is missing a non-empty scalar key field %q", recordKey))
				continue
			}
			if seenKeys[keyVal] {
				add(fmt.Sprintf("records[%d].%s", i, recordKey), "duplicate_record_key", fmt.Sprintf("duplicate record key %q", keyVal))
				continue
			}
			seenKeys[keyVal] = true
		}
	}
	if snap.NextPeriodNotes != "" && !boundedResearchText(snap.NextPeriodNotes, MaxResearchNextNotes) {
		add("next_period_notes", "invalid_notes", fmt.Sprintf("next_period_notes must be valid UTF-8 up to %d characters", MaxResearchNextNotes))
	}
	if currentExploration > 0 && snap.Evidence.ExplorationID != 0 && snap.Evidence.ExplorationID != currentExploration {
		add("evidence.exploration_id", "foreign_evidence", "evidence must belong to the current task")
	}
	if currentRevision > 0 && snap.Evidence.Revision != 0 && snap.Evidence.Revision != currentRevision {
		add("evidence.revision", "stale_revision", "evidence must belong to the current revision")
	}
	if len(snap.Evidence.ReceiptIDs) > 64 {
		add("evidence.receipt_ids", "invalid_count", "cite at most 64 top-level receipts")
	}
	if len(snap.Evidence.FactIDs) > 64 {
		add("evidence.fact_ids", "invalid_count", "cite at most 64 top-level facts")
	}
	if len(snap.Checks) > maxResearchChecks {
		add("checks", "invalid_count", "too many check records")
	}
	for i, c := range snap.Checks {
		cp := fmt.Sprintf("checks[%d]", i)
		if !validResearchID(c.SourceID) {
			add(cp+".source_id", "invalid_id", "check source_id is required")
		}
		if _, err := parseResearchTime(c.CheckedAt); err != nil {
			add(cp+".checked_at", "invalid_time", "check time must be RFC 3339")
		}
		if c.Status != "ok" && c.Status != "failed" && c.Status != "skipped" {
			add(cp+".status", "invalid_status", "check status must be ok, failed or skipped")
		}
	}
	for _, src := range scope.Sources {
		if src.URL != "" {
			u, err := url.Parse(src.URL)
			if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
				add("sources", "invalid_url", "source URL must be public HTTP(S) without credentials, query or fragment")
			}
		}
	}
	return out
}

func recordScalarKey(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		return s, s != ""
	case json.Number:
		s := strings.TrimSpace(t.String())
		return s, s != ""
	case float64, float32, int, int64, int32, uint, uint64, uint32:
		return fmt.Sprint(t), true
	default:
		return "", false
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
