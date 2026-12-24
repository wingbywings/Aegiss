package wallet

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultShardMaxBytes int64 = 2 * 1024 * 1024 // 2 MiB per JSONL shard

var reShardFile = regexp.MustCompile(`^audit-(\d{4}-\d{2}-\d{2})-(\d{3,})\.jsonl$`)

// AuditEvent is a single redacted wallet operation record.
type AuditEvent struct {
	EventID       string         `json:"event_id"`
	Timestamp     string         `json:"timestamp"`
	Action        string         `json:"action"`
	WalletAlias   string         `json:"wallet_alias,omitempty"`
	WalletAddress string         `json:"wallet_address,omitempty"`
	Chain         string         `json:"chain,omitempty"`
	Params        map[string]any `json:"params,omitempty"`
	Status        string         `json:"status"`
	TxHash        string         `json:"tx_hash,omitempty"`
	OrderID       string         `json:"order_id,omitempty"`
	DurationMS    int64          `json:"duration_ms,omitempty"`
	Error         string         `json:"error,omitempty"`
	Source        string         `json:"source,omitempty"`
	Shard         string         `json:"shard,omitempty"`
}

// ShardInfo describes a persisted JSONL audit shard.
type ShardInfo struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Lines     int       `json:"lines"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AuditFilter controls paginated queries over sharded wallet audit logs.
type AuditFilter struct {
	Shard    string
	Action   string
	Chain    string
	Wallet   string
	Status   string
	Page     int
	PageSize int
}

// AuditPage is the paginated response returned to the Web UI.
type AuditPage struct {
	Items    []AuditEvent `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Shards   []ShardInfo  `json:"shards"`
}

type syncState struct {
	// Files maps source file path -> last synced byte offset.
	Files map[string]int64 `json:"files"`
	// SeenIDs tracks recently ingested event IDs to guarantee idempotent sync.
	SeenIDs map[string]bool `json:"seen_ids"`
}

// AuditStore manages sharded JSONL wallet audit logs per project.
type AuditStore struct {
	dataDir      string
	maxShardSize int64
	mu           sync.Mutex
}

// NewAuditStore returns an AuditStore rooted under dataDir/wallet-audit/<projectID>.
func NewAuditStore(dataDir string, maxShardSize int64) *AuditStore {
	if maxShardSize <= 0 {
		maxShardSize = DefaultShardMaxBytes
	}
	return &AuditStore{
		dataDir:      filepath.Clean(dataDir),
		maxShardSize: maxShardSize,
	}
}

func (s *AuditStore) projectDir(projectID int64) string {
	return filepath.Join(s.dataDir, "wallet-audit", strconv.FormatInt(projectID, 10))
}

func (s *AuditStore) statePath(projectID int64) string {
	return filepath.Join(s.projectDir(projectID), "sync-state.json")
}

