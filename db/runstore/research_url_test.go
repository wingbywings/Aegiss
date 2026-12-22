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
