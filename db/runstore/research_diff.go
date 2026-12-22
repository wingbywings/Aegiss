package runstore

import (
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

type ResearchDiff struct {
	FromVersion int64               `json:"from_version"`
	ToVersion   int64               `json:"to_version"`
	Summary     ResearchDiffSummary `json:"summary"`
	Items       []ResearchDiffItem  `json:"items"`
	Checks      []ResearchCheck     `json:"checks,omitempty"`
}

type ResearchDiffSummary struct {
	Added      int `json:"added"`
	Removed    int `json:"removed"`
	Changed    int `json:"changed"`
	Unchanged  int `json:"unchanged"`
	Unverified int `json:"unverified"`
	Scope      int `json:"scope"`
	Caliber    int `json:"caliber"`
	Missing    int `json:"missing"`
}

type ResearchCaliberChange struct {
	Field string `json:"field"`
	Old   string `json:"old,omitempty"`
	New   string `json:"new,omitempty"`
}

type ResearchDiffItem struct {
	ProductID      string                  `json:"product_id"`
	ProductName    string                  `json:"product_name"`
	MetricID       string                  `json:"metric_id,omitempty"`
	MetricName     string                  `json:"metric_name,omitempty"`
	Kind           string                  `json:"kind"`
	OldValue       json.RawMessage         `json:"old_value,omitempty"`
	NewValue       json.RawMessage         `json:"new_value,omitempty"`
	OldStatus      string                  `json:"old_status,omitempty"`
	NewStatus      string                  `json:"new_status,omitempty"`
	Absolute       string                  `json:"absolute,omitempty"`
	Percent        string                  `json:"percent,omitempty"`
	Reason         string                  `json:"reason,omitempty"`
	CaliberChanges []ResearchCaliberChange `json:"caliber_changes,omitempty"`
	OldSource      string                  `json:"old_source,omitempty"`
	NewSource      string                  `json:"new_source,omitempty"`
	OldReceipts    []int64                 `json:"old_receipts,omitempty"`
	NewReceipts    []int64                 `json:"new_receipts,omitempty"`
	OldCollected   string                  `json:"old_collected_at,omitempty"`
	NewCollected   string                  `json:"new_collected_at,omitempty"`
	NameChanged    bool                    `json:"name_changed,omitempty"`
	PreviousName   string                  `json:"previous_name,omitempty"`
}

func DiffResearch(from, to ResearchSnapshot, fromVersion, toVersion int64) ResearchDiff {
	diff := ResearchDiff{FromVersion: fromVersion, ToVersion: toVersion}
	oldProducts := indexProducts(from.Products)
	newProducts := indexProducts(to.Products)
	removed := explicitRemovals(to)
	ids := unionKeys(oldProducts, newProducts)
	for _, id := range ids {
		oldP, oldOK := oldProducts[id]
		newP, newOK := newProducts[id]
		switch {
		case oldOK && !newOK:
			kind, reason := "not_returned", "product was not returned in this period"
			if r, ok := removed[id]; ok {
				kind, reason = "removed", r
			}
			diff.Items = append(diff.Items, ResearchDiffItem{ProductID: id, ProductName: oldP.Name, Kind: kind, Reason: reason})
		case !oldOK && newOK:
			diff.Items = append(diff.Items, ResearchDiffItem{ProductID: id, ProductName: newP.Name, Kind: "added", Reason: "product added in this period"})
			diff.Items = append(diff.Items, metricDiffs(newP, ResearchProduct{}, true)...)
		default:
			item := ResearchDiffItem{ProductID: id, ProductName: newP.Name, Kind: "scope"}
			if oldP.Name != newP.Name {
				item.NameChanged = true
				item.PreviousName = oldP.Name
				item.Kind = "renamed"
				item.Reason = "product renamed; stable id unchanged"
				diff.Items = append(diff.Items, item)
			}
			if newP.Status == "removed" {
				diff.Items = append(diff.Items, ResearchDiffItem{ProductID: id, ProductName: newP.Name, Kind: "removed", Reason: firstNonEmpty(newP.Reason, removed[id], "explicitly removed")})
				continue
			}
			diff.Items = append(diff.Items, metricDiffs(newP, oldP, false)...)
		}
	}
	sort.SliceStable(diff.Items, func(i, j int) bool {
		a, b := diff.Items[i], diff.Items[j]
		if a.ProductID != b.ProductID {
			return a.ProductID < b.ProductID
		}
		if a.MetricID != b.MetricID {
			return a.MetricID < b.MetricID
		}
		return a.Kind < b.Kind
	})
	for _, item := range diff.Items {
		switch item.Kind {
		case "added":
			diff.Summary.Added++
		case "removed", "not_returned":
			diff.Summary.Removed++
			diff.Summary.Scope++
		case "increase", "decrease", "text_changed":
			diff.Summary.Changed++
		case "unchanged":
			diff.Summary.Unchanged++
		case "caliber":
			diff.Summary.Caliber++
		case "missing", "unverified", "inaccessible", "not_applicable":
			diff.Summary.Missing++
			diff.Summary.Unverified++
		case "renamed":
			diff.Summary.Scope++
		}
	}
	return diff
}

func metricDiffs(current, previous ResearchProduct, addedProduct bool) []ResearchDiffItem {
	oldM := indexMetrics(previous.Metrics)
	newM := indexMetrics(current.Metrics)
	ids := unionKeys(oldM, newM)
	var items []ResearchDiffItem
	for _, id := range ids {
		n, nOK := newM[id]
		o, oOK := oldM[id]
		base := ResearchDiffItem{ProductID: current.ID, ProductName: current.Name, MetricID: id}
		if nOK {
			base.MetricName = n.Name
			base.NewStatus = n.Status
			base.NewValue = n.Value
			base.NewSource = n.Source.ID
			base.NewCollected = n.Source.CollectedAt
			base.NewReceipts = n.Evidence.ReceiptIDs
			base.Reason = n.Reason
		}
		if oOK {
			if base.MetricName == "" {
				base.MetricName = o.Name
			}
			base.OldStatus = o.Status
			base.OldValue = o.Value
			base.OldSource = o.Source.ID
			base.OldCollected = o.Source.CollectedAt
			base.OldReceipts = o.Evidence.ReceiptIDs
		}
		switch {
		case addedProduct || (!oOK && nOK):
			base.Kind = "added"
			base.Reason = firstNonEmpty(base.Reason, "metric added in this period")
		case oOK && !nOK:
			base.Kind = "not_returned"
			base.Reason = "metric was not returned in this period"
		case n.Status == "removed":
			base.Kind = "removed"
			base.Reason = firstNonEmpty(n.Reason, "explicitly removed")
		case n.Name != o.Name:
			base.NameChanged = true
			base.PreviousName = o.Name
			items = append(items, ResearchDiffItem{ProductID: current.ID, ProductName: current.Name, MetricID: id, MetricName: n.Name, Kind: "renamed", PreviousName: o.Name, Reason: "metric renamed; stable id unchanged"})
			fallthrough
		case n.Status != "verified" && n.Status != "zero":
			base.Kind = n.Status
			base.Reason = firstNonEmpty(n.Reason, n.Source.Error, "observation is not a verified current value")
		case o.Status != "verified" && o.Status != "zero":
			base.Kind = "changed"
			base.Reason = "previous period was not a comparable verified value"
		case caliberChanged(o, n):
			changes := caliberChanges(o, n)
			base.Kind = "caliber"
			base.CaliberChanges = changes
			base.Reason = formatCaliberReason(changes)
		case n.ValueType == "number" || o.ValueType == "number" || n.ValueType == "":
			cmp, abs, pct, err := compareNumbers(o.Value, n.Value)
			if err != nil {
				base.Kind = "text_changed"
				base.Reason = "values could not be compared as numbers"
			} else if cmp == 0 {
				if n.Evidence.ReceiptIDs == nil && n.Required {
					base.Kind = "unverified"
					base.Reason = "no current-period evidence for an unchanged claim"
				} else {
					base.Kind = "unchanged"
					base.Reason = "checked in this period with comparable evidence"
				}
			} else if cmp > 0 {
				base.Kind = "increase"
				base.Absolute, base.Percent = abs, pct
			} else {
				base.Kind = "decrease"
				base.Absolute, base.Percent = abs, pct
			}
		default:
			if string(bytesTrim(o.Value)) == string(bytesTrim(n.Value)) {
				base.Kind = "unchanged"
				base.Reason = "checked in this period with comparable evidence"
			} else {
				base.Kind = "text_changed"
			}
		}
		items = append(items, base)
	}
	return items
}

func normalizeCaliberField(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func caliberChanges(a, b ResearchMetric) []ResearchCaliberChange {
	fields := []struct {
		name string
		old  string
		new  string
	}{
		{"unit", a.Unit, b.Unit},
		{"currency", a.Currency, b.Currency},
		{"billing_period", a.BillingPeriod, b.BillingPeriod},
		{"conditions", a.Conditions, b.Conditions},
		{"compare_basis", a.CompareBasis, b.CompareBasis},
	}
	var changes []ResearchCaliberChange
	for _, f := range fields {
		if normalizeCaliberField(f.old) != normalizeCaliberField(f.new) {
			changes = append(changes, ResearchCaliberChange{
				Field: f.name,
				Old:   strings.TrimSpace(f.old),
				New:   strings.TrimSpace(f.new),
			})
		}
	}
	return changes
}

func caliberChanged(a, b ResearchMetric) bool {
	return len(caliberChanges(a, b)) > 0
}

func formatCaliberReason(changes []ResearchCaliberChange) string {
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		oldVal := c.Old
		if oldVal == "" {
			oldVal = "—"
		}
		newVal := c.New
		if newVal == "" {
			newVal = "—"
		}
		parts = append(parts, fmt.Sprintf("%s: %s → %s", c.Field, oldVal, newVal))
	}
	return strings.Join(parts, "; ")
}

func compareNumbers(oldRaw, newRaw json.RawMessage) (int, string, string, error) {
	oldN, err := parseDecimal(oldRaw)
	if err != nil {
		return 0, "", "", err
	}
	newN, err := parseDecimal(newRaw)
	if err != nil {
		return 0, "", "", err
	}
	delta := new(big.Rat).Sub(newN, oldN)
	abs := formatRat(delta)
	pct := ""
	if oldN.Sign() != 0 {
		ratio := new(big.Rat).Quo(delta, oldN)
		ratio.Mul(ratio, big.NewRat(100, 1))
		pct = formatRat(ratio)
	}
	return delta.Sign(), abs, pct, nil
}

func formatRat(r *big.Rat) string {
	f := new(big.Float).SetPrec(128).SetRat(r)
	s := f.Text('f', 6)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

func indexProducts(items []ResearchProduct) map[string]ResearchProduct {
	out := map[string]ResearchProduct{}
	for _, p := range items {
		out[p.ID] = p
	}
	return out
}

func indexMetrics(items []ResearchMetric) map[string]ResearchMetric {
	out := map[string]ResearchMetric{}
	for _, m := range items {
		out[m.ID] = m
	}
	return out
}

func unionKeys[T any](a, b map[string]T) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func explicitRemovals(snap ResearchSnapshot) map[string]string {
	out := map[string]string{}
	for _, p := range snap.Products {
		if p.Status == "removed" {
			out[p.ID] = p.Reason
		}
	}
	for _, c := range snap.ScopeChanges {
		if c.Kind == "removed" && c.ProductID != "" {
			out[c.ProductID] = c.Reason
		}
	}
	return out
}

func bytesTrim(raw json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(raw)))
}

