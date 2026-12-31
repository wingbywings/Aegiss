package runstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxExplorationWorkers = 16
	NodeKindBegin         = "begin"
	NodeKindGoal          = "goal"
	NodeKindIntent        = "intent"
	NodeKindFact          = "fact"
	NodeKindHint          = "hint"
	NodeKindDigest        = "digest"

	StateIntentOpen      = "open"
	StateIntentRunning   = "running"
	StateIntentPaused    = "paused"
	StateIntentDone      = "done"
	StateIntentBlocked   = "blocked"
	StateIntentExhausted = "exhausted"
	StateIntentStopped   = "stopped"
	StateIntentDeleted   = "deleted"

	// UnconfirmedOperationSummary is stored when a write or unverifiable command
	// finished without an observed result. Resume only after the operator inspects it.
	UnconfirmedOperationSummary = "Unconfirmed tool operation. Inspect receipts before resuming."

	StateGoalOpen      = "open"
	StateGoalMet       = "met"
	StateGoalAbandoned = "abandoned"

	StateFactConfirmed = "confirmed"
	StateFactDismissed = "dismissed"
	StateFactOrigin    = "origin"

	StateDigestActive     = "active"
	StateDigestSuperseded = "superseded"

	RelSpawns      = "spawns"
	RelDerivedFrom = "derived_from"
	RelYields      = "yields"
	RelProves      = "proves"
	RelCovers      = "covers"
)

var (
	ErrExplorationNotFound = errors.New("exploration not found")
	ErrIntentStateConflict = errors.New("intent state changed concurrently")
)

