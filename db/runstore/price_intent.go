package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// The dispatch selector lives in the operator-only origin column. Planner
// payloads, hints, model output and MCP arguments cannot opt in.
const PriceIntentOrigin = "operator-price-v1"

const NativeIntentOrigin = "operator-native-v1"

var ErrOperatorDispatch = errors.New("operator dispatch needs an unrestricted manual task and a fresh authorization")

// Use the task row as the serialization point for idempotency and revisions.
// A scheduled period must not escape the period ledger via a separate client.
func (es *ExplorationStore) QueuePriceIntent(ctx context.Context, rev int64, key string, job json.RawMessage) (int64, error) {
	return es.queueOperatorIntent(ctx, rev, key, job, PriceIntentOrigin, "comparison", "Compare supplied prices and deliver a locally verified report")
}

func (es *ExplorationStore) QueueNativeIntent(ctx context.Context, rev int64, key string, job json.RawMessage) (int64, error) {
	return es.queueOperatorIntent(ctx, rev, key, job, NativeIntentOrigin, "native_job", "Run a user-authorized external agent on supplied inputs")
}

func (es *ExplorationStore) queueOperatorIntent(ctx context.Context, rev int64, key string, job json.RawMessage, origin, field, summary string) (int64, error) {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE id=$1 AND revision=$2 FOR UPDATE`, es.expID, rev).Scan(&id); err != nil {
		return 0, err
	}
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT id,revision=$5 AND payload->($6::text)=$4::jsonb FROM public.exploration_nodes
 WHERE exploration_id=$1 AND origin=$2 AND payload->>'request_digest'=$3`, es.expID, origin, key, job, rev, field).Scan(&id, &same)
	if err == nil {
		if !same {
			return 0, ErrOperatorDispatch
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err = es.operatorEligible(ctx, tx, rev); err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.exploration_nodes(exploration_id,revision,kind,priority,state,origin,payload)
 VALUES($1,$2,'intent',100,'open',$3,jsonb_build_object('summary',$6::text,$7::text,$4::jsonb,'request_digest',$5::text))
 RETURNING id`, es.expID, rev, origin, job, key, summary, field).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (es *ExplorationStore) operatorEligible(ctx context.Context, tx *sql.Tx, rev int64) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.explorations e
 WHERE e.id=$1 AND e.revision=$2 AND e.status='open' AND (deadline_unix=0 OR deadline_unix>extract(epoch FROM clock_timestamp()))
 AND NOT EXISTS(SELECT FROM public.research_fires WHERE exploration_id=e.id AND NOT in_place)
 AND NOT EXISTS(SELECT FROM public.task_constraints WHERE exploration_id=e.id)
 AND NOT EXISTS(SELECT FROM public.approval_requests WHERE exploration_id=e.id AND status='pending')
 AND NOT EXISTS(SELECT FROM public.exploration_nodes WHERE exploration_id=e.id AND revision=e.revision AND kind='goal'
 AND (payload->'acceptance' IS NOT NULL AND payload->'acceptance'<>'{}'::jsonb OR payload->>'pending_confirmation'='true')))`, es.expID, rev).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrOperatorDispatch
	}
	return nil
}

// Mark before launching. A pause, crash or manual reopen cannot silently
// spend another model request on an already authorized intent.
func (es *ExplorationStore) CheckOperatorClaim(ctx context.Context, n *ExplorationNode, begin bool) error {
	if n.Origin != PriceIntentOrigin && n.Origin != NativeIntentOrigin {
		return ErrOperatorDispatch
	}
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE id=$1 FOR UPDATE`, es.expID).Scan(&id); err != nil {
		return err
	}
	if err = es.operatorEligible(ctx, tx, n.Revision); err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `UPDATE public.exploration_nodes SET payload=payload||jsonb_build_object('authorized_attempt',$4::bigint)
 WHERE exploration_id=$1 AND id=$2 AND revision=$3 AND attempt_id=$4 AND state='running' AND origin=$5 AND owner=$6
 AND (payload-'authorized_attempt')=($8::jsonb-'authorized_attempt')
 AND CASE WHEN $7 THEN NOT (payload ? 'authorized_attempt') ELSE payload->>'authorized_attempt'=$4::bigint::text END RETURNING id`,
		es.expID, n.ID, n.Revision, n.AttemptID, n.Origin, n.Owner, begin, n.Payload).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOperatorDispatch
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (es *ExplorationStore) PriceRuns(ctx context.Context, before int64) ([]json.RawMessage, error) {
	return es.operatorRuns(ctx, before, PriceIntentOrigin, "comparison", "price_run")
}
func (es *ExplorationStore) NativeRuns(ctx context.Context, before int64) ([]json.RawMessage, error) {
	return es.operatorRuns(ctx, before, NativeIntentOrigin, "native_job", "native_run")
}
func (es *ExplorationStore) operatorRuns(ctx context.Context, before int64, origin, field, kind string) ([]json.RawMessage, error) {
	rows, err := es.store.pool.QueryContext(ctx, `SELECT jsonb_build_object('intent_id',n.id,'revision',n.revision,'state',n.state,'reason',n.blocked_reason,
 'backend',n.payload->($4::text)->'backend','mode',n.payload->($4::text)->'mode','attempt_id',n.payload->'authorized_attempt','result',a.detail::jsonb)
 FROM public.exploration_nodes n LEFT JOIN LATERAL (SELECT detail FROM public.task_activities
 WHERE exploration_id=n.exploration_id AND intent_id=n.id AND kind=$5 AND worker='system'
 AND attempt_id=coalesce((n.payload->>'authorized_attempt')::bigint,n.attempt_id) ORDER BY id DESC LIMIT 1)a ON true
 WHERE n.exploration_id=$1 AND n.origin=$2 AND ($3::bigint=0 OR n.id<$3) ORDER BY n.id DESC LIMIT 100`, es.expID, origin, before, field, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var row json.RawMessage
		if err = rows.Scan(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
