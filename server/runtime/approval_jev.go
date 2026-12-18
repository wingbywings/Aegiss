package runtimeapi

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wingbywings/Aegiss/internal/intercept/jev"
	"github.com/wingbywings/Aegiss/internal/settings"
)

type jevDraft struct {
	ID         string `json:"id"`
	Revision   int    `json:"revision"`
	Name       string `json:"name"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	APIKey     string `json:"api_key"`
	Proxy      string `json:"proxy"`
	ClearProxy bool   `json:"clear_proxy"`
}

type jevSummary struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
	Name     string `json:"name"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url"`
	HasProxy bool   `json:"has_proxy"`
}

func jevList(w http.ResponseWriter, items []settings.JevInstance) {
	views := make([]jevSummary, 0, len(items))
	for _, p := range items {
		views = append(views, jevSummary{ID: p.ID, Revision: p.Revision, Name: p.Name, Model: p.Model, BaseURL: p.BaseURL, HasProxy: p.Proxy != ""})
	}
	aegissJSON(w, 200, map[string]any{"items": views})
}

func jevIndex(items []settings.JevInstance, id string) int {
	return slices.IndexFunc(items, func(p settings.JevInstance) bool { return p.ID == id })
}

// Called under jevMu when selecting a reviewer or resolving one for a call.
func (le *LiveEngine) jevConfig(id string) (settings.JevInstance, error) {
	items, err := le.jevFile.LoadJev()
	if err != nil {
		return settings.JevInstance{}, err
	}
	i := jevIndex(items, id)
	if i < 0 {
		return settings.JevInstance{}, errors.New("unknown Jev instance")
	}
	return items[i], nil
}

func instanceConfig(p settings.JevInstance) jev.Config {
	return jev.Config{BaseURL: p.BaseURL, APIKey: p.APIKey, Model: p.Model, Proxy: p.Proxy}
}

func (d jevDraft) resolve(old settings.JevInstance) (settings.JevInstance, string) {
	p := old
	p.Name = strings.TrimSpace(d.Name)
	p.Model = strings.TrimSpace(d.Model)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(d.BaseURL), "/")
	if p.Model == "" {
		p.Model = jev.DefaultModel
	}
	if strings.TrimSpace(d.BaseURL) == "" {
		p.BaseURL = jev.DefaultBaseURL
	}
	if p.Name == "" || len(p.Name) > 128 || len(p.Model) > 256 || strings.IndexFunc(p.Name+p.Model, unicode.IsControl) >= 0 {
		return p, "invalid_jev_name_model"
	}
	if !jev.ValidURL(p.BaseURL, false) {
		return p, "invalid_jev_url"
	}
	if d.ClearProxy {
		p.Proxy = ""
	} else if proxy := strings.TrimSpace(d.Proxy); proxy != "" {
		p.Proxy = proxy
	}
	if p.Proxy != "" && !jev.ValidURL(p.Proxy, true) {
		return p, "invalid_jev_proxy"
	}
	// Draft tests and saves must never forward an existing key to a new destination.
	if key := strings.TrimSpace(d.APIKey); key != "" {
		p.APIKey = key
	} else if old.ID != "" && (p.BaseURL != old.BaseURL || p.Proxy != old.Proxy) {
		return p, "jev_key_required_for_route"
	}
	if !jev.ValidKey(p.APIKey) {
		return p, "invalid_jev_key"
	}
	return p, ""
}