func utf8Clean(s string) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func jsonbClean(b []byte) []byte {
	if len(b) == 0 {
		return []byte("{}")
	}
	if !bytes.Contains(b, []byte(`\u0000`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	bs := 0
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && bs%2 == 0 && i+5 < len(b) &&
			b[i+1] == 'u' && b[i+2] == '0' && b[i+3] == '0' && b[i+4] == '0' && b[i+5] == '0' {
			i += 5
			bs = 0
			continue
		}
		if b[i] == '\\' {
			bs++
		} else {
			bs = 0
		}
		out = append(out, b[i])
	}
	return out
}

func randomHexID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// TaskHandoff carries structured continuity state across runs of the same task.
type TaskHandoff struct {
	ProgressSummary string          `json:"progress_summary"`
	PersistentState json.RawMessage `json:"persistent_state,omitempty"`
	NextActions     string          `json:"next_actions,omitempty"`
	GoalFulfilled   bool            `json:"goal_fulfilled,omitempty"`
	UpdatedRevision int64           `json:"updated_revision,omitempty"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

func (h *TaskHandoff) validate() error {
	if h == nil {
		return errors.New("handoff is required")
	}
	h.ProgressSummary = strings.TrimSpace(utf8Clean(h.ProgressSummary))
	h.NextActions = strings.TrimSpace(utf8Clean(h.NextActions))
	if h.ProgressSummary == "" || utf8.RuneCountInString(h.ProgressSummary) > 4000 {
		return errors.New("progress_summary must be 1 to 4000 characters")
	}
	if utf8.RuneCountInString(h.NextActions) > 4000 {
		return errors.New("next_actions must be at most 4000 characters")
	}
	if len(h.PersistentState) > 0 {
		if len(h.PersistentState) > 16384 || !json.Valid(h.PersistentState) {
			return errors.New("persistent_state must be valid JSON up to 16 KiB")
		}
		trimmed := bytes.TrimSpace(h.PersistentState)
		if bytes.Equal(trimmed, []byte("null")) {
			h.PersistentState = nil
		} else {
			h.PersistentState = jsonbClean(trimmed)
		}
	}
	return nil
}

type Exploration struct {
	Dependencies     []TaskDependency `json:"dependencies,omitempty"`
	ResearchPeriod   int              `json:"research_period,omitempty"`
	Revision         int64            `json:"revision"`
	Goals            int              `json:"goals"`
	Met              int              `json:"met"`
	Running          int              `json:"running"`
	BlockedIntents   int              `json:"blocked_intents"`
	ExhaustedIntents int              `json:"exhausted_intents"`
	Blocked          int              `json:"blocked"` // Combined count for older clients.

	ID               int64        `json:"id"`
	ProjectID        int64        `json:"project_id"`
	TaskID           *int64       `json:"task_id,omitempty"`
	Description      string       `json:"description"`
	Goal             string       `json:"goal"`
	Status           string       `json:"status"`
	RoundNo          int64        `json:"round_no"`
	Summary          string       `json:"summary,omitempty"`
	Handoff          *TaskHandoff `json:"handoff,omitempty"`
	MaxWorkers       int          `json:"max_workers"`
	DeadlineUnix     int64        `json:"deadline_unix"`
	OutputLocale     string       `json:"output_locale,omitempty"`
	TurboMode        bool         `json:"turbo_mode"`
	RestrictedWrites bool         `json:"restricted_writes,omitempty"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
	RootID           int64        `json:"root_id,omitempty"`
	RunOrdinal       int          `json:"run_ordinal,omitempty"`
	ExecutionCount   int          `json:"execution_count,omitempty"`
}

type ExplorationNode struct {
	Revision       int64           `json:"revision"`
	AttemptID      int64           `json:"attempt_id,omitempty"`
	ID             int64           `json:"id"`
	ExplorationID  int64           `json:"exploration_id"`
	Kind           string          `json:"kind"`
	Payload        json.RawMessage `json:"payload"`
	Priority       int             `json:"priority"`
	State          string          `json:"state"`
	Origin         string          `json:"origin,omitempty"`
	Owner          string          `json:"owner,omitempty"`
	BlockedReason  string          `json:"blocked_reason,omitempty"`
	DeleteReason   string          `json:"delete_reason,omitempty"`
	ColdSinceRound *int64          `json:"cold_since_round,omitempty"`
	ContentVersion int             `json:"content_version"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
}

type ExplorationEdge struct {
	ExplorationID int64     `json:"exploration_id"`
	SrcID         int64     `json:"src_id"`
	DstID         int64     `json:"dst_id"`
	Rel           string    `json:"rel"`
	CreatedAt     time.Time `json:"created_at"`
}

type TaskConstraint struct {
	ID            int64     `json:"id"`
	ExplorationID int64     `json:"exploration_id"`
	Mode          string    `json:"mode"` // allow | deny
	Rule          string    `json:"rule"`
	CreatedAt     time.Time `json:"created_at"`
}

type Activity struct {
	NoticeVersion    int       `json:"notice_version,omitempty"`
	AttemptID        int64     `json:"attempt_id,omitempty"`
	ID               int64     `json:"id"`
	ExplorationID    int64     `json:"exploration_id,omitempty"`
	ConversationID   int64     `json:"conversation_id,omitempty"`
	NodeID           *int64    `json:"node_id,omitempty"`
	Worker           string    `json:"worker,omitempty"`
	Kind             string    `json:"kind,omitempty"`
	Tool             string    `json:"tool,omitempty"`
	ToolUseID        string    `json:"tool_use_id,omitempty"`
	IsError          bool      `json:"is_error"`
	Summary          string    `json:"summary,omitempty"`
	Detail           string    `json:"detail,omitempty"`
	InputTokens      *int      `json:"input_tokens,omitempty"`
	OutputTokens     *int      `json:"output_tokens,omitempty"`
	CacheReadTokens  *int      `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int      `json:"cache_write_tokens,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

type StampOp struct {
	ID    int64
	Set   bool
	Round int64
}

const expCols = `id, project_id, task_id, description, goal, status, round_no, summary, max_workers, deadline_unix, output_locale, created_at, updated_at, revision, dependencies, turbo_mode, restricted_writes, handoff`
const progressCols = `, (SELECT count(*) FROM public.exploration_nodes n WHERE n.exploration_id=explorations.id AND n.revision=explorations.revision AND kind='goal'),
    (SELECT count(*) FROM public.exploration_nodes n WHERE n.exploration_id=explorations.id AND n.revision=explorations.revision AND kind='goal' AND state='met'),
    (SELECT count(*) FROM public.exploration_nodes n WHERE n.exploration_id=explorations.id AND n.revision=explorations.revision AND kind='intent' AND state='running'),
    (SELECT count(*) FROM public.exploration_nodes n WHERE n.exploration_id=explorations.id AND n.revision=explorations.revision AND kind='intent' AND state='blocked'),
    (SELECT count(*) FROM public.exploration_nodes n WHERE n.exploration_id=explorations.id AND n.revision=explorations.revision AND kind='intent' AND state='exhausted'),
    0`
const nodeCols = `id, exploration_id, kind, payload, priority, state, origin, owner, blocked_reason, delete_reason, cold_since_round, content_version, created_at, updated_at, completed_at, revision, attempt_id`

func scanExploration(sc aegissScanner) (*Exploration, error) {
	var e Exploration
	var dependencies, handoffRaw []byte
	if err := sc.Scan(&e.ID, &e.ProjectID, &e.TaskID, &e.Description, &e.Goal, &e.Status, &e.RoundNo,
		&e.Summary, &e.MaxWorkers, &e.DeadlineUnix, &e.OutputLocale, &e.CreatedAt, &e.UpdatedAt, &e.Revision, &dependencies, &e.TurboMode, &e.RestrictedWrites, &handoffRaw,
		&e.Goals, &e.Met, &e.Running, &e.BlockedIntents, &e.ExhaustedIntents, &e.ResearchPeriod); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(dependencies, &e.Dependencies); err != nil {
		return nil, err
	}
	if len(handoffRaw) > 0 && !bytes.Equal(bytes.TrimSpace(handoffRaw), []byte("null")) {
		var h TaskHandoff
		if err := json.Unmarshal(handoffRaw, &h); err != nil {
			return nil, err
		}
		e.Handoff = &h
	}
	e.Blocked = e.BlockedIntents + e.ExhaustedIntents
	return &e, nil
}

func scanExpNode(sc aegissScanner) (*ExplorationNode, error) {
	var n ExplorationNode
	if err := sc.Scan(&n.ID, &n.ExplorationID, &n.Kind, &n.Payload, &n.Priority, &n.State, &n.Origin, &n.Owner, &n.BlockedReason, &n.DeleteReason, &n.ColdSinceRound, &n.ContentVersion, &n.CreatedAt, &n.UpdatedAt, &n.CompletedAt, &n.Revision, &n.AttemptID); err != nil {
		return nil, err
	}
	return &n, nil
}

func normalizeExplorationLocale(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case v == "zh" || strings.HasPrefix(v, "zh-") || strings.HasPrefix(v, "zh_"):
		return "zh"
	case v == "en" || strings.HasPrefix(v, "en-") || strings.HasPrefix(v, "en_"):
		return "en"
	default:
		return ""
	}
}

func (s *AegissStore) CreateExploration(ctx context.Context, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64) (*Exploration, error) {
	return s.CreateExplorationWithFiles(ctx, projectID, taskID, description, goal, maxWorkers, deadlineUnix, false, nil)
}

// CreateExplorationWithFiles keeps the new task invisible to schedulers until
// its files and the corresponding activity are ready.
func (s *AegissStore) CreateExplorationWithFiles(ctx context.Context, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64, paused bool, batch *TaskFileBatch) (*Exploration, error) {
	return s.CreateExplorationWithFilesAndLocale(ctx, projectID, taskID, description, goal, maxWorkers, deadlineUnix, paused, batch, "")
}

// CreateExplorationWithFilesAndLocale persists the preferred output locale alongside
// the exploration and optional initial files.
func (s *AegissStore) CreateExplorationWithFilesAndLocale(ctx context.Context, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64, paused bool, batch *TaskFileBatch, outputLocale string, checks ...Acceptance) (*Exploration, error) {
	return s.CreateExplorationWithFilesLocaleAndTurbo(ctx, projectID, taskID, description, goal, maxWorkers, deadlineUnix, paused, batch, outputLocale, false, checks...)
}

// CreateExplorationWithFilesLocaleAndTurbo persists the preferred output locale
// and Turbo mode flag atomically alongside optional initial files.
func (s *AegissStore) CreateExplorationWithFilesLocaleAndTurbo(ctx context.Context, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64, paused bool, batch *TaskFileBatch, outputLocale string, turboMode bool, checks ...Acceptance) (*Exploration, error) {
	return s.CreateExplorationWithPolicy(ctx, projectID, taskID, description, goal, maxWorkers, deadlineUnix, paused, batch, outputLocale, turboMode, false, checks...)
}

func (s *AegissStore) CreateExplorationWithPolicy(ctx context.Context, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64, paused bool, batch *TaskFileBatch, outputLocale string, turboMode, restrictedWrites bool, checks ...Acceptance) (*Exploration, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	exp, err := createExplorationTx(ctx, tx, projectID, taskID, description, goal, maxWorkers, deadlineUnix, paused, batch, outputLocale, turboMode, restrictedWrites, checks...)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return exp, nil
}

// The caller owns the transaction, including any staged dependency copies.
func createExplorationTx(ctx context.Context, tx *sql.Tx, projectID int64, taskID *int64, description, goal string, maxWorkers int, deadlineUnix int64, paused bool, batch *TaskFileBatch, outputLocale string, turboMode, restrictedWrites bool, checks ...Acceptance) (*Exploration, error) {
	if maxWorkers <= 0 {
		maxWorkers = 3
	}
	if maxWorkers > MaxExplorationWorkers {
		maxWorkers = MaxExplorationWorkers
	}
	outputLocale = normalizeExplorationLocale(outputLocale)
	status := "open"
	if paused {
		status = "paused"
	}
	exp, err := scanExploration(tx.QueryRowContext(ctx, `
		INSERT INTO public.explorations(project_id, task_id, description, goal, max_workers, deadline_unix, output_locale, status, turbo_mode, restricted_writes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,$10)
		RETURNING `+expCols+`,0,0,0,0,0,0`,
		projectID, taskID, utf8Clean(description), utf8Clean(goal), maxWorkers, deadlineUnix, outputLocale, status, turboMode, restrictedWrites))
	if err != nil {
		return nil, err
	}
	rootPayload, _ := json.Marshal(map[string]any{"summary": utf8Clean(goal)})
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO public.exploration_nodes(exploration_id, kind, payload, state, origin)
		VALUES ($1, 'fact', $2::jsonb, 'origin', 'system')
	`, exp.ID, string(jsonbClean(rootPayload))); err != nil {
		return nil, err
	}
	if len(checks) > 0 && checks[0] != (Acceptance{}) {
		if err := checks[0].Validate(); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(map[string]any{"summary": goal, "acceptance": checks[0], "root_requirement": true})
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,kind,payload,state,origin) VALUES($1,'goal',$2,'open','user')`, exp.ID, string(raw)); err != nil {
			return nil, err
		}
		exp.Goals++
	}
	if batch != nil {
		deps, err := resolveDependencies(ctx, tx, exp.ProjectID, batch.Dependencies, false)
		if err != nil {
			return nil, err
		}
		if err := installTaskInputs(ctx, tx, exp, deps, batch); err != nil {
			return nil, err
		}
	}
	if err = freezeRequirements(ctx, tx, exp.ID, true); err != nil {
		return nil, err
	}
	return exp, nil
}

// SetExplorationTurboMode toggles Turbo mode for an open or paused exploration.
// Returns ErrExplorationNotFound if missing, or ErrAegissStale if already ended.
func (s *AegissStore) SetExplorationTurboMode(ctx context.Context, id int64, enabled bool) (*Exploration, error) {
	e, err := scanExploration(s.pool.QueryRowContext(ctx, `
		UPDATE public.explorations
		SET turbo_mode = $2, updated_at = now()
		WHERE id = $1 AND status IN ('open', 'paused') AND (NOT $2 OR NOT restricted_writes)
		RETURNING `+expCols+progressCols, id, enabled))
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if qerr := s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.explorations WHERE id=$1)`, id).Scan(&exists); qerr != nil {
			return nil, qerr
		}
		if !exists {
			return nil, ErrExplorationNotFound
		}
		return nil, ErrAegissStale
	}
	return e, err
}

