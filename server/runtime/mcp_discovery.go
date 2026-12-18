package runtimeapi

import (
	"context"
	"os"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

// One queue survives settings reloads. Keep only IDs and version stamps,
// never secrets or responses. The store rejects stale writes after edits.
type discoveryQueue struct {
	mu     sync.Mutex
	wake   chan struct{}
	states map[int64]discoveryState
}
type discoveryState struct {
	stamp, status string
}

func (q *discoveryQueue) status(s *db.MCPServer) string {
	if !s.Enabled || len(s.Tools) > 0 {
		return ""
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if st := q.states[s.ID]; st.stamp == s.Stamp {
		return st.status
	}
	return ""
}

func (q *discoveryQueue) enqueue(s *db.MCPServer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if s == nil || !s.Enabled || len(s.Tools) > 0 || q.states[s.ID].stamp == s.Stamp {
		return
	}
	q.states[s.ID] = discoveryState{s.Stamp, "pending"}
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *discoveryQueue) forget(id int64) {
	q.mu.Lock()
	delete(q.states, id)
	q.mu.Unlock()
}

func (q *discoveryQueue) next() (int64, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for id, st := range q.states {
		if st.status == "pending" {
			return id, st.stamp
		}
	}
	return 0, ""
}

func (le *LiveEngine) RunMCPDiscovery(ctx context.Context, acquire func() (execution.Engine, func())) {
	q := &le.discovery
	if rows, err := le.store.ListMCPServers(ctx); err == nil {
		for _, s := range rows {
			q.enqueue(s)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		}
		for ctx.Err() == nil {
			id, stamp := q.next()
			if id == 0 {
				break
			}
			status := "failed"
			s, err := le.store.GetMCPServer(ctx, id)
			if err == nil && s != nil && s.Stamp != stamp {
				// A startup snapshot may have raced with a newer save.
				q.enqueue(s)
			} else if err == nil && s != nil && s.Enabled && len(s.Tools) == 0 {
				engine, release := acquire()
				tools, problem := probeMCPTools(ctx, engine, s)
				release()
				if problem == "" && le.store.CacheDiscoveredMCPTools(ctx, s, tools) == nil {
					status = "ready"
					if len(tools) == 0 {
						status = "empty"
					}
				}
			}
			q.mu.Lock()
			if q.states[id].stamp == stamp {
				q.states[id] = discoveryState{stamp, status}
			}
			q.mu.Unlock()
		}
	}
}

func probeMCPTools(ctx context.Context, engine execution.Engine, srv *db.MCPServer) ([]db.MCPToolCache, string) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "aegiss-discovery-")
	if err != nil {
		return nil, "workspace_unavailable"
	}
	defer os.RemoveAll(dir)
	connection, err := engine.MCPConnection(ctx, srv)
	if err != nil {
		return nil, "invalid_mcp_credential"
	}
	tools, err := execution.DiscoverMCPServerTools(ctx, connection, engine.Sandbox, dir)
	if err != nil {
		return nil, "discovery_failed"
	}
	return tools, ""
}
