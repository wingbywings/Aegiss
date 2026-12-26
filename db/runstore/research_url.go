package runstore

import (
	"net"
	"net/url"
	"strings"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// researchURLKeys returns ledger targets that identify the same public page.
// Host case, default ports, empty versus slash paths, trailing slashes and a
// leading www label are treated as the same source. Different paths stay distinct.
func researchURLKeys(raw string) []string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	seen := map[string]bool{}
	var keys []string
	add := func(v *url.URL) {
		key := toolreceipt.URLTarget(v)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		keys = append(keys, key)
	}
	add(u)
	scheme := strings.ToLower(u.Scheme)
	for _, host := range researchHostVariants(u.Host) {
		for _, path := range researchPathVariants(u.Path) {
			v := *u
			v.Scheme = scheme
			v.Host = host
			v.Path = path
			v.Fragment = ""
			v.User = nil
			add(&v)
		}
	}
	return keys
}

func researchHostVariants(host string) []string {
	host = strings.ToLower(host)
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = host, ""
	}
	names := []string{name}
	if strings.HasPrefix(name, "www.") && strings.Count(name, ".") >= 2 {
		names = append(names, strings.TrimPrefix(name, "www."))
	} else if name != "" && !strings.HasPrefix(name, "www.") {
		names = append(names, "www."+name)
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if port != "" {
			out = append(out, net.JoinHostPort(n, port))
			continue
		}
		out = append(out, n)
	}
	return out
}

func researchPathVariants(path string) []string {
	if path == "" || path == "/" {
		return []string{"", "/"}
	}
	if strings.HasSuffix(path, "/") {
		return []string{path, strings.TrimSuffix(path, "/")}
	}
	return []string{path, path + "/"}
}

func researchReceiptMatchesURL(declared, finalTarget, requestTarget string) bool {
	if declared == "" {
		return false
	}
	for _, key := range researchURLKeys(declared) {
		if key == finalTarget || requestTarget != "" && key == requestTarget {
			return true
		}
	}
	return false
}

func researchURLsEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	left := map[string]bool{}
	for _, key := range researchURLKeys(a) {
		left[key] = true
	}
	for _, key := range researchURLKeys(b) {
		if left[key] {
			return true
		}
	}
	return false
}

func matchResearchSource(sources []ResearchSourceRef, finalTarget, requestTarget string) string {
	var exact, loose string
	var exactN, looseN int
	for _, src := range sources {
		if src.URL == "" {
			continue
		}
		if researchReceiptMatchesExactURL(src.URL, finalTarget, requestTarget) {
			exact, exactN = src.ID, exactN+1
			continue
		}
		if researchReceiptMatchesURL(src.URL, finalTarget, requestTarget) {
			loose, looseN = src.ID, looseN+1
		}
	}
	if exactN == 1 {
		return exact
	}
	if exactN == 0 && looseN == 1 {
		return loose
	}
	return ""
}

func researchReceiptMatchesExactURL(declared, finalTarget, requestTarget string) bool {
	u, err := url.Parse(declared)
	if err != nil {
		return false
	}
	key := toolreceipt.URLTarget(u)
	return key == finalTarget || requestTarget != "" && key == requestTarget
}

var trustedResearchAPITools = map[string]bool{
	"kalshi_market":     true,
	"polymarket_market": true,
}

func researchReceiptHost(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if idx := strings.IndexByte(target, '#'); idx >= 0 {
		target = target[:idx]
	}
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return strings.TrimPrefix(host, "www.")
}

func researchReceiptSameSite(declared, finalTarget, requestTarget string) bool {
	u, err := url.Parse(strings.TrimSpace(declared))
	if err != nil || u.Hostname() == "" {
		return false
	}
	rootHost := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	rootHost = strings.TrimPrefix(rootHost, "www.")
	if !strings.Contains(rootHost, ".") {
		return false
	}
	matchesHost := func(target string) bool {
		h := researchReceiptHost(target)
		return h != "" && (h == rootHost || strings.HasSuffix(h, "."+rootHost))
	}
	return matchesHost(finalTarget) || (requestTarget != "" && matchesHost(requestTarget))
}

func researchReceiptMatchesSource(src ResearchSourceRef, tool, finalTarget, requestTarget string, httpStatus *int) bool {
	httpOK := httpStatus == nil || (*httpStatus >= 200 && *httpStatus < 300)
	httpStrictOK := httpStatus != nil && *httpStatus >= 200 && *httpStatus < 300
	switch src.EffectiveKind() {
	case ResearchSourceKindReference:
		return true
	case ResearchSourceKindTool:
		return src.Tool != "" && tool == src.Tool && httpOK
	default:
		if tool == "WebFetch" {
			return httpStrictOK && researchReceiptMatchesURL(src.URL, finalTarget, requestTarget)
		}
		if src.Tool != "" && tool == src.Tool {
			return httpOK
		}
		if trustedResearchAPITools[tool] {
			return httpStrictOK && researchReceiptSameSite(src.URL, finalTarget, requestTarget)
		}
		return false
	}
}

func matchResearchSourceForReceipt(sources []ResearchSourceRef, tool, finalTarget, requestTarget string, httpStatus *int) string {
	if tool == "WebFetch" {
		return matchResearchSource(sources, finalTarget, requestTarget)
	}
	var toolMatch, siteMatch string
	var toolN, siteN int
	for _, src := range sources {
		if src.EffectiveKind() == ResearchSourceKindReference {
			continue
		}
		if src.EffectiveKind() == ResearchSourceKindTool && src.Tool != "" && src.Tool == tool {
			if researchReceiptMatchesSource(src, tool, finalTarget, requestTarget, httpStatus) {
				toolMatch, toolN = src.ID, toolN+1
			}
			continue
		}
		if researchReceiptMatchesSource(src, tool, finalTarget, requestTarget, httpStatus) {
			siteMatch, siteN = src.ID, siteN+1
		}
	}
	if toolN == 1 {
		return toolMatch
	}
	if toolN == 0 && siteN == 1 {
		return siteMatch
	}
	return ""
}