// UpdateExplorationDetails revises the task goal and/or description while the
// exploration is open or paused. A changed goal also updates the origin fact.
func (s *AegissStore) UpdateExplorationDetails(ctx context.Context, id int64, goal, description *string) (*Exploration, error) {
	if goal == nil && description == nil {
		return nil, errors.New("goal or description required")
	}
	r, err := s.ReviseExploration(ctx, id, ExplorationEdit{Goal: goal, Description: description})
	return r.Task, err
}

// SandboxOwnerIDs returns existing task and conversation sandbox owner IDs.
// Session owners use the conv-<id> form mounted by chat sandboxes.
func (s *AegissStore) SandboxOwnerIDs(ctx context.Context) (map[string]bool, map[string]bool, error) {
	tasks := map[string]bool{}
	sessions := map[string]bool{}
	if s == nil || s.pool == nil {
		return tasks, sessions, nil
	}
	taskRows, err := s.pool.QueryContext(ctx, `SELECT id FROM public.explorations`)
	if err != nil {
		return nil, nil, err
	}
	defer taskRows.Close()
	for taskRows.Next() {
		var id int64
		if err := taskRows.Scan(&id); err != nil {
			return nil, nil, err
		}
		tasks[strconv.FormatInt(id, 10)] = true
	}
	if err := taskRows.Err(); err != nil {
		return nil, nil, err
	}
	sessionRows, err := s.pool.QueryContext(ctx, `SELECT id FROM public.conversations`)
	if err != nil {
		return nil, nil, err
	}
	defer sessionRows.Close()
	for sessionRows.Next() {
		var id int64
		if err := sessionRows.Scan(&id); err != nil {
			return nil, nil, err
		}
		sessions["conv-"+strconv.FormatInt(id, 10)] = true
	}
	return tasks, sessions, sessionRows.Err()
}

func (s *AegissStore) GetExploration(ctx context.Context, id int64) (*Exploration, error) {
	e, err := scanExploration(s.pool.QueryRowContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return e, err
	}
	s.attachContinuity(ctx, e)
	return e, nil
}

