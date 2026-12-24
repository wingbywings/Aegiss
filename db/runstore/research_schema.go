package runstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ResearchTemplateV1      = "competitor_tracking_v1"
	ResearchSchemaVersion   = 1
	MaxResearchTitle        = 160
	MaxResearchInstructions = 6000
	MaxResearchItemName     = 160
	MaxResearchProducts     = 64
	MaxResearchMetrics      = 32
	MaxResearchSources      = 128
	MaxResearchSourceURL    = 512
	maxResearchJSON         = 256 << 10
	maxResearchProducts     = MaxResearchProducts
	maxResearchMetrics      = MaxResearchMetrics
	maxResearchSources      = MaxResearchSources
	maxResearchChecks       = 256
	maxResearchText         = MaxResearchSourceURL
	researchIDPattern       = `^[A-Za-z][A-Za-z0-9._-]{0,63}$`
)

var (
	ErrResearch          = errors.New("invalid research request")
	ErrResearchConflict  = errors.New("research baseline conflict")
	ErrResearchWithdrawn = errors.New("research source withdrawn")
	researchID           = regexp.MustCompile(researchIDPattern)
	observationStatuses  = map[string]bool{
		"verified": true, "zero": true, "missing": true, "unverified": true,
		"inaccessible": true, "not_applicable": true, "removed": true,
	}
	valueTypes = map[string]bool{"number": true, "text": true, "boolean": true}
)

type ResearchScope struct {
	Products []ResearchProductRef `json:"products"`
	Metrics  []ResearchMetricRef  `json:"metrics"`
	Sources  []ResearchSourceRef  `json:"sources,omitempty"`
}

type ResearchProductRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type ResearchMetricRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ResearchSourceRef struct {
	ID       string `json:"id"`
	URL      string `json:"url,omitempty"`
	Required bool   `json:"required"`
}

type ResearchSnapshot struct {
	SchemaVersion int                   `json:"schema_version"`
	Template      string                `json:"template"`
	SeriesID      int64                 `json:"series_id,omitempty"`
	PeriodNo      int                   `json:"period_no,omitempty"`
	CollectedAt   string                `json:"collected_at"`
	Products      []ResearchProduct     `json:"products"`
	ScopeChanges  []ResearchScopeChange `json:"scope_changes,omitempty"`
	Checks        []ResearchCheck       `json:"checks,omitempty"`
}

type ResearchProduct struct {
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	Status  string           `json:"status,omitempty"`
	Reason  string           `json:"reason,omitempty"`
	Metrics []ResearchMetric `json:"metrics"`
}

type ResearchMetric struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Value         json.RawMessage  `json:"value"`
	ValueType     string           `json:"value_type"`
	Unit          string           `json:"unit,omitempty"`
	Currency      string           `json:"currency,omitempty"`
	BillingPeriod string           `json:"billing_period,omitempty"`
	Conditions    string           `json:"conditions,omitempty"`
	CompareBasis  string           `json:"compare_basis,omitempty"`
	Status        string           `json:"status"`
	Reason        string           `json:"reason,omitempty"`
	Required      bool             `json:"required"`
	Source        ResearchSource   `json:"source"`
	Evidence      ResearchEvidence `json:"evidence"`
}

type ResearchSource struct {
	ID           string `json:"id"`
	URL          string `json:"url,omitempty"`
	CollectedAt  string `json:"collected_at"`
	Verification string `json:"verification"`
	Error        string `json:"error,omitempty"`
}

type ResearchEvidence struct {
	ReceiptIDs    []int64 `json:"receipt_ids,omitempty"`
	FactIDs       []int64 `json:"fact_ids,omitempty"`
	ExplorationID int64   `json:"exploration_id,omitempty"`
	Revision      int64   `json:"revision,omitempty"`
	AttemptID     int64   `json:"attempt_id,omitempty"`
	ArtifactID    int64   `json:"artifact_id,omitempty"`
}

