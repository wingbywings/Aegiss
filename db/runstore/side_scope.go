package runstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/wingbywings/Aegiss/sidequestion"
)

type SideScope struct {
	sidequestion.Parent
	Project    int64 `json:"-"`
	Historical bool  `json:"historical"`
}

// Resolve once before subscribing or admitting a question. The server owns
// the key. An explicit attempt can refer to a stopped or superseded run.
func (s *AegissStore) ResolveSideScope(ctx context.Context, p sidequestion.Parent) (SideScope, error) {
	var scope SideScope
	var err error
	if p.ApprovalID != 0 || p.Revision < 0 || p.AttemptID < 0 || p.IntentID < 0 {
		return scope, ErrSideParentGone
	}
	switch {
	case p.ConversationID > 0 && p.ExplorationID == 0 && p.IntentID == 0 && p.AttemptID == 0 && p.Revision == 0:
		err = s.pool.QueryRowContext(ctx, `SELECT coalesce(project_id,0) FROM public.conversations WHERE id=$1`, p.ConversationID).Scan(&scope.Project)
	case p.ExplorationID > 0 && p.ConversationID == 0:
		p.TaskID = p.ExplorationID
		var rev, attempt int64
		if p.IntentID > 0 {
			p.Role = ""
			err = s.pool.QueryRowContext(ctx, `SELECT e.project_id,n.revision,
 CASE WHEN n.state='open' THEN 0 ELSE n.attempt_id END, n.revision<>e.revision OR n.state='stopped'
 FROM public.exploration_nodes n JOIN public.explorations e ON e.id=n.exploration_id
 WHERE e.id=$1 AND n.id=$2 AND n.kind='intent' AND n.state<>'deleted'
 AND ($3::bigint=0 OR EXISTS(SELECT 1 FROM public.exploration_attempts a WHERE a.exploration_id=e.id
 AND a.intent_id=n.id AND a.revision=n.revision AND a.id=$3))`, p.ExplorationID, p.IntentID, p.AttemptID).Scan(&scope.Project, &rev, &attempt, &scope.Historical)
			if p.AttemptID == 0 {
				if p.Revision != 0 && attempt != 0 {
					return scope, ErrAegissStale
				}
				p.AttemptID = attempt
			} else if p.AttemptID != attempt {
				scope.Historical = true
			}
		} else {
			if p.AttemptID != 0 || (p.Role != "mainagent" && p.Role != "planner") {
				return scope, ErrSideParentGone
			}
			err = s.pool.QueryRowContext(ctx, `SELECT project_id,revision FROM public.explorations WHERE id=$1`, p.ExplorationID).Scan(&scope.Project, &rev)
		}
		if err == nil && p.Revision != 0 && p.Revision != rev {
			return scope, ErrAegissStale
		}
		p.Revision = rev
	default:
		return scope, ErrSideParentGone
	}
	if errors.Is(err, sql.ErrNoRows) {
		return scope, ErrSideParentGone
	}
	scope.Parent = p
	return scope, err
}

type SideAttempt struct {
	ID    int64  `json:"id"`
	State string `json:"state"`
}

func (s *AegissStore) SideAttempts(ctx context.Context, scope SideScope) ([]SideAttempt, error) {
	if scope.IntentID == 0 {
		return nil, nil
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT id,state FROM public.exploration_attempts
 WHERE exploration_id=$1 AND revision=$2 AND intent_id=$3 ORDER BY id DESC LIMIT 100`, scope.ExplorationID, scope.Revision, scope.IntentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []SideAttempt
	for rows.Next() {
		var a SideAttempt
		if err := rows.Scan(&a.ID, &a.State); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// Pre-upgrade records lack attribution. Keep them viewable without loading
// their snapshots or memory into a versioned request.
func (s *AegissStore) SideArchives(ctx context.Context, scope SideScope) ([]int64, error) {
	if scope.ExplorationID == 0 {
		return nil, nil
	}
	old := scope.Parent
	old.Revision, old.AttemptID = 0, 0
	rows, err := s.pool.QueryContext(ctx, `SELECT DISTINCT coalesce((snapshot->'parent'->>'revision')::bigint,0) AS rev
 FROM public.side_question_sessions s WHERE exploration_id=$1 AND
 (session_key=$2 OR ($3::bigint=0 AND snapshot->'parent'->>'role'=$4 AND (snapshot->'parent'->>'revision')::bigint<$5))
 AND EXISTS(SELECT FROM public.side_question_requests r WHERE r.session_key=s.session_key)
 ORDER BY rev DESC LIMIT 100`, scope.ExplorationID, old.Key(), scope.IntentID, scope.Role, scope.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []int64
	for rows.Next() {
		var rev int64
		if err := rows.Scan(&rev); err != nil {
			return nil, err
		}
		list = append(list, rev)
	}
	return list, rows.Err()
}
