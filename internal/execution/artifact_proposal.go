package execution

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/artifactgit"
)

func ProposalFile(root, rel string) ([]byte, error) {
	if root == "" || rel == "" || rel == "." || !fs.ValidPath(rel) || strings.Contains(rel, "\\") {
		return nil, db.ErrArtifactKind
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, db.ErrArtifactKind
		}
		return nil, err
	}
	defer dir.Close()
	var leafInfo os.FileInfo
	for part := rel; part != "."; part = path.Dir(part) {
		info, e := dir.Lstat(part)
		if e != nil {
			if os.IsNotExist(e) {
				return nil, db.ErrArtifactKind
			}
			return nil, e
		}
		if strings.HasPrefix(path.Base(part), ".") || info.Mode()&os.ModeSymlink != 0 || (part == rel && !info.Mode().IsRegular()) {
			return nil, db.ErrArtifactKind
		}
		if part == rel {
			leafInfo = info
		}
	}
	f, err := dir.Open(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, db.ErrArtifactKind
		}
		return nil, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil || !fstat.Mode().IsRegular() || leafInfo == nil || !os.SameFile(leafInfo, fstat) {
		return nil, db.ErrArtifactKind
	}
	data, err := io.ReadAll(io.LimitReader(f, artifactgit.MaxContentBytes+1))
	if err != nil || artifactgit.Exclusion("", rel, "", data) != "" {
		return nil, db.ErrArtifactKind
	}
	return data, nil
}

func resolveProposalFile(workDir, defaultSubdir, rel string) (string, []byte, error) {
	data, err := ProposalFile(workDir, rel)
	if err == nil {
		return rel, data, nil
	}
	if defaultSubdir != "" && fs.ValidPath(defaultSubdir) && defaultSubdir != "." && rel != "" && rel != "." && !strings.HasPrefix(rel, defaultSubdir+"/") && fs.ValidPath(rel) {
		joined := path.Join(defaultSubdir, rel)
		if subData, subErr := ProposalFile(workDir, joined); subErr == nil {
			return joined, subData, nil
		}
	}
	return "", nil, err
}

const proposeTool = "propose_artifact"

func (c AssemblyConfig) proposalTool() actool.CoreTool {
	return actool.Build(actool.Spec{Name: proposeTool, Description: "Save one task workspace file on a private domain Git branch for human review. Supply a relative path (relative to task root or your worker directory) and display name. Never include credentials. Does not publish or run the file.",
		Schema: map[string]any{"type": "object", "required": []string{"path", "name"}, "properties": map[string]any{"name": map[string]string{"type": "string"}, "path": map[string]string{"type": "string"}}},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, raw json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var q struct{ Name, Path string }
			selection, err := c.Store.EffectiveSessionTools(ctx, c.ProjectID, c.AgentRole)
			if err != nil || !selection.Allows(proposeTool) || !selection.Allows("domain_library") || json.Unmarshal(raw, &q) != nil || len(q.Name) > 256 || len(q.Path) > 1024 {
				return actool.Errorf("invalid or unauthorized proposal"), nil
			}
			unlock := LockWorkspace(c.WorkDir)
			relPath, data, err := resolveProposalFile(c.WorkDir, c.DefaultSubdir, q.Path)
			unlock()
			if err != nil {
				return actool.Errorf("file unavailable or excluded"), nil
			}
			if _, err = c.Store.ArtifactGit(ctx, c.DataDir, c.ProjectID, "apply"); err != nil {
				return actool.Errorf("Git sync pending"), nil
			}
			proposal, err := c.Store.ProposeArtifact(ctx, c.DataDir, c.ProjectID, c.TaskID, q.Name, relPath, data)
			if err != nil {
				return actool.Errorf("proposal unavailable"), nil
			}
			b, _ := json.Marshal(proposal)
			return actool.Text(string(b)), nil
		}})
}
