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
