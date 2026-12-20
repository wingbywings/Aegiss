package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// WrapSandboxFileTools confines norma's built-in filesystem tools (Read, Write,
// Edit, MultiEdit, LS, Glob, Grep) to hostRoot and translates paths between
// the container view (/workspace/...) and the host directory, enforcing symlink
// escape protection on every call.
func WrapSandboxFileTools(tools []actool.CoreTool, hostRoot, defaultSubdir string) []actool.CoreTool {
	return wrapConfinedFileTools(tools, hostRoot, defaultSubdir, true)
}

// WrapLocalFileTools confines built-in filesystem tools to hostRoot in local
// mode (without rewriting output paths to /workspace) so Task A cannot read
// Task B's files or host /tmp.
func WrapLocalFileTools(tools []actool.CoreTool, hostRoot, defaultSubdir string) []actool.CoreTool {
	return wrapConfinedFileTools(tools, hostRoot, defaultSubdir, false)
}

func wrapConfinedFileTools(tools []actool.CoreTool, hostRoot, defaultSubdir string, rewriteToContainer bool) []actool.CoreTool {
	out := make([]actool.CoreTool, len(tools))
	for i, t := range tools {
		switch t.Name() {
		case "Read", "Write", "Edit", "MultiEdit", "LS", "Glob", "Grep":
			out[i] = &sandboxFileTool{
				CoreTool:           t,
				hostRoot:           filepath.Clean(hostRoot),
				defaultSubdir:      defaultSubdir,
				rewriteToContainer: rewriteToContainer,
			}
		default:
			out[i] = t
		}
	}
	return out
}

type sandboxFileTool struct {
	actool.CoreTool
	hostRoot           string
	defaultSubdir      string
	rewriteToContainer bool
}

// Striped locks keep read-modify-write operations in one workspace ordered
// without retaining an entry per task for the lifetime of the server.
var workspaceLocks [127]sync.Mutex

func LockWorkspace(root string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(filepath.Clean(root)))
	mu := &workspaceLocks[h.Sum32()%uint32(len(workspaceLocks))]
	mu.Lock()
	return mu.Unlock
}

func (s *sandboxFileTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	defer LockWorkspace(s.hostRoot)()
	rewritten, err := s.rewriteInput(in)
	if err != nil {
		return actool.Errorf("Error: " + err.Error()), nil
	}
	subTC := tc
	if tc != nil {
		cp := *tc
		if s.defaultSubdir != "" {
			cp.WorkingDir = filepath.Join(s.hostRoot, s.defaultSubdir)
		} else {
			cp.WorkingDir = s.hostRoot
		}
		subTC = &cp
	}
	res, err := s.CoreTool.Call(ctx, rewritten, subTC)
	if err != nil {
		return res, err
	}
	if r := toolreceipt.Current(ctx); r != nil && !res.IsError {
		var file struct {
			Path string `json:"file_path"`
		}
		if json.Unmarshal(rewritten, &file) == nil && file.Path != "" {
			base, baseErr := filepath.EvalSymlinks(s.hostRoot)
			if rel, e := filepath.Rel(base, file.Path); baseErr == nil && e == nil && filepath.IsLocal(rel) {
				r.Target = filepath.ToSlash(rel)
				if data, e := toolreceipt.ReadFile(s.hostRoot, r.Target); e == nil {
					r.Data(data)
				}
			}
		}
	}
	if !s.rewriteToContainer {
		return res, nil
	}
	return s.rewriteResult(res), nil
}

func (s *sandboxFileTool) rewriteInput(in json.RawMessage) (json.RawMessage, error) {
	var m map[string]any
	if err := json.Unmarshal(in, &m); err != nil {
		return in, nil
	}
	changed := false
	for _, key := range []string{"file_path", "path"} {
		rawVal, exists := m[key]
		if !exists {
			continue
		}
		strVal, ok := rawVal.(string)
		if !ok {
			continue
		}
		if strings.TrimSpace(strVal) == "" && (s.Name() == "LS" || s.Name() == "Glob" || s.Name() == "Grep") {
			if s.defaultSubdir != "" {
				m[key] = filepath.Join(s.hostRoot, s.defaultSubdir)
			} else {
				m[key] = s.hostRoot
			}
			changed = true
			continue
		}
		resolved, allowed := sandbox.ResolveConfined(s.hostRoot, s.defaultSubdir, strVal)
		if !allowed {
			if s.rewriteToContainer {
				return nil, fmt.Errorf("path %q is outside sandbox workspace (%s)", strVal, sandbox.ContainerWorkDir)
			}
			return nil, fmt.Errorf("path %q is outside task workspace (%s)", strVal, s.hostRoot)
		}
		m[key] = resolved
		changed = true
	}
	if !changed && (s.Name() == "LS" || s.Name() == "Glob" || s.Name() == "Grep") {
		if _, hasPath := m["path"]; !hasPath {
			if s.defaultSubdir != "" {
				m["path"] = filepath.Join(s.hostRoot, s.defaultSubdir)
			} else {
				m["path"] = s.hostRoot
			}
			changed = true
		}
	}
	if !changed {
		return in, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return in, err
	}
	return b, nil
}

func (s *sandboxFileTool) rewriteResult(res actool.Result) actool.Result {
	return rewriteContainerResult(res, s.hostRoot)
}

func rewriteContainerResult(res actool.Result, hostRoot string) actool.Result {
	clean := filepath.Clean(strings.TrimSpace(hostRoot))
	if clean == "" || clean == "." || clean == "/" {
		return res
	}
	rootReal, err := filepath.EvalSymlinks(clean)
	if err != nil {
		rootReal = clean
	}
	for i := range res.Content {
		if res.Content[i].Type == llm.BlockText && res.Content[i].Text != "" {
			txt := res.Content[i].Text
			txt = strings.ReplaceAll(txt, rootReal, sandbox.ContainerWorkDir)
			if clean != rootReal {
				txt = strings.ReplaceAll(txt, clean, sandbox.ContainerWorkDir)
			}
			res.Content[i].Text = txt
		}
	}
	return res
}
