package runtimeapi

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	workspaceUsageTTL     = 8 * time.Second
	workspaceUsageWorkers = 4
)

type workspaceUsageEntry struct {
	bytes int64
	at    time.Time
}

type workspaceUsageCall struct {
	done  chan struct{}
	bytes int64
}

var workspaceUsage = struct {
	mu       sync.Mutex
	items    map[string]workspaceUsageEntry
	inflight map[string]*workspaceUsageCall
}{
	items:    map[string]workspaceUsageEntry{},
	inflight: map[string]*workspaceUsageCall{},
}

func resetWorkspaceUsageCache() {
	workspaceUsage.mu.Lock()
	defer workspaceUsage.mu.Unlock()
	workspaceUsage.items = map[string]workspaceUsageEntry{}
	workspaceUsage.inflight = map[string]*workspaceUsageCall{}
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

func cachedWorkspaceUsage(ctx context.Context, root string) int64 {
	if root == "" {
		return 0
	}
	now := time.Now()
	workspaceUsage.mu.Lock()
	if item, ok := workspaceUsage.items[root]; ok && now.Sub(item.at) < workspaceUsageTTL {
		workspaceUsage.mu.Unlock()
		return item.bytes
	}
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
	workspaceUsage.items[root] = workspaceUsageEntry{bytes: bytes, at: time.Now()}
	delete(workspaceUsage.inflight, root)
	close(call.done)
	workspaceUsage.mu.Unlock()
	return bytes
}

func (a *aegissAPI) taskWorkspaceBytes(ctx context.Context, expID int64) int64 {
	if a == nil || expID <= 0 {
		return 0
	}
	return cachedWorkspaceUsage(ctx, a.explorationWorkspaceRoot(expID))
}

func (a *aegissAPI) workspaceBytesByID(ctx context.Context, ids []int64) map[int64]int64 {
	out := make(map[int64]int64, len(ids))
	if len(ids) == 0 {
		return out
	}
	uniq := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	if len(uniq) == 1 {
		out[uniq[0]] = a.taskWorkspaceBytes(ctx, uniq[0])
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
			n := a.taskWorkspaceBytes(ctx, id)
			mu.Lock()
			out[id] = n
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return out
}

func workspaceBytesPtr(n int64) *int64 {
	v := n
	return &v
}