func (a *aegissAPI) jevInstances(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var d jevDraft
	listing := r.Pattern == "POST /api/v1/approvals/jev/models"
	test := listing || r.Pattern == "POST /api/v1/approvals/jev/test"
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		if !aegissDecodeLimit(w, r, &d, 32<<10) {
			return
		}
	}
	if test && strings.TrimSpace(d.Name) == "" {
		d.Name = "Preview"
	}
	if !test {
		d.ID = r.PathValue("id")
	}
	if r.Method == http.MethodDelete {
		d.Revision, _ = strconv.Atoi(strings.Trim(r.Header.Get("If-Match"), `"`))
	}
	// Serialize file changes with reviewer selection. A slow provider test
	// works on its own snapshot and never holds the configuration lock.
	le := a.live
	le.jevMu.Lock()
	p, ok := a.editJevLocked(w, r, d, test)
	le.jevMu.Unlock()
	if !ok || !test {
		return
	}
	var elapsed time.Duration
	var reply string
	var answer jev.Answer
	var err error
	if listing {
		var names []string
		names, err = instanceConfig(p).ListModels(r.Context())
		if err == nil {
			safe := []string{}
			for _, name := range names {
				if len(name) <= 256 && !strings.Contains(name, p.APIKey) && strings.IndexFunc(name, unicode.IsControl) < 0 && !slices.Contains(safe, name) {
					safe = append(safe, name)
				}
				if len(safe) >= 500 {
					break
				}
			}
			aegissJSON(w, 200, map[string]any{"models": safe})
			return
		}
	} else {
		elapsed, reply, answer, err = instanceConfig(p).Probe(r.Context())
	}
	if err != nil {
		code := "jev_test_failed"
		if listing {
			code = "jev_models_failed"
		}
		var upstream *jev.HTTPError
		if errors.As(err, &upstream) {
			switch upstream.Status {
			case 401, 403:
				code = "jev_auth_failed"
			case 404:
				code = "jev_endpoint_missing"
			case 429:
				code = "jev_rate_limited"
			}
		} else if errors.Is(err, context.DeadlineExceeded) {
			code = "jev_timeout"
		}
		aegissError(w, http.StatusBadGateway, code)
		return
	}
	aegissJSON(w, 200, map[string]any{"latency_ms": elapsed.Milliseconds(), "model": p.Model, "reply": reply, "choice": answer.Choice, "confidence": answer.Confidence, "probabilities": map[string]float64{"allow": answer.Probabilities["allow"], "ask": answer.Probabilities["ask"], "deny": answer.Probabilities["deny"]}})
}

func (a *aegissAPI) editJevLocked(w http.ResponseWriter, r *http.Request, d jevDraft, test bool) (settings.JevInstance, bool) {
	var empty settings.JevInstance
	items, err := a.live.jevFile.LoadJev()
	if err != nil {
		aegissError(w, 503, "jev_storage_unavailable")
		return empty, false
	}
	if r.Method == http.MethodGet {
		jevList(w, items)
		return empty, false
	}
	old := empty
	i := jevIndex(items, d.ID)
	if d.ID != "" {
		if i < 0 {
			aegissError(w, 404, "jev_missing")
			return empty, false
		}
		old = items[i]
		if old.Revision != d.Revision {
			aegissError(w, 409, "jev_changed")
			return empty, false
		}
	}
	if r.Method == http.MethodDelete {
		cfg, err := a.live.Coordinator().Config(r.Context())
		if err != nil {
			aegissStoreError(w, err)
			return empty, false
		}
		if cfg.Judge.JevID == d.ID {
			aegissError(w, 409, "jev_in_use")
			return empty, false
		}
		items = slices.Delete(items, i, i+1)
	} else {
		p, code := d.resolve(old)
		if code != "" {
			aegissError(w, 400, code)
			return empty, false
		}
		if test {
			return p, true
		}
		for _, item := range items {
			if item.ID != p.ID && strings.EqualFold(item.Name, p.Name) {
				aegissError(w, 409, "jev_duplicate")
				return empty, false
			}
		}
		p.Revision++
		if i < 0 {
			p.ID = rand.Text()
			items = append(items, p)
		} else {
			items[i] = p
		}
	}
	if err := a.live.jevFile.SaveJev(items); err != nil {
		aegissError(w, 503, "jev_storage_unavailable")
		return empty, false
	}
	jevList(w, items)
	return empty, false
}
