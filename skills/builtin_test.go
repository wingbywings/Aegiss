package skills

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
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

func TestPredictionArbitrageOptIn(t *testing.T) {
	entries, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range entries {
		if item.Manifest.Name == PredictionArbitrageName {
			if item.DefaultState != "revoked" || len(item.DefaultRoles) > 0 {
				t.Fatal("unexpected grant")
			}
			return
		}
	}
	t.Fatal("missing research skill")
}

func TestBuiltinUpgradeVersionsConsistent(t *testing.T) {
	entries, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	var foundPM, foundKS, foundPA bool
	for _, entry := range entries {
		v, err := strconv.Atoi(entry.Manifest.Version)
		if err != nil || v < 1 {
			t.Fatalf("builtin %s version = %q, want integer >= 1", entry.Manifest.Name, entry.Manifest.Version)
		}
		var want []string
		for i := 1; i < v; i++ {
			want = append(want, strconv.Itoa(i))
		}
		if !reflect.DeepEqual(entry.UpgradeFrom, want) {
			t.Fatalf("builtin %s UpgradeFrom = %v, want %v (version=%d)", entry.Manifest.Name, entry.UpgradeFrom, want, v)
		}
		if entry.Manifest.Name == PolymarketName {
			foundPM = true
			if entry.Manifest.Version != "5" {
				t.Fatalf("polymarket version = %q, want 5", entry.Manifest.Version)
			}
			for _, kw := range []string{"Deposit Wallet", "POLY_1271", "fund_deposit_wallet", "withdraw_deposit_wallet", "polymarket.relayer_api_key", "17 项", "approval_warning"} {
				if !strings.Contains(entry.Guidance, kw) {
					t.Fatalf("polymarket guidance missing %q", kw)
				}
			}
		}
		if entry.Manifest.Name == KalshiName {
			foundKS = true
			if entry.Manifest.Version != "3" {
				t.Fatalf("kalshi version = %q, want 3", entry.Manifest.Version)
			}
			if !strings.Contains(entry.Guidance, "transfer_shard") {
				t.Fatalf("kalshi guidance missing transfer_shard documentation")
			}
		}
		if entry.Manifest.Name == PredictionArbitrageName {
			foundPA = true
			if entry.Manifest.Version != "4" {
				t.Fatalf("prediction-arbitrage version = %q, want 4", entry.Manifest.Version)
			}
			for _, kw := range []string{"feeSchedule", "basis_buffer", "levels[:n]", "0 <= basis_buffer < 1", "lambda st: 0", "transfer_shard", "negRisk"} {
				if !strings.Contains(entry.Guidance, kw) {
					t.Fatalf("prediction-arbitrage guidance missing required guard %q", kw)
				}
			}
			for _, forbidden := range []string{"禁建仓窗口", "黑窗", ">30 分钟"} {
				if strings.Contains(entry.Guidance, forbidden) {
					t.Fatalf("prediction-arbitrage guidance should not contain removed cutoff rule %q", forbidden)
				}
			}
		}
	}
	if !foundPM || !foundKS || !foundPA {
		t.Fatalf("missing builtins: polymarket=%v kalshi=%v prediction-arbitrage=%v", foundPM, foundKS, foundPA)
	}
}
