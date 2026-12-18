package report

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var priceAmount = regexp.MustCompile(`[$€£¥￥]\s*[0-9]`)

// Research pages often split plan names and prices across adjacent table
// cells. Keep nearby visible text together, without following any links.
func ResearchPage(src Source, body []byte) (Page, error) {
	return researchPage(src, body, false)
}

// A directly supplied page is identified by URL. Its hostname need not
// occur in the visible text. Preserve pricing details beyond the introduction.
func LinkedPage(src Source, body []byte) (Page, error) {
	return researchPage(src, body, true)
}

func researchPage(src Source, body []byte, linked bool) (Page, error) {
	if !utf8.Valid(body) {
		return Page{}, ErrSource
	}
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return Page{}, ErrSource
	}
	var text strings.Builder
	var comparison string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			text.WriteString(n.Data)
			text.WriteByte(' ')
			return
		}
		row := n.Type == html.ElementNode && n.Data == "tr"
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "template", "nav", "aside", "footer", "form", "head", "iframe", "button", "header":
				return
			}
			var label string
			for _, a := range n.Attr {
				if a.Key == "hidden" || a.Key == "aria-hidden" && a.Val == "true" {
					return
				}
				if a.Key == "aria-label" {
					label = a.Val
				}
				if a.Key == "role" && a.Val == "row" || a.Key == "class" && strings.Contains(a.Val, "grid-cols-") {
					row = true
				}
			}
			// Comparison matrices commonly render ticks as SVG icons.
			// Keep the accessible Boolean value, never the SVG contents.
			if n.Data == "svg" {
				if slices.Contains([]string{"yes", "no", "是", "否"}, strings.ToLower(label)) {
					text.WriteString(label + " ")
				}
				return
			}
		}
		start := text.Len()
		cells := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if row && c.Type == html.ElementNode {
				if cells > 0 {
					text.WriteString("| ")
				}
				cells++
			}
			walk(c)
		}
		if cells >= 2 {
			text.WriteString(" / ")
		}
		if linked && comparison == "" && text.Len()-start >= 80 && text.Len()-start <= 1800 {
			block := text.String()[start:]
			if strings.Count(block, " / ") >= 3 && (strings.Contains(block, "| Yes ") || strings.Contains(block, "| No ")) {
				comparison = strings.Join(strings.Fields(block), " ")
			}
		}
	}
	// Prefer article text over navigation or sidebars.
	var main, article *html.Node
	for n := range root.Descendants() {
		if n.Type == html.ElementNode {
			if n.Data == "article" && article == nil {
				article = n
			}
			if n.Data == "main" && main == nil {
				main = n
			}
		}
	}
	if main != nil {
		root = main
	} else if article != nil {
		root = article
	}
	walk(root)
	clean := strings.Join(strings.Fields(text.String()), " ")
	if len(clean) < 100 || strings.ContainsRune(clean, 0) {
		return Page{}, ErrSource
	}
	terms := strings.Fields(strings.ToLower(src.Label))
	lower := strings.ToLower(clean)
	start := -1
	for _, term := range terms {
		if len(term) < 3 {
			continue
		}
		if at := strings.Index(lower, term); at >= 0 {
			start = at
			break
		}
	}
	if linked {
		start = 0
	} else if start < 0 {
		return Page{}, ErrSource
	}
	// Bound the prompt independently of the network byte limit.
	start = max(0, start-120)
	end := min(len(clean), start+2200)
	cuts := []string{strings.ToValidUTF8(clean[start:end], "")}
	if comparison != "" && !strings.Contains(cuts[0], comparison) {
		cuts = append(cuts, comparison)
	}
	if loc := priceAmount.FindStringIndex(clean[end:]); loc != nil {
		pos := end + loc[0]
		cuts = append(cuts, strings.ToValidUTF8(clean[max(end, pos-180):min(len(clean), pos+580)], ""))
	}
	if linked && end < len(clean) {
		// ASCII-only folding keeps byte offsets stable for multilingual pages.
		tail := strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 'a' - 'A'
			}
			return r
		}, clean[end:])
		for _, term := range []string{"free and open source", "bring your own", "subscription", "under mit", "pricing", "per month", "月付", "订阅", "免费", "open source"} {
			if i := strings.Index(tail, term); i >= 0 && len(cuts) < 6 {
				if slices.ContainsFunc(cuts, func(cut string) bool { return strings.Contains(strings.ToLower(cut), term) }) {
					continue
				}
				cuts = append(cuts, strings.ToValidUTF8(clean[end+max(0, i-160):min(len(clean), end+i+400)], ""))
			}
		}
	}
	return Page{Source: src, SHA: fmt.Sprintf("%x", sha256.Sum256(body)), Retrieved: time.Now().UTC(), Passages: cuts}, nil
}
