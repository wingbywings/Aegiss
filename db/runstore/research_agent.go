package runstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Expose references, never tool output or raw workspace targets. Only completed
// attempts on the current revision can supply a current observation.
type ResearchReceiptHint struct {
	ID      int64     `json:"receipt_id"`
	Attempt int64     `json:"attempt_id"`
	Tool    string    `json:"tool"`
	At      time.Time `json:"collected_at"`
	Source  string    `json:"source_id,omitempty"`
	target  string
	request string
}

func (s *AegissStore) ResearchReceiptHints(ctx context.Context, project, task int64, scope ResearchScope, ids []int64) ([]ResearchReceiptHint, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT r.id,r.attempt_id,r.tool,r.finished_at,r.target,r.request_target FROM public.execution_receipts r
 JOIN public.explorations e ON e.id=r.exploration_id AND e.revision=r.revision
 JOIN public.exploration_attempts a ON a.id=r.attempt_id AND a.state='done'
 JOIN public.exploration_nodes n ON n.id=a.intent_id AND n.attempt_id=a.id AND n.state='done'
 WHERE e.project_id=$1 AND e.id=$2 AND r.state='ok' AND r.finished_at IS NOT NULL
 AND (r.tool<>'WebFetch' OR r.http_status BETWEEN 200 AND 299)
 AND ($3::bigint[] IS NULL OR r.id=ANY($3))
 ORDER BY (r.tool='WebFetch') DESC,r.id DESC LIMIT CASE WHEN $3 IS NULL THEN 64 END`, project, task, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hints := []ResearchReceiptHint{}
	for rows.Next() {
		var h ResearchReceiptHint
		if err = rows.Scan(&h.ID, &h.Attempt, &h.Tool, &h.At, &h.target, &h.request); err != nil {
			return nil, err
		}
		if h.Tool == "WebFetch" {
			h.Source = matchResearchSource(scope.Sources, h.target, h.request)
		}
		hints = append(hints, h)
	}
	return hints, rows.Err()
}

// A repair replaces whole products, preserving the other rows of the latest
// draft. It never mutates a version or imports observations from another run.
func (s *AegissStore) prepareAgentResearch(ctx context.Context, period *ResearchPeriod, exp *Exploration, snap *ResearchSnapshot, repair int64) ([]ResearchIssue, error) {
	var frozen FrozenResearchInput
	if err := json.Unmarshal(period.FrozenInput, &frozen); err != nil {
		return nil, err
	}
	if repair != 0 {
		v, err := s.LatestResearchVersion(ctx, period.ProjectID, period.ID)
		if err != nil || v.ID != repair || v.Revision != exp.Revision || v.Status != "draft" || v.ExplorationID == nil || *v.ExplorationID != exp.ID || v.WithdrawnAt != nil {
			return nil, ErrResearchConflict
		}
		var prev ResearchSnapshot
		if json.Unmarshal(v.Data, &prev) != nil {
			return nil, ErrResearch
		}
		replaced := map[string]bool{}
		for _, p := range snap.Products {
			replaced[p.ID] = true
		}
		for _, p := range prev.Products {
			if !replaced[p.ID] {
				snap.Products = append(snap.Products, p)
			}
		}
		if snap.Checks == nil {
			snap.Checks = prev.Checks
		}
		if snap.ScopeChanges == nil {
			snap.ScopeChanges = prev.ScopeChanges
		}
	}
	ids := []int64{}
	for _, p := range snap.Products {
		for _, m := range p.Metrics {
			ids = append(ids, m.Evidence.ReceiptIDs...)
		}
	}
	for _, c := range snap.Checks {
		ids = append(ids, c.ReceiptID)
	}
	receipts := map[int64]ResearchReceiptHint{}
	if len(ids) > 0 {
		hints, err := s.ResearchReceiptHints(ctx, period.ProjectID, exp.ID, frozen.Scope, ids)
		if err != nil {
			return nil, err
		}
		for _, h := range hints {
			receipts[h.ID] = h
		}
	}
	var prevSnap *ResearchSnapshot
	if len(frozen.Previous) > 0 {
		var decoded ResearchSnapshot
		if json.Unmarshal(frozen.Previous, &decoded) == nil {
			prevSnap = &decoded
		}
	}
	inheritBaselineCaliber(snap, prevSnap)
	return completeResearchSnapshot(snap, frozen.Scope, receipts), nil
}

func inheritBaselineCaliber(snap *ResearchSnapshot, baseline *ResearchSnapshot) {
	var baseMetrics map[string]map[string]ResearchMetric
	if baseline != nil {
		baseMetrics = make(map[string]map[string]ResearchMetric, len(baseline.Products))
		for _, p := range baseline.Products {
			metrics := make(map[string]ResearchMetric, len(p.Metrics))
			for _, m := range p.Metrics {
				metrics[m.ID] = m
			}
			baseMetrics[p.ID] = metrics
		}
	}
	for i := range snap.Products {
		p := &snap.Products[i]
		for j := range p.Metrics {
			m := &p.Metrics[j]
			m.Unit = strings.TrimSpace(m.Unit)
			m.Currency = strings.TrimSpace(m.Currency)
			m.BillingPeriod = strings.TrimSpace(m.BillingPeriod)
			m.Conditions = strings.TrimSpace(m.Conditions)
			m.CompareBasis = strings.TrimSpace(m.CompareBasis)
			if baseMetrics == nil {
				continue
			}
			if m.Status != "" && m.Status != "verified" && m.Status != "zero" {
				continue
			}
			bm, ok := baseMetrics[p.ID][m.ID]
			if !ok {
				continue
			}
			if m.Unit == "" && bm.Unit != "" {
				m.Unit = strings.TrimSpace(bm.Unit)
			}
			if m.Currency == "" && bm.Currency != "" {
				m.Currency = strings.TrimSpace(bm.Currency)
			}
			if m.BillingPeriod == "" && bm.BillingPeriod != "" {
				m.BillingPeriod = strings.TrimSpace(bm.BillingPeriod)
			}
			if m.Conditions == "" && bm.Conditions != "" {
				m.Conditions = strings.TrimSpace(bm.Conditions)
			}
			if m.CompareBasis == "" && bm.CompareBasis != "" {
				m.CompareBasis = strings.TrimSpace(bm.CompareBasis)
			}
		}
	}
}

func completeResearchSnapshot(snap *ResearchSnapshot, scope ResearchScope, receipts map[int64]ResearchReceiptHint) []ResearchIssue {
	var issues []ResearchIssue
	add := func(path, code, msg string) {
		issues = append(issues, ResearchIssue{Path: path, Code: code, Message: msg})
	}
	if snap.SchemaVersion == 0 {
		snap.SchemaVersion = ResearchSchemaVersion
	}
	if snap.Template == "" {
		snap.Template = ResearchTemplateV1
	}
	products, metrics := map[string]string{}, map[string]string{}
	sources, byURL := map[string]ResearchSourceRef{}, map[string]string{}
	for _, p := range scope.Products {
		products[p.ID] = p.Name
	}
	for _, m := range scope.Metrics {
		metrics[m.ID] = m.Name
	}
	for _, src := range scope.Sources {
		sources[src.ID] = src
		if src.URL != "" {
			byURL[src.URL] = src.ID
		}
	}
	checked := map[string]bool{}
	for i, c := range snap.Checks {
		if c.Status != "ok" && c.ReceiptID == 0 {
			continue
		}
		h, ok := receipts[c.ReceiptID]
		if !ok || sources[c.SourceID].URL != "" && (h.Tool != "WebFetch" || !researchReceiptMatchesURL(sources[c.SourceID].URL, h.target, h.request)) {
			add(fmt.Sprintf("checks[%d].receipt_id", i), "invalid_receipt", "Use a successful current receipt matching this source")
		} else if c.Status == "ok" {
			checked[c.SourceID] = true
		}
	}
	var latest time.Time
	seen := map[string]bool{}
	for i := range snap.Products {
		p := &snap.Products[i]
		pp := fmt.Sprintf("products[%d]", i)
		seen[p.ID] = true
		if name, ok := products[p.ID]; !ok {
			add(pp+".id", "unknown_product", "Use a product ID from frozen_input.scope")
		} else if p.Name == "" {
			p.Name = name
		} else if p.Name != name {
			add(pp+".name", "name_mismatch", "Omit name to inherit the frozen product name")
		}
		have := map[string]bool{}
		for j := range p.Metrics {
			m := &p.Metrics[j]
			mp := fmt.Sprintf("%s.metrics[%d]", pp, j)
			have[m.ID] = true
			if name, ok := metrics[m.ID]; !ok {
				add(mp+".id", "unknown_metric", "Use a metric ID from frozen_input.scope")
			} else if m.Name == "" {
				m.Name = name
			} else if m.Name != name {
				add(mp+".name", "name_mismatch", "Omit name to inherit the frozen metric name")
			}
			src := &m.Source
			if src.ID == "" {
				src.ID = byURL[src.URL]
				if src.ID == "" {
					for _, ref := range scope.Sources {
						if researchURLsEquivalent(src.URL, ref.URL) {
							src.ID = ref.ID
							break
						}
					}
				}
			}
			if len(m.Evidence.ReceiptIDs) > 32 {
				add(mp+".evidence.receipt_ids", "invalid_count", "Cite at most 32 receipts per metric")
			}
			if needsCurrentEvidence(*m) {
				// An optional metric cannot claim verification without evidence either.
				if len(m.Evidence.ReceiptIDs) == 0 && !m.Required {
					add(mp+".evidence.receipt_ids", "missing_receipt", "Cite successful current receipt IDs or report an unverified observation with a reason")
				}
				for _, id := range m.Evidence.ReceiptIDs {
					h, ok := receipts[id]
					if !ok || m.Evidence.AttemptID != 0 && m.Evidence.AttemptID != h.Attempt {
						add(mp+".evidence.receipt_ids", "invalid_receipt", "Choose receipt IDs from completed workers in this revision")
						continue
					}
					if src.ID == "" && src.URL == "" {
						src.ID = h.Source
					}
					if src.URL == "" {
						src.URL = sources[src.ID].URL
					}
					if src.URL != "" && h.Tool == "WebFetch" && !researchReceiptMatchesURL(src.URL, h.target, h.request) {
						add(mp+".source.url", "invalid_receipt", "Cite a successful WebFetch receipt for the declared URL")
						continue
					}
					if src.CollectedAt == "" {
						src.CollectedAt = h.At.UTC().Format(time.RFC3339Nano)
					}
					if src.ID == "" && src.URL != "" {
						src.ID = "url-" + researchDigest([]byte(src.URL))[:16]
					}
					if h.Tool == "WebFetch" && h.Source != "" && !checked[h.Source] {
						snap.Checks = append(snap.Checks, ResearchCheck{SourceID: h.Source, Status: "ok", CheckedAt: h.At.UTC().Format(time.RFC3339Nano), ReceiptID: id})
						checked[h.Source] = true
					}
				}
			}
			if src.ID == "" && src.URL != "" {
				src.ID = "url-" + researchDigest([]byte(src.URL))[:16]
			}
			if known := sources[src.ID]; known.URL != "" {
				if src.URL == "" {
					src.URL = known.URL
				} else if !researchURLsEquivalent(src.URL, known.URL) {
					add(mp+".source.url", "source_conflict", "This source ID has a different frozen URL")
				} else {
					src.URL = known.URL
				}
			}
			if at, err := parseResearchTime(src.CollectedAt); err == nil && at.After(latest) {
				latest = at
			}
			if m.ValueType == "" && len(m.Value) > 0 {
				switch m.Value[0] {
				case 't', 'f':
					m.ValueType = "boolean"
				case '"':
					if m.Currency == "" && m.Unit == "" {
						m.ValueType = "text"
					}
				case 'n':
				default:
					m.ValueType = "number"
				}
			}
		}
		var missing []string
		for _, ref := range scope.Metrics {
			if !have[ref.ID] {
				missing = append(missing, ref.ID)
			}
		}
		if len(missing) > 0 {
			add(pp+".metrics", "incomplete_metrics", "Include missing metric IDs for "+p.ID+": "+strings.Join(missing, ", "))
		}
	}
	if snap.CollectedAt == "" && !latest.IsZero() {
		snap.CollectedAt = latest.UTC().Format(time.RFC3339Nano)
	}
	var missing []string
	for _, ref := range scope.Products {
		if !seen[ref.ID] {
			missing = append(missing, ref.ID)
		}
	}
	if len(missing) > 0 {
		add("products", "incomplete_products", "Include missing product IDs: "+strings.Join(missing, ", "))
	}
	for _, src := range scope.Sources {
		if src.Required && !checked[src.ID] {
			add("checks", "required_source", "Provide a successful check and matching receipt for "+src.ID)
		}
	}
	return issues
}