func RenderResearchReport(snap ResearchSnapshot, diff *ResearchDiff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 竞品跟踪报告\n\n")
	fmt.Fprintf(&b, "- 模板: %s\n- 结构版本: %d\n- 采集时间: %s\n", snap.Template, snap.SchemaVersion, snap.CollectedAt)
	if snap.PeriodNo > 0 {
		fmt.Fprintf(&b, "- 期次: %d\n", snap.PeriodNo)
	}
	b.WriteString("\n## 观测\n\n| 产品 | 指标 | 状态 | 值 | 单位 | 来源 | 采集时间 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	products := append([]ResearchProduct(nil), snap.Products...)
	sort.Slice(products, func(i, j int) bool { return products[i].ID < products[j].ID })
	for _, p := range products {
		metrics := append([]ResearchMetric(nil), p.Metrics...)
		sort.Slice(metrics, func(i, j int) bool { return metrics[i].ID < metrics[j].ID })
		for _, m := range metrics {
			fmt.Fprintf(&b, "| %s (`%s`) | %s (`%s`) | %s | %s | %s | %s | %s |\n",
				p.Name, p.ID, m.Name, m.ID, m.Status, displayValue(m), firstNonEmpty(m.Unit, m.Currency), m.Source.ID, m.Source.CollectedAt)
		}
	}
	if len(snap.Checks) > 0 {
		b.WriteString("\n## 本期检查记录\n\n")
		checks := append([]ResearchCheck(nil), snap.Checks...)
		sort.Slice(checks, func(i, j int) bool { return checks[i].SourceID < checks[j].SourceID })
		for _, c := range checks {
			fmt.Fprintf(&b, "- %s · %s · %s", c.SourceID, c.Status, c.CheckedAt)
			if c.ReceiptID > 0 {
				fmt.Fprintf(&b, " · 回执 #%d", c.ReceiptID)
			}
			if c.Reason != "" {
				fmt.Fprintf(&b, " · %s", c.Reason)
			}
			b.WriteByte('\n')
		}
	}
	if diff != nil {
		b.WriteString("\n## 相对上期变化\n\n")
		fmt.Fprintf(&b, "新增 %d · 移除/未返回 %d · 变化 %d · 已核实无变化 %d · 未核实/缺失 %d · 口径变化 %d\n\n",
			diff.Summary.Added, diff.Summary.Removed, diff.Summary.Changed, diff.Summary.Unchanged, diff.Summary.Unverified, diff.Summary.Caliber)
		for _, item := range diff.Items {
			fmt.Fprintf(&b, "- `%s`", item.ProductID)
			if item.MetricID != "" {
				fmt.Fprintf(&b, " / `%s`", item.MetricID)
			}
			fmt.Fprintf(&b, " · %s", item.Kind)
			if item.Absolute != "" {
				fmt.Fprintf(&b, " · Δ %s", item.Absolute)
			}
			if item.Percent != "" {
				fmt.Fprintf(&b, " (%s%%)", item.Percent)
			}
			if item.Reason != "" {
				fmt.Fprintf(&b, " · %s", item.Reason)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func displayValue(m ResearchMetric) string {
	if len(bytesTrim(m.Value)) == 0 || string(m.Value) == "null" {
		return "—"
	}
	return strings.Trim(string(m.Value), `"`)
}