type ResearchScopeChange struct {
	Kind      string `json:"kind"`
	ProductID string `json:"product_id,omitempty"`
	MetricID  string `json:"metric_id,omitempty"`
	Reason    string `json:"reason"`
	PeriodNo  int    `json:"period_no,omitempty"`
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

func validResearchID(id string) bool { return researchID.MatchString(id) }

func metricKey(product, metric string) string { return product + "/" + metric }

func decodeResearchSnapshot(raw []byte) (ResearchSnapshot, error) {
	if len(raw) == 0 || len(raw) > maxResearchJSON || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || !json.Valid(raw) {
		return ResearchSnapshot{}, fmt.Errorf("%w: expected a single snapshot object up to 256 KiB", ErrResearch)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var snap ResearchSnapshot
	if err := dec.Decode(&snap); err != nil {
		return ResearchSnapshot{}, fmt.Errorf("%w: %v", ErrResearch, err)
	}
	return snap, nil
}

func ValidateResearchSnapshot(snap ResearchSnapshot, currentExploration, currentRevision int64) ResearchValidation {
	out := ResearchValidation{OK: true}
	add := func(path, code, message string) {
		out.OK = false
		out.Issues = append(out.Issues, ResearchIssue{Path: path, Code: code, Message: message})
	}
	if snap.SchemaVersion != ResearchSchemaVersion {
		add("schema_version", "incompatible_schema", "schema_version must be 1")
	}
	if snap.Template != ResearchTemplateV1 {
		add("template", "unknown_template", "only competitor_tracking_v1 is supported")
	}
	if _, err := parseResearchTime(snap.CollectedAt); err != nil {
		add("collected_at", "invalid_time", "collected_at must be RFC 3339")
	}
	if len(snap.Products) == 0 || len(snap.Products) > maxResearchProducts {
		add("products", "invalid_count", "products must contain 1 to 64 items")
	}
	seenProduct := map[string]bool{}
	seenSource := map[string]ResearchSource{}
	for i, p := range snap.Products {
		pp := fmt.Sprintf("products[%d]", i)
		if !validResearchID(p.ID) {
			add(pp+".id", "invalid_id", "product id must be a stable identifier")
		} else if seenProduct[p.ID] {
			add(pp+".id", "duplicate_id", "duplicate product id")
		}
		seenProduct[p.ID] = true
		if !boundedResearchText(p.Name, MaxResearchItemName) || strings.TrimSpace(p.Name) == "" {
			add(pp+".name", "invalid_name", "product name is required")
		}
		if p.Status == "removed" && strings.TrimSpace(p.Reason) == "" {
			add(pp+".reason", "remove_reason_required", "explicit removal requires a reason")
		}
		if len(p.Metrics) == 0 || len(p.Metrics) > maxResearchMetrics {
			add(pp+".metrics", "invalid_count", "each product needs 1 to 32 metrics")
		}
		seenMetric := map[string]bool{}
		for j, m := range p.Metrics {
			mp := fmt.Sprintf("%s.metrics[%d]", pp, j)
			if !validResearchID(m.ID) {
				add(mp+".id", "invalid_id", "metric id must be a stable identifier")
			} else if seenMetric[m.ID] {
				add(mp+".id", "duplicate_id", "duplicate metric id")
			}
			seenMetric[m.ID] = true
			if !boundedResearchText(m.Name, MaxResearchItemName) || strings.TrimSpace(m.Name) == "" {
				add(mp+".name", "invalid_name", "metric name is required")
			}
			if !observationStatuses[m.Status] {
				add(mp+".status", "invalid_status", "unknown observation status")
			}
			if m.ValueType != "" && !valueTypes[m.ValueType] {
				add(mp+".value_type", "invalid_type", "value_type must be number, text or boolean")
			}
			validateMetricValue(m, mp, add)
			if m.Source.ID == "" || !validResearchID(m.Source.ID) {
				add(mp+".source.id", "invalid_id", "source id is required")
			}
			if _, err := parseResearchTime(m.Source.CollectedAt); err != nil {
				add(mp+".source.collected_at", "invalid_time", "source collected_at must be RFC 3339")
			}
			if m.Source.URL != "" {
				u, err := url.Parse(m.Source.URL)
				if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
					add(mp+".source.url", "invalid_url", "source URL must be public HTTP(S) without credentials, query or fragment")
				}
			}
			if prev, ok := seenSource[m.Source.ID]; ok && (prev.URL != m.Source.URL) {
				add(mp+".source", "source_conflict", "the same source id cannot change URL within a period")
			}
			seenSource[m.Source.ID] = m.Source
			if currentExploration > 0 && m.Evidence.ExplorationID != 0 && m.Evidence.ExplorationID != currentExploration {
				add(mp+".evidence.exploration_id", "foreign_evidence", "evidence must belong to the current task")
			}
			if currentRevision > 0 && m.Evidence.Revision != 0 && m.Evidence.Revision != currentRevision {
				add(mp+".evidence.revision", "stale_revision", "evidence must belong to the current revision")
			}
			if needsCurrentEvidence(m) && len(m.Evidence.ReceiptIDs) == 0 {
				issue := ResearchIssue{Path: mp + ".evidence", Code: "missing_receipt", Message: "current-period verification requires a receipt"}
				if m.Required {
					out.Gaps = append(out.Gaps, issue)
					out.OK = false
				} else {
					out.Optional = append(out.Optional, issue)
				}
			}
			if m.Required && (m.Status == "missing" || m.Status == "unverified" || m.Status == "inaccessible") {
				out.Gaps = append(out.Gaps, ResearchIssue{Path: mp, Code: m.Status, Message: firstNonEmpty(m.Reason, m.Source.Error, "required observation is incomplete")})
				out.OK = false
			}
			if !m.Required && (m.Status == "inaccessible" || m.Status == "unverified" || m.Source.Verification == "failed") {
				out.Optional = append(out.Optional, ResearchIssue{Path: mp, Code: m.Status, Message: firstNonEmpty(m.Reason, m.Source.Error, "optional source anomaly")})
			}
		}
	}
	if len(seenSource) > maxResearchSources {
		add("sources", "invalid_count", "too many sources")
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
	for i, ch := range snap.ScopeChanges {
		cp := fmt.Sprintf("scope_changes[%d]", i)
		if ch.Kind != "added" && ch.Kind != "removed" {
			add(cp+".kind", "invalid_kind", "scope change must be added or removed")
		}
		if strings.TrimSpace(ch.Reason) == "" {
			add(cp+".reason", "reason_required", "scope changes require a reason")
		}
	}
	return out
}

func needsCurrentEvidence(m ResearchMetric) bool {
	return m.Status == "verified" || m.Status == "zero"
}

func validateMetricValue(m ResearchMetric, path string, add func(string, string, string)) {
	empty := len(bytes.TrimSpace(m.Value)) == 0 || string(m.Value) == "null"
	switch m.Status {
	case "verified", "zero":
		if empty {
			add(path+".value", "missing_value", "verified observations require a value")
			return
		}
		switch m.ValueType {
		case "number", "":
			n, err := parseDecimal(m.Value)
			if err != nil {
				add(path+".value", "invalid_type", "numeric value is invalid")
				return
			}
			if m.Status == "zero" && n.Sign() != 0 {
				add(path+".value", "invalid_zero", "zero status requires a real zero value")
			}
			if m.Unit == "" && m.Currency == "" {
				add(path+".unit", "missing_unit", "numeric observations need a unit or currency")
			}
		case "text":
			var s string
			if json.Unmarshal(m.Value, &s) != nil || s == "" {
				add(path+".value", "invalid_type", "text value is required")
			}
		case "boolean":
			var b bool
			if json.Unmarshal(m.Value, &b) != nil {
				add(path+".value", "invalid_type", "boolean value is required")
			}
		}
	case "missing", "unverified", "inaccessible", "not_applicable", "removed":
		if !empty {
			add(path+".value", "unexpected_value", "uncertain or removed observations must not carry a filled value")
		}
		if strings.TrimSpace(m.Reason) == "" && strings.TrimSpace(m.Source.Error) == "" {
			add(path+".reason", "reason_required", "non-verified observations require a reason")
		}
	}
}

func parseDecimal(raw json.RawMessage) (*big.Rat, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("empty")
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		raw = []byte(s)
	}
	r := new(big.Rat)
	if _, ok := r.SetString(string(raw)); !ok {
		return nil, errors.New("invalid number")
	}
	return r, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func sortedProductIDs(products []ResearchProduct) []string {
	ids := make([]string, 0, len(products))
	for _, p := range products {
		ids = append(ids, p.ID)
	}
	sort.Strings(ids)
	return ids
}
