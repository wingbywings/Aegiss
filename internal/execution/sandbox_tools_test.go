package execution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

func TestSandboxFileToolsWithLibrary(t *testing.T) {
	dataDir := t.TempDir()
	workDir := filepath.Join(dataDir, "tasks", "1")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	libRoot, err := sandbox.SyncDomainLibraryMirror(dataDir, 3, []sandbox.MirrorArtifact{
		{ID: 99, Name: "guide.md", Version: 1, Kind: "material", SourcePath: "guide.md", Digest: "abc123", Content: []byte("shared domain guide")},
	})
	if err != nil {
		t.Fatal(err)
	}

	tools := WrapSandboxFileToolsWithLibrary(actool.DefaultTools(), workDir, "", libRoot)
	var readTool, writeTool actool.CoreTool
	for _, tool := range tools {
		switch tool.Name() {
		case "Read":
			readTool = tool
		case "Write":
			writeTool = tool
		}
	}
	if readTool == nil || writeTool == nil {
		t.Fatal("missing Read or Write tool")
	}

	// Read from /library/latest/guide.md must succeed and record artifact:99 receipt.
	rec := &toolreceipt.Result{}
	ctx := toolreceipt.Capture(context.Background(), rec)
	in, _ := json.Marshal(map[string]any{"file_path": "/library/latest/guide.md"})
	res, err := readTool.Call(ctx, in, &actool.ToolContext{WorkingDir: workDir})
	if err != nil || res.IsError {
		t.Fatalf("expected library read to succeed, err=%v res=%v", err, res.Flatten())
	}
	if rec.Target != "artifact:99" || rec.Digest != "abc123" {
		t.Fatalf("expected receipt target=artifact:99 digest=abc123, got target=%q digest=%q", rec.Target, rec.Digest)
	}

	// Write to /library/latest/guide.md must be rejected.
	win, _ := json.Marshal(map[string]any{"file_path": "/library/latest/guide.md", "content": "hacked"})
	wres, err := writeTool.Call(context.Background(), win, &actool.ToolContext{WorkingDir: workDir})
	if err != nil || !wres.IsError {
		t.Fatalf("expected library write to be rejected, err=%v res=%v", err, wres.Flatten())
	}
}
