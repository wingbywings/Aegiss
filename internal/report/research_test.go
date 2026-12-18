package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResearchIsProjectScoped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "public-sources.json"), []byte(`{"1":[{"label":"Alpha","url":"https://a.example.org"}],"2":[{"label":"Beta","url":"https://b.example.org"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := Catalog(dir, 1)
	if err != nil || len(entries) != 1 || entries[0].Label != "Alpha" {
		t.Fatal(entries, err)
	}
	page, err := ResearchPage(entries[0], []byte(`<main><section>Alpha monthly payment plans include enough capacity for larger teams and individuals. Individual plans start at <b>$30</b>.</section><article>Overview</article><script>SECRET</script><form>SECRET</form><span hidden>SECRET</span></main>`))
	if err != nil || strings.Contains(strings.Join(page.Passages, ""), "SECRET") || !strings.Contains(page.Passages[0], "$30") {
		t.Fatal(page, err)
	}
}

func TestLinkedPageKeepsLateEvidence(t *testing.T) {
	src := Source{Label: "example.org", URL: "https://example.org"}
	page, err := LinkedPage(src, []byte("<main>Example product "+strings.Repeat("feature ", 310)+"<script>secret</script> $ shell "+strings.Repeat("other ", 175)+"Bring your own subscription. Free and open source. $25 monthly.</main>"))
	text := strings.Join(page.Passages, " ")
	if err != nil || strings.Contains(text, "secret") || strings.Contains(text, "$ shell") || !strings.Contains(text, "$25 monthly") || !strings.Contains(text, "own subscription") {
		t.Fatal(err, page)
	}
}

func TestLinkedPageKeepsComparisonColumns(t *testing.T) {
	body := "<main>" + strings.Repeat("intro ", 400) + `<section>
 <div class="grid grid-cols-3"><div>Feature</div><div>Product A</div><div>Product B</div></div>
 <div class="grid grid-cols-3"><div>Remote</div><div><svg aria-label="No"></svg></div><div>Yes</div></div>
 <div class="grid grid-cols-3"><div>Integrations</div><div><svg aria-label="Yes">private</svg></div><div>Partial</div></div>
 </section></main>`
	p, err := LinkedPage(Source{Label: "example.org", URL: "https://example.org"}, []byte(body))
	if err != nil || len(p.Passages) < 2 || !strings.Contains(p.Passages[1], "Feature | Product A | Product B /") || !strings.Contains(p.Passages[1], "Integrations | Yes | Partial") || strings.Contains(p.Passages[1], "private") {
		t.Fatal(err, p.Passages)
	}
}