func (s *AuditStore) loadState(projectID int64) syncState {
	st := syncState{
		Files:   map[string]int64{},
		SeenIDs: map[string]bool{},
	}
	raw, err := os.ReadFile(s.statePath(projectID))
	if err != nil {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	if st.Files == nil {
		st.Files = map[string]int64{}
	}
	if st.SeenIDs == nil {
		st.SeenIDs = map[string]bool{}
	}
	return st
}

func (s *AuditStore) saveState(projectID int64, st syncState) error {
	dir := s.projectDir(projectID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Cap seen_ids map to avoid unbounded growth over very long lifetimes.
	if len(st.SeenIDs) > 20000 {
		trimmed := make(map[string]bool, 10000)
		count := 0
		for k := range st.SeenIDs {
			trimmed[k] = true
			count++
			if count >= 10000 {
				break
			}
		}
		st.SeenIDs = trimmed
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := s.statePath(projectID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.statePath(projectID))
}

func (s *AuditStore) activeShardPath(projectID int64, day string, extraBytes int64) (string, error) {
	dir := s.projectDir(projectID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	maxIdx := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := reShardFile.FindStringSubmatch(e.Name())
		if len(m) != 3 || m[1] != day {
			continue
		}
		idx, err := strconv.Atoi(m[2])
		if err == nil && idx > maxIdx {
			maxIdx = idx
		}
	}
	if maxIdx == 0 {
		return filepath.Join(dir, fmt.Sprintf("audit-%s-%03d.jsonl", day, 1)), nil
	}
	current := filepath.Join(dir, fmt.Sprintf("audit-%s-%03d.jsonl", day, maxIdx))
	if info, err := os.Stat(current); err == nil && info.Size()+extraBytes > s.maxShardSize {
		return filepath.Join(dir, fmt.Sprintf("audit-%s-%03d.jsonl", day, maxIdx+1)), nil
	}
	return current, nil
}

func sanitizeEvent(ev AuditEvent) AuditEvent {
	ev.Error = RedactSecrets(ev.Error)
	if ev.Params != nil {
		cleaned := make(map[string]any, len(ev.Params))
		for k, v := range ev.Params {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "private") || strings.Contains(lower, "mnemonic") || strings.Contains(lower, "secret") || strings.Contains(lower, "seed") {
				cleaned[k] = "[REDACTED]"
				continue
			}
			if str, ok := v.(string); ok {
				cleaned[k] = RedactSecrets(str)
			} else {
				cleaned[k] = v
			}
		}
		ev.Params = cleaned
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	return ev
}

// Append writes a single redacted AuditEvent into the project's active shard,
// rolling to a new shard when maxShardSize would be exceeded.
func (s *AuditStore) Append(projectID int64, ev AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(projectID, ev)
}

func (s *AuditStore) appendLocked(projectID int64, ev AuditEvent) error {
	ev = sanitizeEvent(ev)
	ev.Shard = ""
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line := append(raw, '\n')
	day := time.Now().UTC().Format("2006-01-02")
	if t, err := time.Parse(time.RFC3339, ev.Timestamp); err == nil {
		day = t.UTC().Format("2006-01-02")
	}
	path, err := s.activeShardPath(projectID, day, int64(len(line)))
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// SyncFromWorkspaces incrementally ingests .wallet-audit/audit-*.jsonl shards
// from task and session workspace roots into the project's centralized audit store.
func (s *AuditStore) SyncFromWorkspaces(projectID int64, roots []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.loadState(projectID)
	changed := false

	for _, root := range roots {
		auditDir := filepath.Join(root, ".wallet-audit")
		entries, err := os.ReadDir(auditDir)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() || !reShardFile.MatchString(e.Name()) {
				continue
			}
			filePath := filepath.Join(auditDir, e.Name())
			info, err := e.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			offset := st.Files[filePath]
			if info.Size() < offset {
				offset = 0 // file was replaced/truncated
			}
			if info.Size() == offset {
				continue
			}
			f, err := os.Open(filePath)
			if err != nil {
				continue
			}
			if offset > 0 {
				if _, err := f.Seek(offset, 0); err != nil {
					_ = f.Close()
					continue
				}
			}
			reader := bufio.NewReader(f)
			newOffset := offset
			for {
				line, readErr := reader.ReadBytes('\n')
				if len(line) == 0 && readErr != nil {
					break
				}
				// Only advance offset for complete lines.
				if !strings.HasSuffix(string(line), "\n") && readErr != nil {
					break
				}
				newOffset += int64(len(line))
				trimmed := strings.TrimSpace(string(line))
				if trimmed == "" {
					if readErr != nil {
						break
					}
					continue
				}
				var ev AuditEvent
				if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
					if readErr != nil {
						break
					}
					continue
				}
				if ev.EventID != "" && st.SeenIDs[ev.EventID] {
					if readErr != nil {
						break
					}
					continue
				}
				if ev.Source == "" {
					ev.Source = filepath.Base(root)
				}
				if err := s.appendLocked(projectID, ev); err == nil {
					if ev.EventID != "" {
						st.SeenIDs[ev.EventID] = true
					}
					changed = true
				}
				if readErr != nil {
					break
				}
			}
			_ = f.Close()
			if newOffset != st.Files[filePath] {
				st.Files[filePath] = newOffset
				changed = true
			}
		}
	}

	if changed {
		return s.saveState(projectID, st)
	}
	return nil
}

// ListShards returns all audit shards for a project sorted newest first.
func (s *AuditStore) ListShards(projectID int64) ([]ShardInfo, error) {
	dir := s.projectDir(projectID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ShardInfo{}, nil
		}
		return nil, err
	}
	shards := make([]ShardInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !reShardFile.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		lines := countLines(filepath.Join(dir, e.Name()))
		shards = append(shards, ShardInfo{
			Name:      e.Name(),
			Size:      info.Size(),
			Lines:     lines,
			UpdatedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(shards, func(i, j int) bool { return shards[i].Name > shards[j].Name })
	return shards, nil
}

func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n
}

// Query returns a reverse-chronological paginated view of audit events.
func (s *AuditStore) Query(projectID int64, filter AuditFilter) (AuditPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}

	shards, err := s.ListShards(projectID)
	if err != nil {
		return AuditPage{}, err
	}
	page := AuditPage{
		Items:    []AuditEvent{},
		Total:    0,
		Page:     filter.Page,
		PageSize: filter.PageSize,
		Shards:   shards,
	}

	actionFilter := strings.ToLower(strings.TrimSpace(filter.Action))
	chainFilter := strings.ToLower(strings.TrimSpace(filter.Chain))
	walletFilter := strings.ToLower(strings.TrimSpace(filter.Wallet))
	statusFilter := strings.ToLower(strings.TrimSpace(filter.Status))
	shardFilter := strings.TrimSpace(filter.Shard)

	dir := s.projectDir(projectID)
	var matched []AuditEvent

	for _, sh := range shards {
		if shardFilter != "" && sh.Name != shardFilter {
			continue
		}
		f, err := os.Open(filepath.Join(dir, sh.Name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		var shardEvents []AuditEvent
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev AuditEvent
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				continue
			}
			ev.Shard = sh.Name
			if actionFilter != "" && strings.ToLower(ev.Action) != actionFilter {
				continue
			}
			if chainFilter != "" && strings.ToLower(ev.Chain) != chainFilter {
				continue
			}
			if statusFilter != "" && strings.ToLower(ev.Status) != statusFilter {
				continue
			}
			if walletFilter != "" {
				hay := strings.ToLower(ev.WalletAlias + " " + ev.WalletAddress)
				if !strings.Contains(hay, walletFilter) {
					continue
				}
			}
			shardEvents = append(shardEvents, ev)
		}
		_ = f.Close()
		// Reverse within shard so newest lines appear first.
		for i := len(shardEvents) - 1; i >= 0; i-- {
			matched = append(matched, shardEvents[i])
		}
	}

	page.Total = len(matched)
	start := (filter.Page - 1) * filter.PageSize
	if start >= len(matched) {
		return page, nil
	}
	end := start + filter.PageSize
	if end > len(matched) {
		end = len(matched)
	}
	page.Items = matched[start:end]
	return page, nil
}
