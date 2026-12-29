// Package skills bundles reviewed documentation with the Aegiss binary.
package skills

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"sync"

	"github.com/wingbywings/Aegiss/internal/resource"
)

//go:embed playwright-cli/SKILL.md playwright-cli/aegiss.json playwright-cli/references/*.md bitget-wallet/SKILL.md bitget-wallet/aegiss.json tether-wdk/SKILL.md tether-wdk/aegiss.json polymarket/SKILL.md polymarket/aegiss.json kalshi/SKILL.md kalshi/aegiss.json prediction-arbitrage/SKILL.md prediction-arbitrage/aegiss.json
var files embed.FS

type Package struct {
	Manifest resource.SkillManifest
	SHA256   string
	Guidance string
	Archive  []byte
}

const (
	PlaywrightName          = "playwright-cli"
	BitgetWalletName        = "bitget-wallet"
	TetherWDKName           = "tether-wdk"
	PolymarketName          = "polymarket"
	KalshiName              = "kalshi"
	PredictionArbitrageName = "prediction-arbitrage"
)

// Only explicitly reviewed versions can be upgraded in place. An older
// binary must never replace a newer package or a user-installed namesake.
type Builtin struct {
	Package
	UpgradeFrom  []string
	DefaultRoles []string
	DefaultState string // "enabled" when empty; set "revoked" to install disabled by default.
}

var catalog = sync.OnceValues(func() ([]Builtin, error) {
	entries := []Builtin{}
	seen := map[string]bool{}
	for _, spec := range []struct {
		name            string
		upgrades, roles []string
		defaultState    string
	}{
		{PlaywrightName, []string{"1", "2", "3"}, []string{"worker"}, "enabled"},
		{BitgetWalletName, []string{"1", "2"}, nil, "revoked"},
		{TetherWDKName, []string{"1", "2", "3"}, nil, "revoked"},
		{PolymarketName, []string{"1", "2", "3", "4"}, nil, "revoked"},
		{KalshiName, []string{"1", "2"}, nil, "revoked"},
		{PredictionArbitrageName, []string{"1", "2", "3"}, nil, "revoked"},
	} {
		if seen[spec.name] {
			return nil, resource.ErrSkillPackage
		}
		seen[spec.name] = true
		pkg, err := buildPackage(spec.name)
		if err != nil {
			return nil, fmt.Errorf("builtin %s: %w", spec.name, err)
		}
		entries = append(entries, Builtin{pkg, spec.upgrades, spec.roles, spec.defaultState})
	}
	return entries, nil
})

// Catalog returns the shared read-only packages in stable installation order.
func Catalog() ([]Builtin, error) { return catalog() }

func Lookup(name string) (Package, bool) {
	entries, err := Catalog()
	if err == nil {
		for _, entry := range entries {
			if entry.Manifest.Name == name {
				return entry.Package, true
			}
		}
	}
	return Package{}, false
}

// Sorted paths, no timestamps and no compression preserve task pins.
func buildPackage(name string) (Package, error) {
	root, err := fs.Sub(files, name)
	if err != nil {
		return Package{}, err
	}
	var body bytes.Buffer
	w := zip.NewWriter(&body)
	err = fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		dst, err := w.CreateHeader(&zip.FileHeader{Name: path, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = dst.Write(data)
		return err
	})
	if err != nil {
		return Package{}, err
	}
	if err := w.Close(); err != nil {
		return Package{}, err
	}
	raw := body.Bytes()
	manifest, err := resource.InspectSkill(raw)
	if err != nil {
		return Package{}, err
	}
	if manifest.Name != name || manifest.Version == "" || len(manifest.CheckDependencies(true)) != 0 {
		return Package{}, resource.ErrSkillPackage
	}
	guidance, err := resource.SkillGuidance(raw)
	if err != nil {
		return Package{}, err
	}
	return Package{Manifest: manifest, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Guidance: guidance, Archive: raw}, nil
}
