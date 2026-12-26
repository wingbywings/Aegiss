package runstore

import "testing"

func TestResearchURLMatchRedirectAndSlash(t *testing.T) {
	frozen := "https://www.polymarket.com"
	request := researchURLKeys("https://www.polymarket.com")[0]
	final := researchURLKeys("https://polymarket.com/")[0]
	if !researchReceiptMatchesURL(frozen, final, request) {
		t.Fatal("requested frozen URL should match after redirect")
	}
	if !researchReceiptMatchesURL(frozen, final, "") {
		t.Fatal("legacy receipt with only the final URL should still match www and slash variants")
	}
	if researchReceiptMatchesURL(frozen, researchURLKeys("https://gamma-api.polymarket.com/markets")[0], "") {
		t.Fatal("API path must not match the homepage source")
	}
	if researchReceiptMatchesURL("https://example.org/p1", researchURLKeys("https://example.org/p2")[0], "") {
		t.Fatal("different paths must stay distinct")
	}
	if !researchURLsEquivalent("https://www.polymarket.com", "https://polymarket.com/") {
		t.Fatal("www and redirected homepage should be equivalent")
	}
}

func TestResearchSameSiteAndToolMatching(t *testing.T) {
	statusOK := 200
	status429 := 429
	kalshiAPI := researchURLKeys("https://external-api-read.kalshi.com/trade-api/v2/series/KXBTCD")[0]
	evilAPI := researchURLKeys("https://evilkalshi.com/trade-api/v2/series/KXBTCD")[0]
	if !researchReceiptSameSite("https://kalshi.com", kalshiAPI, "") {
		t.Fatal("expected subdomain API to match kalshi.com")
	}
	if researchReceiptSameSite("https://kalshi.com", evilAPI, "") {
		t.Fatal("spoofed domain must not match kalshi.com")
	}

	webSrc := ResearchSourceRef{ID: "s2", URL: "https://kalshi.com", Kind: ResearchSourceKindWebpage, Required: true}
	if !researchReceiptMatchesSource(webSrc, "kalshi_market", kalshiAPI, "", &statusOK) {
		t.Fatal("trusted kalshi_market 200 should satisfy kalshi.com webpage source")
	}
	if researchReceiptMatchesSource(webSrc, "kalshi_market", kalshiAPI, "", &status429) {
		t.Fatal("429 receipt must not satisfy source")
	}
	if researchReceiptMatchesSource(webSrc, "Bash", kalshiAPI, "", &statusOK) {
		t.Fatal("untrusted Bash tool must not satisfy webpage source")
	}

	toolSrc := ResearchSourceRef{ID: "s3", Tool: "kalshi_market", Kind: ResearchSourceKindTool, Required: true}
	if !researchReceiptMatchesSource(toolSrc, "kalshi_market", "", "", nil) {
		t.Fatal("matching tool receipt should satisfy tool source")
	}
	if researchReceiptMatchesSource(toolSrc, "polymarket_market", "", "", &statusOK) {
		t.Fatal("different tool must not satisfy tool source")
	}

	refSrc := ResearchSourceRef{ID: "s4", URL: "https://kalshi.com", Kind: ResearchSourceKindReference, Required: false}
	if refSrc.NeedsCheck() || !researchReceiptMatchesSource(refSrc, "Bash", "", "", nil) {
		t.Fatal("reference source should never require check")
	}

	got := matchResearchSourceForReceipt([]ResearchSourceRef{webSrc, toolSrc, refSrc}, "kalshi_market", kalshiAPI, "", &statusOK)
	if got != "s3" {
		t.Fatalf("expected tool match s3 first, got %q", got)
	}
	gotSite := matchResearchSourceForReceipt([]ResearchSourceRef{webSrc, refSrc}, "kalshi_market", kalshiAPI, "", &statusOK)
	if gotSite != "s2" {
		t.Fatalf("expected same-site match s2, got %q", gotSite)
	}
}
