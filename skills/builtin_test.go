package skills

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/wingbywings/Aegiss/internal/resource"
)

func TestCatalogIncludesPlaywrightAndBitgetWallet(t *testing.T) {
	entries, err := Catalog()
	if err != nil {
		t.Fatalf("Catalog() error = %v", err)
	}
	var foundPW, foundBGW, foundWDK, foundPM, foundKS bool
	for _, entry := range entries {
		if issues := entry.Manifest.CheckDependencies(true); len(issues) != 0 {
			t.Fatalf("builtin %s has dependency issues: %+v", entry.Manifest.Name, issues)
		}
		raw, err := json.Marshal(entry.Manifest)
		if err != nil {
			t.Fatalf("marshal %s manifest: %v", entry.Manifest.Name, err)
		}
		var roundTrip resource.SkillManifest
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("unmarshal %s manifest: %v", entry.Manifest.Name, err)
		}
		if !reflect.DeepEqual(entry.Manifest, roundTrip) {
			t.Fatalf("builtin %s manifest changed after JSON round-trip: %+v != %+v", entry.Manifest.Name, entry.Manifest, roundTrip)
		}
		switch entry.Manifest.Name {
		case PlaywrightName:
			foundPW = true
			if entry.DefaultState != "enabled" {
				t.Fatalf("playwright-cli default state = %q, want enabled", entry.DefaultState)
			}
		case BitgetWalletName:
			foundBGW = true
			if entry.DefaultState != "revoked" {
				t.Fatalf("bitget-wallet default state = %q, want revoked", entry.DefaultState)
			}
			if len(entry.DefaultRoles) != 0 {
				t.Fatalf("bitget-wallet should have no default roles, got %v", entry.DefaultRoles)
			}
		case TetherWDKName:
			foundWDK = true
			if entry.DefaultState != "revoked" {
				t.Fatalf("tether-wdk default state = %q, want revoked", entry.DefaultState)
			}
			if len(entry.DefaultRoles) != 0 {
				t.Fatalf("tether-wdk should have no default roles, got %v", entry.DefaultRoles)
			}
		case PolymarketName:
			foundPM = true
			if entry.DefaultState != "revoked" {
				t.Fatalf("polymarket default state = %q, want revoked", entry.DefaultState)
			}
			if len(entry.DefaultRoles) != 0 {
				t.Fatalf("polymarket should have no default roles, got %v", entry.DefaultRoles)
			}
		case KalshiName:
			foundKS = true
			if entry.DefaultState != "revoked" {
				t.Fatalf("kalshi default state = %q, want revoked", entry.DefaultState)
			}
			if len(entry.DefaultRoles) != 0 {
				t.Fatalf("kalshi should have no default roles, got %v", entry.DefaultRoles)
			}
		}
	}
	if !foundPW || !foundBGW || !foundWDK || !foundPM || !foundKS {
		t.Fatalf("missing builtins: playwright=%v bitget-wallet=%v tether-wdk=%v polymarket=%v kalshi=%v", foundPW, foundBGW, foundWDK, foundPM, foundKS)
	}
}
