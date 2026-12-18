// Package report handles opt-in comparisons against project-approved public pages.
// Only a local administrator supplies endpoints. Models cannot choose hosts,
// redirects, paths, query strings or request headers.
package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type Source struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

var ErrSource = errors.New("public_source_unavailable")

func Catalog(dir string, project int64) ([]Source, error) {
	items := []Source{}
	f, err := os.Open(filepath.Join(dir, "public-sources.json"))
	if os.IsNotExist(err) {
		return items, nil
	}
	if err != nil {
		return nil, ErrSource
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 65537))
	var cfg map[string][]Source
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &cfg) != nil {
		return nil, ErrSource
	}
	for _, s := range cfg[strconv.FormatInt(project, 10)] {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Port() != "" || len(s.URL) > 500 || strings.ContainsAny(s.URL, "()<> \t\n") || strings.TrimSpace(s.Label) == "" || len(s.Label) > 80 || strings.ContainsAny(s.Label, "[]|\n\r<>") {
			return nil, ErrSource
		}
		items = append(items, s)
	}
	return items, nil
}

func Allowed(dir string, project int64, requested []Source) bool {
	if len(requested) < 2 || len(requested) > 6 {
		return false
	}
	available, err := Catalog(dir, project)
	if err != nil {
		return false
	}
	names, urls := map[string]bool{}, map[string]bool{}
	for _, s := range requested {
		if !slices.Contains(available, s) || names[s.Label] || urls[s.URL] {
			return false
		}
		names[s.Label], urls[s.URL] = true, true
	}
	return true
}

type Page struct {
	Source
	SHA       string    `json:"html_sha256"`
	Retrieved time.Time `json:"retrieved"`
	Passages  []string  `json:"passages"`
}

// Keep bounded blocks around product mentions. Never execute site scripts,
// follow links, or copy hidden form values, markup or tracking URLs.
func Extract(src Source, body []byte) (Page, error) {
	page := Page{Source: src, SHA: fmt.Sprintf("%x", sha256.Sum256(body)), Retrieved: time.Now().UTC()}
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil || !utf8.Valid(body) {
		return Page{}, ErrSource
	}
	var lines []string
	var b strings.Builder
	seen := map[string]bool{}
	flush := func() {
		line := strings.Join(strings.Fields(b.String()), " ")
		b.Reset()
		if len(line) >= 36 && len(line) <= 1200 && !seen[line] {
			seen[line] = true
			lines = append(lines, line)
		}
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "svg", "noscript", "template", "nav", "aside", "footer", "form", "head", "iframe":
				return
			case "p", "li", "div", "section", "br", "article", "tr", "h1", "h2", "h3", "h4":
				flush()
				defer flush()
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(root)
	flush()
	near := make([]bool, len(lines))
	for i, line := range lines {
		if strings.Contains(strings.ToLower(line), strings.ToLower(src.Label)) {
			for j := max(i-1, 0); j < min(i+5, len(lines)); j++ {
				near[j] = true
			}
		}
	}
	total := 0
	for i, line := range lines {
		if near[i] && total+len(line) <= 8500 && len(page.Passages) < 36 {
			page.Passages = append(page.Passages, line)
			total += len(line)
		}
	}
	if len(page.Passages) < 2 || !strings.Contains(strings.ToLower(strings.Join(page.Passages, " ")), strings.ToLower(src.Label)) {
		return Page{}, ErrSource
	}
	return page, nil
}
