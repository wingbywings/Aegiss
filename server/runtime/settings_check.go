package runtimeapi

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/websearch"
)

// Checks only installed connectors. Never accept a destination, command,
// database query or credential in the test request, or return response data.
func (a *aegissAPI) checkResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Group string `json:"group"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	switch req.Group {
	case "NETWORK":
		if strings.TrimSpace(a.engine.GlobalProxy.ProxyURL) == "" {
			aegissError(w, 422, "proxy_not_configured")
			return
		}
		if err := egressproxy.Check(ctx, a.engine.GlobalProxy); err != nil {
			log.Printf("[settings-check] %s check failed: %v", req.Group, err)
			aegissError(w, 422, egressproxy.Reason(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "WEBSEARCH":
		if a.engine.WebSearch == nil || !a.engine.WebSearch.Enabled() {
			aegissError(w, 422, "websearch_disabled")
			return
		}
		if _, err := a.engine.WebSearch.Search(ctx, websearch.Query{Query: "Aegiss", Limit: 1}); err != nil {
			log.Printf("[settings-check] %s check failed: %v", req.Group, err)
			aegissError(w, 422, websearch.Reason(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "WEBSEARCH_TAVILY", "WEBSEARCH_BRAVE", "WEBSEARCH_SERPER", "WEBSEARCH_SEARXNG":
		if a.engine.WebSearch == nil {
			aegissError(w, 422, "websearch_disabled")
			return
		}
		provider := strings.ToLower(strings.TrimPrefix(req.Group, "WEBSEARCH_"))
		if _, err := a.engine.WebSearch.SearchWithProvider(ctx, provider, websearch.Query{Query: "Aegiss", Limit: 1}); err != nil {
			log.Printf("[settings-check] %s check failed: %v", req.Group, err)
			aegissError(w, 422, websearch.Reason(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if (req.Group == "EMBEDDING" || req.Group == "EMBEDDING_STANDBY") && a.engine.Memory != nil {
		for _, p := range a.engine.Memory.Profiles {
			if (p == a.embeddingSource) != (req.Group == "EMBEDDING") {
				continue
			}
			if _, err := p.Embed(ctx, "Aegiss connection test"); err != nil {
				aegissError(w, 422, resource.EmbeddingReason(err))
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	aegissError(w, 422, "resource_unavailable")
}
