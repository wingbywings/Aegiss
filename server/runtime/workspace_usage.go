package runtimeapi

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const workspaceUsageWorkers = 4

type workspaceUsageEntry struct {
	Bytes      int64     `json:"bytes"`
	MeasuredAt time.Time `json:"measured_at"`
}

type workspaceUsageCall struct {
	done  chan struct{}
	bytes int64
}

type workspaceUsageFile struct {
	Items map[string]workspaceUsageEntry `json:"items"`
}

var workspaceUsage = struct {
	mu       sync.Mutex
	items    map[string]workspaceUsageEntry
	inflight map[string]*workspaceUsageCall
	loaded   map[string]bool
}{
	items:    map[string]workspaceUsageEntry{},
	inflight: map[string]*workspaceUsageCall{},
	loaded:   map[string]bool{},
}

func resetWorkspaceUsageCache() {
	workspaceUsage.mu.Lock()
	defer workspaceUsage.mu.Unlock()
	workspaceUsage.items = map[string]workspaceUsageEntry{}
	workspaceUsage.inflight = map[string]*workspaceUsageCall{}
	workspaceUsage.loaded = map[string]bool{}
}

func workspaceUsageStorePath(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "workspace-usage.json")
}

func (a *aegissAPI) ensureWorkspaceUsageLoaded() {
	if a == nil || a.dataDir == "" {
		return
	}
	workspaceUsage.mu.Lock()
	defer workspaceUsage.mu.Unlock()
	if workspaceUsage.loaded[a.dataDir] {
		return
	}
	workspaceUsage.loaded[a.dataDir] = true
	raw, err := os.ReadFile(workspaceUsageStorePath(a.dataDir))
	if err != nil {
		return
	}
	var saved workspaceUsageFile
	if json.Unmarshal(raw, &saved) != nil || saved.Items == nil {
		return
	}
	for path, item := range saved.Items {
		if path == "" {
			continue
		}
		if _, exists := workspaceUsage.items[path]; !exists {
			workspaceUsage.items[path] = item
		}
	}
}

func (a *aegissAPI) persistWorkspaceUsage() {
	if a == nil || a.dataDir == "" {
		return
	}
	root := filepath.Clean(a.dataDir)
	prefix := root + string(os.PathSeparator)
	workspaceUsage.mu.Lock()
	saved := workspaceUsageFile{Items: map[string]workspaceUsageEntry{}}
	for path, item := range workspaceUsage.items {
		clean := filepath.Clean(path)
		if clean == root || strings.HasPrefix(clean, prefix) {
			saved.Items[path] = item
		}
	}
	workspaceUsage.mu.Unlock()
	raw, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return
	}
	path := workspaceUsageStorePath(a.dataDir)
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func lookupWorkspaceUsage(root string) (int64, bool) {
	if root == "" {
		return 0, false
	}
	workspaceUsage.mu.Lock()
	defer workspaceUsage.mu.Unlock()
	item, ok := workspaceUsage.items[root]
	if !ok {
		return 0, false
	}
	return item.Bytes, true
}

// measureWorkspaceUsage sums regular-file sizes under root. Missing roots
// report 0. Symlinks are ignored so occupancy stays inside the workspace.
func measureWorkspaceUsage(ctx context.Context, root string) int64 {
	if root == "" {
		return 0
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return 0
	}
	var total int64
	var seen int
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == root {
			return nil
		}
		seen++
		if seen%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

func scanWorkspaceUsage(ctx context.Context, root string) int64 {
	if root == "" {
		return 0
	}
	workspaceUsage.mu.Lock()
	if call, ok := workspaceUsage.inflight[root]; ok {
		workspaceUsage.mu.Unlock()
		select {
		case <-call.done:
			return call.bytes
		case <-ctx.Done():
			return 0
		}
	}
	call := &workspaceUsageCall{done: make(chan struct{})}
	workspaceUsage.inflight[root] = call
	workspaceUsage.mu.Unlock()

	bytes := measureWorkspaceUsage(ctx, root)

	workspaceUsage.mu.Lock()
	call.bytes = bytes
	workspaceUsage.items[root] = workspaceUsageEntry{Bytes: bytes, MeasuredAt: time.Now().UTC()}
	delete(workspaceUsage.inflight, root)
	close(call.done)
	workspaceUsage.mu.Unlock()
	return bytes
}

func (a *aegissAPI) taskWorkspaceBytes(ctx context.Context, expID int64, refresh bool) int64 {
	if a == nil || expID <= 0 {
		return 0
	}
	a.ensureWorkspaceUsageLoaded()
	root := a.explorationWorkspaceRoot(expID)
	if !refresh {
		if bytes, ok := lookupWorkspaceUsage(root); ok {
			return bytes
		}
	}
	return scanWorkspaceUsage(ctx, root)
}

func (a *aegissAPI) workspaceBytesByID(ctx context.Context, ids []int64, refresh bool) map[int64]int64 {
	out := make(map[int64]int64, len(ids))
	if len(ids) == 0 {
		return out
	}
	uniq := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	needScan := false
	a.ensureWorkspaceUsageLoaded()
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
		if refresh {
			needScan = true
			continue
		}
		if _, ok := lookupWorkspaceUsage(a.explorationWorkspaceRoot(id)); !ok {
			needScan = true
		}
	}
	if len(uniq) == 1 {
		out[uniq[0]] = a.taskWorkspaceBytes(ctx, uniq[0], refresh)
		if needScan {
			a.persistWorkspaceUsage()
		}
		return out
	}
	var mu sync.Mutex
	sem := make(chan struct{}, workspaceUsageWorkers)
	var wg sync.WaitGroup
	for _, id := range uniq {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			n := a.taskWorkspaceBytes(ctx, id, refresh)
			mu.Lock()
			out[id] = n
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	if needScan {
		a.persistWorkspaceUsage()
	}
	return out
}

func workspaceBytesPtr(n int64) *int64 {
	v := n
	return &v
}
