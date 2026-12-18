package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicCatalog(t *testing.T) {
	dir := t.TempDir()
	a, b := Source{"Alpha", "https://alpha.example/start"}, Source{"Beta", "https://beta.example/doc"}
	put := func(src []Source) {
		raw, _ := json.Marshal(map[string][]Source{"1": src})
		if err := os.WriteFile(filepath.Join(dir, "public-sources.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pair := []Source{a, b}
	put(pair)
	if !Allowed(dir, 1, pair) || Allowed(dir, 2, pair) || Allowed(dir, 1, []Source{a, a}) || Allowed(dir, 1, []Source{a, {"Beta", b.URL + "/other"}}) {
		t.Fatal("scope or URL check failed")
	}
	put([]Source{a})
	if Allowed(dir, 1, pair) {
		t.Fatal("revocation ignored")
	}
	for _, address := range []string{"http://alpha.example", "https://alpha.example/path?token=x", "https://user:pass@alpha.example", "https://alpha.example:8080"} {
		put([]Source{{"Alpha", address}, b})
		if _, err := Catalog(dir, 1); err == nil {
			t.Fatal("accepted unsafe address")
		}
	}
}
func TestSourceComparisonProof(t *testing.T) {
	sources := []Source{{"Alpha", "https://alpha.example"}, {"Beta", "https://beta.example"}}
	files := map[string][]byte{}
	put := func(k string, v any) { files[k], _ = json.Marshal(v) }
	put("brief.json", Brief{"Compare Alpha and Beta", []string{"What can Alpha do?", "How is Beta used?"}})
	var pages []Page
	row := Finding{"Scheduled tasks", "Owner approval", "Daily digest", []int{1, 2}}
	for i, s := range sources {
		p, err := Extract(s, []byte("<html><script>private script hidden</script><p>"+s.Label+" lets users choose how they receive daily digests.</p><div>Owners can require confirmation before any message is sent.</div><p>There are additional configuration options for owners.</p></html>"))
		if err != nil || len(p.Passages) != 3 || strings.Contains(strings.Join(p.Passages, " "), "hidden") {
			t.Fatalf("content extraction %v", err)
		}
		pages = append(pages, p)
		put(SourceFile(i), p)
		put(NoteFile(i), row)
	}
	sum := Summary{"Alpha and Beta both support scheduling.", "Check approval requirements before choosing.", "No benchmarks were run."}
	put("summary.json", sum)
	audit := Audit{"Reviewed every cited passage.", []Finding{row, row}, sum}
	put("audit.json", audit)
	files[Output] = []byte(Render(pages, audit))
	if gap := Check(sources, files); gap != "" {
		t.Fatal(gap)
	}
	files[Output] = append(files[Output], '!')
	if gap := Check(sources, files); gap != "report_delivery_mismatch" {
		t.Fatal("accepted changed report")
	}
	audit.Rows[0].Evidence = []int{1, 3}
	put("audit.json", audit)
	if gap := Check(sources, files); gap != "report_invalid_audit" {
		t.Fatal("accepted uncited passage")
	}
	row.Evidence = []int{1, 99}
	put(NoteFile(0), row)
	if gap := Check(sources, files); gap != "report_invalid_citation" {
		t.Fatal("accepted fabricated citation")
	}
}