func (s *AegissStore) ListExplorations(ctx context.Context, projectID int64) ([]*Exploration, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT `+expCols+progressCols+` FROM public.explorations
		WHERE ($1::bigint = 0 OR project_id = $1)
		ORDER BY id DESC LIMIT 200
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Exploration{}
	for rows.Next() {
		e, err := scanExploration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveExplorationHandoff records structured continuity state for the active revision.
func (s *AegissStore) SaveExplorationHandoff(ctx context.Context, expID int64, h TaskHandoff) error {
	if err := h.validate(); err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rev int64
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT revision, status FROM public.explorations WHERE id=$1 FOR UPDATE`, expID).Scan(&rev, &status); err != nil {
		return err
	}
	if status != "open" && status != "paused" {
		return ErrAegissStale
	}
	if expected := ExecutionRevision(ctx); expected != 0 && expected != rev {
		return ErrAegissStale
	}
	h.UpdatedRevision = rev
	h.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(raw) > 65536 {
		return errors.New("handoff payload exceeds 64 KiB")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.explorations SET handoff=$2::jsonb, updated_at=now() WHERE id=$1`, expID, jsonbClean(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

func scheduleContinuousFollowUpTx(ctx context.Context, tx *sql.Tx, projectID, expID int64, fulfilled bool) error {
	var rootID int64
	err := tx.QueryRowContext(ctx, `
		SELECT g.root_id
		FROM public.research_fires f
		JOIN public.workbench_triggers g ON g.project_id=f.project_id AND g.id=f.trigger_id
		WHERE f.project_id=$1 AND f.exploration_id=$2
		LIMIT 1`, projectID, expID).Scan(&rootID)
	if errors.Is(err, sql.ErrNoRows) {
		rootID = expID
	} else if err != nil {
		return err
	}
	var triggerID int64
	var cooldown, maxRuns int
	err = tx.QueryRowContext(ctx, `
		SELECT id,
		       coalesce((config->>'cooldown_seconds')::int, 0),
		       coalesce((config->>'max_runs')::int, 0)
		FROM public.workbench_triggers
		WHERE project_id=$1 AND root_id=$2 AND kind='continuous' AND enabled
		FOR UPDATE`, projectID, rootID).Scan(&triggerID, &cooldown, &maxRuns)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if fulfilled {
		_, err = tx.ExecContext(ctx, `UPDATE public.workbench_triggers SET enabled=false, next_slot=NULL, revision=revision+1 WHERE id=$1`, triggerID)
		return err
	}
	if maxRuns > 0 {
		var started int
		if err = tx.QueryRowContext(ctx, `
			SELECT 1 + count(*)
			FROM public.research_fires f
			JOIN public.workbench_triggers g ON g.project_id=f.project_id AND g.id=f.trigger_id
			WHERE g.project_id=$1 AND g.root_id=$2 AND f.state='started'`, projectID, rootID).Scan(&started); err != nil {
			return err
		}
		if started >= maxRuns {
			_, err = tx.ExecContext(ctx, `UPDATE public.workbench_triggers SET enabled=false, next_slot=NULL, revision=revision+1 WHERE id=$1`, triggerID)
			return err
		}
	}
	if cooldown < 0 {
		cooldown = 0
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE public.workbench_triggers
		SET next_slot = clock_timestamp() + make_interval(secs => $2::double precision)
		WHERE id=$1`, triggerID, cooldown)
	return err
}

func (s *AegissStore) SetExplorationStatus(ctx context.Context, id int64, status, summary string) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize completion with new goals. The proof query must see any goal
	// committed while this transaction was waiting for the parent row.
	var previous string
	var projectID, rev int64
	var handoffRaw []byte
	if err := tx.QueryRowContext(ctx, `SELECT project_id,status,revision,handoff FROM public.explorations WHERE id=$1 FOR UPDATE`, id).Scan(&projectID, &previous, &rev, &handoffRaw); err != nil {
		return err
	}
	if previous != "open" && !(previous == "paused" && (status == "open" || status == "cancelled")) || previous == status {
		return ErrAegissStale
	}
	if status == "open" {
		if err = recordInterruptResume(ctx, tx, id, rev); err != nil {
			return err
		}
		if err = checkPeriodEdit(ctx, tx, id, 0, true); err != nil {
			return err
		}
	}
	var handoff *TaskHandoff
	if len(handoffRaw) > 0 && !bytes.Equal(bytes.TrimSpace(handoffRaw), []byte("null")) {
		var h TaskHandoff
		if json.Unmarshal(handoffRaw, &h) == nil {
			handoff = &h
		}
	}
	if status == "achieved" {
		if expected := ExecutionRevision(ctx); expected != 0 && expected != rev {
			return ErrAegissStale
		}
		graph, err := evidenceTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if !graph.Complete() {
			return errors.New("not all goals have verified evidence")
		}
		if err = scheduledOutcome(ctx, tx, id, true); err != nil {
			return err
		}
		if err = graph.checkAllDeliveries(ctx, tx, id, true); err != nil {
			return err
		}
		delivery, err := graph.checkReports(ctx, tx, id, 0, nil)
		if err != nil {
			return err
		}
		if delivery != nil {
			err = logReport(ctx, tx, id, 0, "report_index", *delivery)
		} else {
			err = indexDelivery(ctx, tx, id, summary)
		}
		if err != nil {
			return err
		}
		if handoff == nil || handoff.UpdatedRevision != rev {
			fb := strings.TrimSpace(utf8Clean(summary))
			if fb == "" {
				fb = "Run completed."
			}
			if utf8.RuneCountInString(fb) > 4000 {
				fb = string([]rune(fb)[:4000])
			}
			handoff = &TaskHandoff{
				ProgressSummary: fb,
				GoalFulfilled:   false,
				UpdatedRevision: rev,
				UpdatedAt:       time.Now().UTC(),
			}
			rawH, _ := json.Marshal(handoff)
			handoffRaw = rawH
		}
	}
	var handoffArg any
	if status == "achieved" && len(handoffRaw) > 0 {
		handoffArg = jsonbClean(handoffRaw)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.explorations
        SET status=$2,
            summary=CASE WHEN $3='' THEN summary ELSE $3 END,
            handoff=CASE WHEN $4::jsonb IS NULL THEN handoff ELSE $4::jsonb END,
            updated_at=now()
        WHERE id=$1`, id, status, utf8Clean(summary), handoffArg); err != nil {
		return err
	}
	if status == "achieved" {
		if err = scheduleContinuousFollowUpTx(ctx, tx, projectID, id, handoff != nil && handoff.GoalFulfilled); err != nil {
			return err
		}
	}
	if status == "cancelled" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.research_inbox(project_id,fire_id,category,event_key,detail)
 SELECT project_id,id,'budget','deadline','deadline' FROM public.research_fires
 WHERE exploration_id=$1 AND (NOT in_place OR exploration_revision=$2) AND coalesce(deadline_unix,0)>0 AND deadline_unix<=extract(epoch FROM clock_timestamp()) ON CONFLICT DO NOTHING`, id, rev); err != nil {
			return err
		}
	}
	if status == "achieved" || status == "failed" || status == "cancelled" {
		if err = enqueueExtraction(ctx, tx, 0, id, true); err != nil {
			return err
		}
	}
	err = tx.Commit()
	if err == nil && status == "open" {
		s.ExplorationGraph(id).notifyPause()
	}
	return err
}

// RestartResult describes the reopened exploration and whether a completed task
// already has queued follow-up work awaiting Planner attention.
type RestartResult struct {
	Exploration    *Exploration
	PreviousStatus string
	HasPendingWork bool
}

// RestartExploration reopens a cancelled, failed, or achieved exploration,
// clearing any terminal summary and expired deadline.
func (s *AegissStore) RestartExploration(ctx context.Context, id int64) (*RestartResult, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var previous string
	var prevUpdated time.Time
	if err := tx.QueryRowContext(ctx, `SELECT status, updated_at FROM public.explorations WHERE id=$1 FOR UPDATE`, id).Scan(&previous, &prevUpdated); err != nil {
		return nil, err
	}
	if previous != "cancelled" && previous != "failed" && previous != "achieved" {
		return nil, ErrAegissStale
	}
	if err = checkPeriodEdit(ctx, tx, id, 0, true); err != nil {
		return nil, err
	}
	hasPendingWork := true
	if previous == "achieved" {
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM public.exploration_nodes
				WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1)
				  AND (
					(kind='goal' AND state='open')
					OR (kind='intent' AND state IN ('open','running'))
					OR (kind='hint' AND created_at >= $2)
				  )
			)`, id, prevUpdated).Scan(&hasPendingWork); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.explorations
		SET status='open',
			summary='',
			deadline_unix=CASE WHEN deadline_unix > 0 AND deadline_unix <= extract(epoch FROM now()) THEN 0 ELSE deadline_unix END,
			updated_at=now()
		WHERE id=$1`, id); err != nil {
		return nil, err
	}
	exp, err := scanExploration(tx.QueryRowContext(ctx, `SELECT `+expCols+progressCols+` FROM public.explorations WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	if err = recordInterruptResume(ctx, tx, id, exp.Revision); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.ExplorationGraph(id).notifyPause()
	return &RestartResult{
		Exploration:    exp,
		PreviousStatus: previous,
		HasPendingWork: hasPendingWork,
	}, nil
}

func (s *AegissStore) ResizeExploration(ctx context.Context, id int64, workers int) error {
	if workers < 1 || workers > MaxExplorationWorkers {
		return errors.New("invalid worker limit")
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkPeriodEdit(ctx, tx, id, workers, false); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE public.explorations SET max_workers=$2,updated_at=now()
 WHERE id=$1 AND status IN ('open','paused')`, id, workers)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return tx.Commit()
}

// ExplorationGraph returns a store handle scoped to one exploration.
func (s *AegissStore) ExplorationGraph(expID int64) *ExplorationStore {
	return &ExplorationStore{store: s, expID: expID}
}

type ExplorationStore struct {
	store *AegissStore
	expID int64
}

func (es *ExplorationStore) ID() int64 { return es.expID }

func (es *ExplorationStore) Root(ctx context.Context) (description, goal string, err error) {
	err = es.store.pool.QueryRowContext(ctx, `SELECT description, goal FROM public.explorations WHERE id=$1`, es.expID).Scan(&description, &goal)
	return description, goal, err
}

func (es *ExplorationStore) OriginFactID(ctx context.Context) (int64, error) {
	var id int64
	err := es.store.pool.QueryRowContext(ctx, `SELECT id FROM public.exploration_nodes WHERE exploration_id=$1 AND kind='fact' AND state='origin' ORDER BY id DESC LIMIT 1`, es.expID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (es *ExplorationStore) AddNode(ctx context.Context, kind string, payload map[string]any, priority int, state, origin string) (int64, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	if kind == NodeKindIntent && (payload["review_of"] != nil || payload["review_goal_id"] != nil) {
		return es.addReview(ctx, raw, priority, origin)
	}
	var id int64
	var q interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	} = es.store.pool
	var tx *sql.Tx
	if kind == NodeKindGoal && (origin == "human" || origin == "user" || origin == "mainagent") {
		tx, err = es.store.pool.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		defer tx.Rollback()
		q = tx
	}
	err = q.QueryRowContext(ctx, `
		INSERT INTO public.exploration_nodes(exploration_id, kind, payload, priority, state, origin,revision)
		SELECT id, $2, $3::jsonb, $4, $5, $6,revision FROM
        (SELECT id,revision FROM public.explorations WHERE id=$1 AND ($7::bigint=0 OR revision=$7) AND ($2 NOT IN ('goal','intent') OR
           (status='open' AND (deadline_unix=0 OR deadline_unix>extract(epoch FROM now())))) FOR UPDATE) AS active
        RETURNING id
	`, es.expID, kind, string(jsonbClean(raw)), priority, state, utf8Clean(origin), ExecutionRevision(ctx)).Scan(&id)
	if tx != nil && err == nil {
		if err = freezeRequirements(ctx, tx, es.expID, false, id); err != nil {
			return 0, err
		}
		err = tx.Commit()
	}
	return id, err
}

func (es *ExplorationStore) Link(ctx context.Context, srcID, dstID int64, rel string) error {
	if srcID <= 0 || dstID <= 0 || srcID == dstID {
		return nil
	}
	_, err := es.store.pool.ExecContext(ctx, `
		INSERT INTO public.exploration_edges(exploration_id, src_id, rel, dst_id)
		SELECT e.id,l.id,$3,r.id FROM public.explorations e JOIN public.exploration_nodes l ON l.exploration_id=e.id AND l.revision=e.revision
 JOIN public.exploration_nodes r ON r.exploration_id=e.id AND r.revision=e.revision
 WHERE e.id=$1 AND l.id=$2 AND r.id=$4 AND ($3<>'proves' OR NOT (r.payload ? 'acceptance'))
 ON CONFLICT (exploration_id, src_id, rel, dst_id) DO NOTHING
	`, es.expID, srcID, rel, dstID)
	return err
}

func (es *ExplorationStore) ListNodes(ctx context.Context) ([]*ExplorationNode, error) {
	return explorationNodes(ctx, es.store.pool, es.expID)
}

func explorationNodes(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id int64) ([]*ExplorationNode, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT `+nodeCols+` FROM public.exploration_nodes
		WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1) ORDER BY id ASC
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ExplorationNode{}
	for rows.Next() {
		n, err := scanExpNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) GetNode(ctx context.Context, id int64) (*ExplorationNode, error) {
	n, err := scanExpNode(es.store.pool.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM public.exploration_nodes WHERE exploration_id=$1 AND id=$2`, es.expID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return n, err
}

func (es *ExplorationStore) ListEdges(ctx context.Context) ([]ExplorationEdge, error) {
	return explorationEdges(ctx, es.store.pool, es.expID)
}

func explorationEdges(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id int64) ([]ExplorationEdge, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT exploration_id, src_id, dst_id, rel, created_at FROM public.exploration_edges
		WHERE exploration_id=$1 AND src_id IN (SELECT id FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1)) ORDER BY src_id, rel, dst_id
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExplorationEdge{}
	for rows.Next() {
		var e ExplorationEdge
		if err := rows.Scan(&e.ExplorationID, &e.SrcID, &e.DstID, &e.Rel, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) UpdateGoalState(ctx context.Context, goalID int64, state, summary string) error {
	var curRaw []byte
	if err := es.store.pool.QueryRowContext(ctx, `SELECT payload FROM public.exploration_nodes WHERE exploration_id=$1 AND id=$2 AND kind='goal'`, es.expID, goalID).Scan(&curRaw); err != nil {
		return err
	}
	m := map[string]any{}
	_ = json.Unmarshal(curRaw, &m)
	if summary != "" {
		m["resolution"] = utf8Clean(summary)
	}
	nextRaw, _ := json.Marshal(m)
	_, err := es.store.pool.ExecContext(ctx, `
		UPDATE public.exploration_nodes
		SET state=$3, payload=$4::jsonb, content_version=content_version+1, updated_at=now(),
			completed_at=CASE WHEN $3 IN ('met','abandoned') THEN now() ELSE NULL END
		WHERE exploration_id=$1 AND id=$2 AND kind='goal' AND revision=(SELECT revision FROM public.explorations WHERE id=$1) AND NOT (payload ? 'acceptance')
	`, es.expID, goalID, state, string(jsonbClean(nextRaw)))
	return err
}

// ClaimNextIntent atomically claims the highest-priority open intent.
func (es *ExplorationStore) ClaimNextIntent(ctx context.Context, owner string) (*ExplorationNode, error) {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var rev int64
	err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 AND status='open' AND ($2::bigint=0 OR revision=$2)
 AND (deadline_unix=0 OR deadline_unix>extract(epoch FROM now())) FOR SHARE`, es.expID, ExecutionRevision(ctx)).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n, err := scanExpNode(tx.QueryRowContext(ctx, `WITH candidate AS (
 SELECT id FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=$3 AND kind='intent' AND state='open'
 ORDER BY priority DESC,id FOR UPDATE SKIP LOCKED LIMIT 1
 ), started AS (
 INSERT INTO public.exploration_attempts(exploration_id,revision,intent_id,owner)
 SELECT $1,$3,id,$2 FROM candidate RETURNING id,intent_id
 )
 UPDATE public.exploration_nodes SET state='running',owner=$2,attempt_id=(SELECT id FROM started),updated_at=now()
 WHERE id=(SELECT intent_id FROM started) RETURNING `+nodeCols, es.expID, owner, rev))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return n, tx.Commit()
}

func (es *ExplorationStore) SetIntentState(ctx context.Context, intentID int64, fromStates []string, toState, reason string) error {
	return es.SetIntentStateWithCause(ctx, intentID, fromStates, toState, reason, "")
}

func (es *ExplorationStore) SetIntentStateWithCause(ctx context.Context, intentID int64, fromStates []string, toState, reason, cause string) error {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Use the same lock order as revision changes and crash recovery.
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 FOR UPDATE`, es.expID).Scan(&rev); err != nil {
		return err
	}
	if attempt := ExecutionAttempt(ctx); attempt > 0 {
		unsafe, err := es.queueInterrupts(ctx, tx, attempt, cause)
		if err != nil {
			return err
		}
		if unsafe {
			if cause == "" {
				cause = "uncertain_operation"
			}
			if err = es.linkPause(ctx, tx, rev, attempt, cause); err != nil {
				return err
			}
			toState, reason = "paused", "verify uncertain operation before resuming"
			if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET status='paused',summary=$2,updated_at=now() WHERE id=$1 AND status IN ('open','paused')`, es.expID, UnconfirmedOperationSummary); err != nil {
				return err
			}
		}
	}
	var attempt int64
	err = tx.QueryRowContext(ctx, `UPDATE public.exploration_nodes
 SET state=$3, blocked_reason=CASE WHEN $3 IN ('blocked','exhausted','stopped','deleted','paused') THEN $4 ELSE '' END,
 delete_reason=CASE WHEN $3='deleted' THEN $4 ELSE delete_reason END,content_version=content_version+1,updated_at=now(),
 completed_at=CASE WHEN $3 IN ('done','blocked','exhausted','stopped','deleted') THEN now() ELSE NULL END
 WHERE exploration_id=$1 AND id=$2 AND kind='intent' AND (coalesce(cardinality($5::text[]),0)=0 OR state=ANY($5))
 AND (state<>'running' OR attempt_id=$6)
 AND EXISTS(SELECT 1 FROM public.explorations e WHERE e.id=$1 AND e.revision=exploration_nodes.revision
 AND ($3<>'open' OR exploration_nodes.state='running' OR e.status='open'))
 RETURNING attempt_id`, es.expID, intentID, toState, utf8Clean(reason), fromStates, ExecutionAttempt(ctx)).Scan(&attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIntentStateConflict
	}
	if err != nil {
		return err
	}
	if attempt != 0 {
		if key, _ := ctx.Value(pauseContextKey{}).(string); cause == "cascade_pause" && key != "" {
			// A delayed peer must not attach itself to a later pause of the same task.
			if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts a SET pause_id=p.id
 FROM public.exploration_pauses p WHERE a.id=$1 AND a.state='running' AND p.id=$2 AND a.exploration_id=p.exploration_id
 AND a.revision=p.revision AND a.pause_id IS NULL`, attempt, key); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts SET state=CASE WHEN $2='open' THEN 'interrupted' ELSE $2 END,finished_at=clock_timestamp(),interrupt_cause=NULLIF($3,'') WHERE id=$1 AND state='running'`, attempt, toState, cause)
		if err != nil {
			return err
		}
	}
	if attempt > 0 && toState == "done" {
		// A later successful retry of the same check on this intent supersedes
		// the notice only. The interrupted receipt is never rewritten.
		if _, err = tx.ExecContext(ctx, `UPDATE public.exploration_interrupts i SET resolution='superseded',resolved_at=now()
  FROM public.execution_receipts r JOIN public.exploration_attempts a ON a.id=r.attempt_id
  WHERE i.exploration_id=$1 AND i.revision=$2 AND i.kind='inspect' AND i.resolved_at IS NULL
  AND r.id=i.event_id AND r.tool='Bash' AND r.target<>'' AND a.intent_id=$3
  AND EXISTS(SELECT FROM public.execution_receipts ok WHERE ok.attempt_id=$4 AND ok.tool=r.tool AND ok.target=r.target AND ok.state='ok' AND ok.exit_code=0 AND ok.started_at>r.finished_at)`, es.expID, rev, intentID, attempt); err != nil {
			return err
		}
	}

	err = tx.Commit()
	if err == nil && (cause == "cascade_pause" || toState == "paused") {
		es.notifyPause()
	}
	return err
}

func (es *ExplorationStore) ResetRunningIntents(ctx context.Context) (int64, error) {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 FOR UPDATE`, es.expID).Scan(&rev); err != nil {
		return 0, err
	}
	// Never replay a write or unverifiable command whose outcome was not observed.
	// Read-only interrupted commands stay open so Planner can inspect the workspace.
	unsafe, err := es.queueInterrupts(ctx, tx, 0, "")
	if err != nil {
		return 0, err
	}
	var pendingApproval bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.approval_requests q JOIN public.exploration_nodes n ON q.intent_id=n.id WHERE q.exploration_id=$1 AND n.revision=$2 AND q.status='pending')`, es.expID, rev).Scan(&pendingApproval); err != nil {
		return 0, err
	}
	if pendingApproval {
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_interrupts(exploration_id,revision,kind,event_id,queued_at)
   SELECT $1,$2,'approval',q.id,clock_timestamp() FROM public.approval_requests q JOIN public.exploration_nodes n ON q.intent_id=n.id
   WHERE q.exploration_id=$1 AND n.revision=$2 AND q.status='pending' ON CONFLICT DO NOTHING`, es.expID, rev); err != nil {
			return 0, err
		}
	}
	uncertain := unsafe || pendingApproval
	if uncertain {
		cause := "recovery"
		if !unsafe {
			cause = "approval"
		}
		if err = es.linkPause(ctx, tx, rev, 0, cause); err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET status='paused',summary=$2,updated_at=now() WHERE id=$1 AND status='open'`, es.expID, UnconfirmedOperationSummary); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state=CASE WHEN $3 THEN 'paused' ELSE 'open' END,owner='',completed_at=NULL,blocked_reason=CASE WHEN $3 THEN 'verify uncertain operation before resuming' ELSE '' END,updated_at=now() WHERE exploration_id=$1 AND revision=$2 AND kind='intent' AND state='running'`, es.expID, rev, uncertain)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_attempts SET state='interrupted',interrupt_cause='recovery',finished_at=clock_timestamp() WHERE exploration_id=$1 AND revision=$2 AND state='running'`, es.expID, rev)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

func (es *ExplorationStore) BumpRound(ctx context.Context) (int64, error) {
	var r int64
	err := es.store.pool.QueryRowContext(ctx, `UPDATE public.explorations SET round_no = round_no + 1, updated_at=now() WHERE id=$1 RETURNING round_no`, es.expID).Scan(&r)
	return r, err
}

func (es *ExplorationStore) ColdStamps(ctx context.Context) (map[int64]*int64, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT id, cold_since_round FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1) AND kind IN ('intent','fact')`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*int64{}
	for rows.Next() {
		var id int64
		var cs *int64
		if err := rows.Scan(&id, &cs); err != nil {
			return nil, err
		}
		out[id] = cs
	}
	return out, rows.Err()
}

func (es *ExplorationStore) ApplyStampOps(ctx context.Context, ops []StampOp) error {
	if len(ops) == 0 {
		return nil
	}
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, o := range ops {
		if o.Set {
			if _, err := tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET cold_since_round=$1 WHERE id=$2 AND exploration_id=$3`, o.Round, o.ID, es.expID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET cold_since_round=NULL WHERE id=$1 AND exploration_id=$2`, o.ID, es.expID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (es *ExplorationStore) ContentVersions(ctx context.Context) (map[int64]int, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT id, content_version FROM public.exploration_nodes WHERE exploration_id=$1`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var v int
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

func (es *ExplorationStore) ActiveDigests(ctx context.Context) ([]*ExplorationNode, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT `+nodeCols+` FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1) AND kind='digest' AND state='active' ORDER BY id`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ExplorationNode{}
	for rows.Next() {
		n, err := scanExpNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) CoveredMembers(ctx context.Context) (map[int64]int64, error) {
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT e.dst_id, e.src_id FROM public.exploration_edges e
		JOIN public.exploration_nodes d ON d.id=e.src_id AND d.exploration_id=e.exploration_id
		WHERE e.exploration_id=$1 AND e.rel='covers' AND d.kind='digest' AND d.state='active'
		ORDER BY e.src_id
	`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var m, d int64
		if err := rows.Scan(&m, &d); err != nil {
			return nil, err
		}
		if _, seen := out[m]; !seen {
			out[m] = d
		}
	}
	return out, rows.Err()
}

func (es *ExplorationStore) AddDigest(ctx context.Context, payload map[string]any, memberIDs []int64) (int64, error) {
	raw, _ := json.Marshal(payload)
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO public.exploration_nodes(exploration_id, kind, payload, priority, state, origin,revision)
 SELECT id, 'digest', $2::jsonb, 0, 'active', 'compactor',revision FROM public.explorations WHERE id=$1 AND ($3::bigint=0 OR revision=$3) RETURNING id
	`, es.expID, string(jsonbClean(raw)), ExecutionRevision(ctx)).Scan(&id); err != nil {
		return 0, err
	}
	for _, m := range memberIDs {
		if m == id {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO public.exploration_edges(exploration_id, src_id, rel, dst_id) VALUES ($1,$2,'covers',$3)
			ON CONFLICT (exploration_id, src_id, rel, dst_id) DO NOTHING
		`, es.expID, id, m); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (es *ExplorationStore) SupersedeDigests(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM public.exploration_edges WHERE exploration_id=$1 AND src_id=$2 AND rel='covers'`, es.expID, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state='superseded', updated_at=now() WHERE exploration_id=$1 AND id=$2 AND kind='digest'`, es.expID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (es *ExplorationStore) DigestMembers(ctx context.Context, digestID int64) ([]int64, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT dst_id FROM public.exploration_edges WHERE exploration_id=$1 AND src_id=$2 AND rel='covers'`, es.expID, digestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, rows.Err()
}

func (es *ExplorationStore) ListConstraints(ctx context.Context) ([]TaskConstraint, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT id, exploration_id, mode, rule, created_at FROM public.task_constraints WHERE exploration_id=$1 ORDER BY id ASC`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskConstraint{}
	for rows.Next() {
		var c TaskConstraint
		if err := rows.Scan(&c.ID, &c.ExplorationID, &c.Mode, &c.Rule, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) AddConstraint(ctx context.Context, mode, rule string) (int64, error) {
	var id int64
	err := es.store.pool.QueryRowContext(ctx, `
		INSERT INTO public.task_constraints(exploration_id, mode, rule)
 SELECT id,$2,$3 FROM public.explorations WHERE id=$1 AND ($4::bigint=0 OR revision=$4) FOR UPDATE RETURNING id
 `, es.expID, mode, utf8Clean(rule), ExecutionRevision(ctx)).Scan(&id)
	return id, err
}

func (es *ExplorationStore) AppendActivity(ctx context.Context, a *Activity) error {
	a.ExplorationID = es.expID
	return appendActivity(ctx, es.store.pool, a)
}
func appendActivity(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, a *Activity) error {
	return q.QueryRowContext(ctx, `
		INSERT INTO public.task_activities(
			exploration_id, intent_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, attempt_id,notice_version
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING id, created_at
	`, a.ExplorationID, a.NodeID, utf8Clean(a.Worker), utf8Clean(a.Kind), utf8Clean(a.Tool), utf8Clean(a.ToolUseID),
		a.IsError, utf8Clean(a.Summary), utf8Clean(a.Detail),
		a.InputTokens, a.OutputTokens, a.CacheReadTokens, a.CacheWriteTokens, a.AttemptID, a.NoticeVersion).Scan(&a.ID, &a.CreatedAt)
}

func (es *ExplorationStore) ListActivities(ctx context.Context, afterID int64, limit int) ([]Activity, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at,notice_version
		FROM public.task_activities
		WHERE exploration_id=$1 AND id > $2
		ORDER BY id ASC LIMIT $3
	`, es.expID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ExplorationID, &a.NodeID, &a.AttemptID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt, &a.NoticeVersion,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type ActivityPageFilter struct {
	Session string
	Before  int64
	Limit   int
	Query   string
}

var ErrInvalidActivitySession = errors.New("invalid_session")

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likeEscape(s string) string {
	return likeEscaper.Replace(s)
}

// ActivityPage returns up to Limit task activities matching f before f.Before
// (0 = newest) in chronological order, and whether older rows exist.
func (es *ExplorationStore) ActivityPage(ctx context.Context, f ActivityPageFilter) ([]Activity, bool, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	conds := []string{"exploration_id=$1", "kind<>'model'"}
	args := []any{es.expID}
	switch f.Session {
	case "", "all":
	case "mainagent":
		conds = append(conds, "worker IN ('human','mainagent')", "kind<>'usage'")
	case "planner":
		conds = append(conds, "worker='planner'", "kind<>'usage'")
	default:
		intentID, err := strconv.ParseInt(f.Session, 10, 64)
		if err != nil || intentID <= 0 {
			return nil, false, ErrInvalidActivitySession
		}
		args = append(args, intentID)
		conds = append(conds, fmt.Sprintf("intent_id=$%d", len(args)), "kind<>'usage'")
	}
	if f.Before > 0 {
		args = append(args, f.Before)
		conds = append(conds, fmt.Sprintf("id<$%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+likeEscape(q)+"%")
		p := len(args)
		conds = append(conds, fmt.Sprintf("(summary ILIKE $%d OR detail ILIKE $%d OR tool ILIKE $%d)", p, p, p))
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT * FROM (
			SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
				summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at,notice_version
			FROM public.task_activities
			WHERE %s
			ORDER BY id DESC LIMIT $%d
		) recent ORDER BY id
	`, strings.Join(conds, " AND "), len(args))
	rows, err := es.store.pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ExplorationID, &a.NodeID, &a.AttemptID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt, &a.NoticeVersion,
		); err != nil {
			return nil, false, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[1:]
	}
	return out, more, nil
}

type SessionModel struct {
	ID    int64  `json:"id"`
	Model string `json:"model"`
}

type ActivitySummary struct {
	LastID    int64                   `json:"last_id"`
	Tokens    int64                   `json:"tokens"`
	Models    map[string]SessionModel `json:"models"`
	Approvals map[string]string       `json:"approvals"`
	Todos     map[string]SessionTodos `json:"todos"`
}

// ActivitySummary returns an ID-bounded snapshot of task token totals, latest
// model selections per session, approval request -> session mappings, and latest todos.
func (es *ExplorationStore) ActivitySummary(ctx context.Context) (ActivitySummary, error) {
	out := ActivitySummary{
		Models:    make(map[string]SessionModel),
		Approvals: make(map[string]string),
		Todos:     make(map[string]SessionTodos),
	}
	if err := es.store.pool.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(id),0),
			COALESCE(SUM(COALESCE(input_tokens,0)+COALESCE(output_tokens,0)) FILTER (WHERE kind='result'),0)
		FROM public.task_activities
		WHERE exploration_id=$1
	`, es.expID).Scan(&out.LastID, &out.Tokens); err != nil {
		return out, err
	}
	if out.LastID == 0 {
		return out, nil
	}
	modelRows, err := es.store.pool.QueryContext(ctx, `
		SELECT DISTINCT ON (session) id, session, summary FROM (
			SELECT id, COALESCE(intent_id::text, worker) AS session, summary
			FROM public.task_activities
			WHERE exploration_id=$1 AND kind='model' AND summary<>'' AND id<=$2
		) m ORDER BY session, id DESC
	`, es.expID, out.LastID)
	if err != nil {
		return out, err
	}
	defer modelRows.Close()
	for modelRows.Next() {
		var sm SessionModel
		var session string
		if err := modelRows.Scan(&sm.ID, &session, &sm.Model); err != nil {
			return out, err
		}
		out.Models[session] = sm
	}
	if err := modelRows.Err(); err != nil {
		return out, err
	}
	appRows, err := es.store.pool.QueryContext(ctx, `
		SELECT COALESCE(intent_id::text, worker), detail
		FROM public.task_activities
		WHERE exploration_id=$1 AND kind='approval_request' AND id<=$2
	`, es.expID, out.LastID)
	if err != nil {
		return out, err
	}
	defer appRows.Close()
	for appRows.Next() {
		var session, detail string
		if err := appRows.Scan(&session, &detail); err != nil {
			return out, err
		}
		var payload struct {
			RequestID int64 `json:"request_id"`
		}
		if err := json.Unmarshal([]byte(detail), &payload); err != nil || payload.RequestID <= 0 {
			continue
		}
		out.Approvals[strconv.FormatInt(payload.RequestID, 10)] = session
	}
	if err := appRows.Err(); err != nil {
		return out, err
	}
	todoRows, err := es.store.pool.QueryContext(ctx, `
		SELECT a.id, COALESCE(a.intent_id::text, a.worker) AS session, a.detail, a.created_at
		FROM public.task_activities a
		WHERE a.exploration_id=$1
		  AND a.kind='tool_use'
		  AND a.tool='TodoWrite'
		  AND a.id<=$2
		  AND NOT EXISTS (
			SELECT 1 FROM public.task_activities r
			WHERE r.exploration_id=$1
			  AND r.kind='tool_result'
			  AND r.tool_use_id=a.tool_use_id
			  AND a.tool_use_id<>''
			  AND r.is_error
		  )
		ORDER BY a.id DESC
	`, es.expID, out.LastID)
	if err != nil {
		return out, err
	}
	defer todoRows.Close()
	for todoRows.Next() {
		var (
			id        int64
			session   string
			detail    string
			createdAt time.Time
		)
		if err := todoRows.Scan(&id, &session, &detail, &createdAt); err != nil {
			return out, err
		}
		if session == "" {
			continue
		}
		if _, exists := out.Todos[session]; exists {
			continue
		}
		items, ok := ParseTodoWriteInput(detail)
		if !ok {
			continue
		}
		out.Todos[session] = SessionTodos{
			ID:        id,
			Items:     items,
			UpdatedAt: createdAt,
		}
	}
	return out, todoRows.Err()
}

func (es *ExplorationStore) ListIntentActivities(ctx context.Context, intentID int64, limit int) ([]Activity, error) {
	return es.IntentActivityPage(ctx, intentID, 0, limit)
}

// Select the tail first, then replay in chronological order. The exclusive
// cursor stays stable even as the worker appends more activities.
func (es *ExplorationStore) IntentActivityPage(ctx context.Context, intentID, before int64, limit int) ([]Activity, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT * FROM (
			SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
				summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
			FROM public.task_activities
			WHERE exploration_id=$1 AND intent_id=$2 AND kind NOT IN ('model','usage')
			  AND ($4::bigint=0 OR id<$4)
			ORDER BY id DESC LIMIT $3
		) recent ORDER BY id
	`, es.expID, intentID, limit, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ExplorationID, &a.NodeID, &a.AttemptID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Keep output and counts independent of which trace page was fetched.
type IntentSummary struct {
	Count                     int
	Latest, Output, LastError string
}

func (es *ExplorationStore) IntentSummary(ctx context.Context, intent int64) (IntentSummary, error) {
	var a IntentSummary
	err := es.store.pool.QueryRowContext(ctx, `WITH steps AS (
 SELECT id,kind,summary,detail,is_error FROM public.task_activities
 WHERE exploration_id=$1 AND intent_id=$2 AND kind NOT IN ('usage','model'))
 SELECT count(*),
 coalesce((SELECT summary FROM steps ORDER BY id DESC LIMIT 1),''),
 coalesce((SELECT coalesce(nullif(detail,''),summary) FROM steps WHERE kind IN ('result','text') ORDER BY id DESC LIMIT 1),''),
 coalesce((SELECT summary FROM steps WHERE is_error ORDER BY id DESC LIMIT 1),'')
 FROM steps`, es.expID, intent).Scan(&a.Count, &a.Latest, &a.Output, &a.LastError)
	return a, err
}

func (es *ExplorationStore) SearchActivities(ctx context.Context, query string, excludeNodeID int64, limit int) ([]Activity, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := "%" + strings.TrimSpace(query) + "%"
	rows, err := es.store.pool.QueryContext(ctx, `
		SELECT id, exploration_id, intent_id, attempt_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
		FROM public.task_activities
		WHERE exploration_id=$1 AND kind <> 'model'
		  AND intent_id IS NOT NULL AND intent_id <> $2
		  AND (summary ILIKE $3 OR detail ILIKE $3 OR tool ILIKE $3)
		ORDER BY id DESC LIMIT $4
	`, es.expID, excludeNodeID, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ExplorationID, &a.NodeID, &a.AttemptID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (es *ExplorationStore) RequeueBlockedIntents(ctx context.Context) (int64, error) {
	res, err := es.store.pool.ExecContext(ctx, `
		UPDATE public.exploration_nodes
		SET state='open', owner='', blocked_reason='', completed_at=NULL, content_version=content_version+1, updated_at=now()
		WHERE exploration_id=$1 AND revision=(SELECT revision FROM public.explorations WHERE id=$1) AND kind='intent' AND state='blocked'
        AND EXISTS (SELECT 1 FROM public.explorations WHERE id=$1 AND status='open')
	`, es.expID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ApprovalStates resolves historical activity cards against current decisions.
func (es *ExplorationStore) ApprovalStates(ctx context.Context) (map[int64]string, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT id,status FROM public.approval_requests WHERE exploration_id=$1`, es.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[int64]string)
	for rows.Next() {
		var id int64
		var status string
		if err := rows.Scan(&id, &status); err != nil {
			return nil, err
		}
		states[id] = status
	}
	return states, rows.Err()
}
