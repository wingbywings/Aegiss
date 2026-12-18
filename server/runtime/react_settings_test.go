package runtimeapi

import (
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"testing"
)

func TestSandboxClearRestoresHostDefaults(t *testing.T) {
	original := sandbox.Config{Mode: sandbox.ModeLocal, Image: "host-image", Network: "host-network"}
	m, err := sandbox.New(original)
	if err != nil {
		t.Fatal(err)
	}
	custom, clear := "custom", ""
	m.ApplyOverrides(sandbox.RuntimeOverrides{Image: &custom, Network: &custom})
	m.ApplyOverrides(sandbox.RuntimeOverrides{Image: &clear})
	if got := m.Config(); got.Image != original.Image || got.Network != custom {
		t.Fatal("partial clear lost network")
	}
	m.ApplyOverrides(sandbox.RuntimeOverrides{Network: &clear})
	if m.Config().Network != original.Network {
		t.Fatal("network default not restored")
	}
}
