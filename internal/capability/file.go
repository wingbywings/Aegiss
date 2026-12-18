// Package capability declares versioned contracts available to the runtime.
package capability

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const FileMaxBytes = 16 << 20

// Ref identifies an immutable contract rather than the currently installed build.
type Ref struct {
	Version string `json:"version"`
	Digest  string `json:"sha256"`
}

type FileContract struct {
	Name       string `json:"name"`
	MinInputs  int    `json:"min_inputs"`
	MaxInputs  int    `json:"max_inputs"`
	Outputs    int    `json:"outputs"`
	Parameter  string `json:"parameter,omitempty"`
	InputBytes int    `json:"input_limit_bytes"`
	Summary    string `json:"summary"`
}

type FileCapability struct {
	Ref
	FileContract
}

var fileContracts = [...]FileCapability{
	fileManifest(FileContract{Name: "write_text", Outputs: 1, Parameter: "text", InputBytes: FileMaxBytes, Summary: "generate text from the supplied value"}),
	fileManifest(FileContract{Name: "copy", MinInputs: 1, MaxInputs: 1, Outputs: 1, InputBytes: FileMaxBytes, Summary: "copy one supplied file"}),
	fileManifest(FileContract{Name: "concat", MinInputs: 1, MaxInputs: 16, Outputs: 1, InputBytes: FileMaxBytes, Summary: "join the supplied files in order"}),
	fileManifest(FileContract{Name: "normalize_orders", MinInputs: 1, MaxInputs: 1, Outputs: 1, InputBytes: FileMaxBytes, Summary: "normalize order CSV headers 订单号 or 订单编号 to order_id and 金额 or 订单金额 to amount, preserving column order"}),
	fileManifest(FileContract{Name: "merge_csv", MinInputs: 2, MaxInputs: 16, Outputs: 2, Parameter: "column", InputBytes: FileMaxBytes, Summary: "merge by key and return merged CSV followed by conflicts CSV"}),
	fileManifest(FileContract{Name: "market_report", MinInputs: 1, MaxInputs: 1, Outputs: 1, InputBytes: FileMaxBytes, Summary: "score a frozen binary market snapshot"}),
	fileManifest(FileContract{Name: "market_settlement", MinInputs: 2, MaxInputs: 2, Outputs: 1, InputBytes: FileMaxBytes, Summary: "score frozen forecasts against a separate settlement snapshot"}),
}

func fileManifest(contract FileContract) FileCapability {
	const version = "1"
	body, _ := json.Marshal(struct {
		Version string
		FileContract
	}{version, contract})
	digest := sha256.Sum256(body)
	return FileCapability{Ref: Ref{Version: version, Digest: hex.EncodeToString(digest[:])}, FileContract: contract}
}

// File resolves the original file protocol when ref is nil, including steps
// stored before the catalog was introduced. New plans store the complete ref.
func File(name string, ref *Ref) (FileCapability, bool) {
	for _, manifest := range fileContracts {
		if manifest.Name != name {
			continue
		}
		return manifest, ref == nil || manifest.Ref == *ref
	}
	return FileCapability{}, false
}

func Files() []FileCapability {
	return append([]FileCapability{}, fileContracts[:]...)
}

func FileInstructions() string {
	var out strings.Builder
	for _, contract := range fileContracts {
		fmt.Fprintf(&out, "\n- %s: %s (%d to %d inputs, %d outputs)", contract.Name, contract.Summary, contract.MinInputs, contract.MaxInputs, contract.Outputs)
		if contract.Parameter != "" {
			out.WriteString("; parameter ")
			out.WriteString(contract.Parameter)
		}
	}
	return out.String()
}
