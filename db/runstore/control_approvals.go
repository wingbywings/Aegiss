package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/wingbywings/Aegiss/internal/policy"
)

const OwnerControlActor = "owner"

var ErrControlDenied = errors.New("run control denied by policy")

type ControlPolicy struct {
	Revision int64  `json:"revision"`
	Pause    string `json:"pause"`
	Resume   string `json:"resume"`
	Cancel   string `json:"cancel"`
}

func (p ControlPolicy) Valid() bool {
	for _, effect := range []string{p.Pause, p.Resume, p.Cancel} {
		if effect != "allow" && effect != "deny" {
			return false
		}
	}
	return true
}

const controlPolicyFields = "control_policy_revision,control_pause,control_resume,control_cancel"

func scanControlPolicy(row aegissScanner) (ControlPolicy, error) {
	var p ControlPolicy
	err := row.Scan(&p.Revision, &p.Pause, &p.Resume, &p.Cancel)
	return p, err
}

func (s *AegissStore) GetControlPolicy(ctx context.Context, project int64) (ControlPolicy, error) {
	return scanControlPolicy(s.pool.QueryRowContext(ctx, `SELECT `+controlPolicyFields+`
		FROM public.projects WHERE id=$1`, project))
}

func (s *AegissStore) UpdateControlPolicy(ctx context.Context, project int64, next ControlPolicy) (ControlPolicy, error) {
	if !next.Valid() || next.Revision <= 0 {
		return ControlPolicy{}, ErrAegissConflict
	}
	result, err := scanControlPolicy(s.pool.QueryRowContext(ctx, `UPDATE public.projects
		SET control_policy_revision=control_policy_revision+CASE WHEN (control_pause,control_resume,control_cancel) IS DISTINCT FROM ($3::text,$4::text,$5::text) THEN 1 ELSE 0 END,
		control_pause=$3, control_resume=$4, control_cancel=$5
		WHERE id=$1 AND control_policy_revision=$2 RETURNING `+controlPolicyFields,
		project, next.Revision, next.Pause, next.Resume, next.Cancel))
	if errors.Is(err, sql.ErrNoRows) {
		if _, lookupErr := s.GetControlPolicy(ctx, project); lookupErr != nil {
			return ControlPolicy{}, lookupErr
		}
		return ControlPolicy{}, ErrAegissStale
	}
	return result, err
}

type RunControl struct {
	Actor    string
	Revision int64
	Key      string
	Action   string
	Reason   string
}

func (c RunControl) Valid() bool {
	return c.Actor != "" && c.Revision > 0 && len(c.Key) > 0 && len(c.Key) <= 128 && len(c.Reason) <= 4096 &&
		(c.Action == "pause" || c.Action == "resume" || c.Action == "cancel")
}

type controlOperation struct {
	Action, Reason, actor, State string
	RunRevision                  int64
	result                       []byte
}

func getControlOperation(ctx context.Context, tx *sql.Tx, run ProjectRun, key string) (controlOperation, error) {
	var op controlOperation
	err := tx.QueryRowContext(ctx, `SELECT action,reason,actor,run_revision,state,result
		FROM public.run_control_operations WHERE project_id=$1 AND run_id=$2 AND request_key=$3`, run.ProjectID, run.ID, key).Scan(&op.Action, &op.Reason, &op.actor, &op.RunRevision, &op.State, &op.result)
	return op, err
}

func lockRunControl(ctx context.Context, tx *sql.Tx, project, id int64) (ControlPolicy, ProjectRun, error) {
	// Take the policy lock first. A successful policy update and each new
	// authorization therefore have a single order even across processes.
	p, err := scanControlPolicy(tx.QueryRowContext(ctx, `SELECT `+controlPolicyFields+`
		FROM public.projects WHERE id=$1 FOR SHARE`, project))
	if err != nil {
		return p, ProjectRun{}, err
	}
	run, err := scanProjectRun(tx.QueryRowContext(ctx, `SELECT `+runFields+`
		FROM public.runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	return p, run, err
}

func (p ControlPolicy) evaluate(run ProjectRun, c RunControl) policy.Decision {
	effects := map[string]string{"pause": p.Pause, "resume": p.Resume, "cancel": p.Cancel}
	access := map[string]policy.Access{"pause": policy.Write, "resume": policy.Write, "cancel": policy.Write}
	scope := policy.Scope{
		SubjectID: c.Actor, ProjectID: fmt.Sprint(run.ProjectID), RunID: fmt.Sprint(run.ID), Mode: policy.Execute,
		ResourceID: "run/" + fmt.Sprint(run.ID), NodeID: "control-plane",
		CapabilityDigest: fmt.Sprintf("%x", sha256.Sum256([]byte("aegiss.run.control.v1"))),
	}
	op := policy.Operation{
		Scope: scope, IntentID: "run-control", OperationID: c.Key, Action: c.Action,
		TargetVersion:    fmt.Sprintf("%d/%d", run.Revision, run.Generation),
		ParametersDigest: fmt.Sprintf("%x", controlRequestHash(c)),
	}
	snapshot := policy.Snapshot{Scope: scope, Revision: fmt.Sprint(p.Revision), Actions: access}
	for i := range snapshot.Layers {
		snapshot.Layers[i].Preset = policy.Allow
	}
	snapshot.Layers[policy.Project].Preset = policy.Deny
	if effects[c.Action] == "allow" {
		snapshot.Layers[policy.Project].Preset = policy.Allow
	}
	return snapshot.Evaluate(op)
}

func controlRequestHash(c RunControl) [sha256.Size]byte {
	// Keep the original digest for idempotency records written by schema 2.
	return sha256.Sum256(fmt.Appendf(nil, "%d\n%s\n%s", c.Revision, c.Action, c.Reason))
}

func dbClock(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now, err
}

func validateControlReplay(op controlOperation, c RunControl) error {
	if op.actor != c.Actor || op.RunRevision != c.Revision || op.Action != c.Action || op.Reason != c.Reason {
		return ErrAegissConflict
	}
	return nil
}

func recordedControl(ctx context.Context, tx *sql.Tx, run ProjectRun, c RunControl) (bool, error) {
	var old []byte
	err := tx.QueryRowContext(ctx, `SELECT request_hash FROM public.request_keys
		WHERE project_id=$1 AND account_id=1 AND action=$2 AND key=$3 AND effect_id=$4`,
		run.ProjectID, fmt.Sprintf("control-run:%d", run.ID), c.Key, run.ID).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	hash := controlRequestHash(c)
	if string(old) != string(hash[:]) {
		return false, ErrAegissConflict
	}
	return true, nil
}

func recordAppliedControl(ctx context.Context, tx *sql.Tx, run ProjectRun, p ControlPolicy, c RunControl) error {
	raw, err := json.Marshal(run)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.run_control_operations
			(project_id,run_id,request_key,actor,run_revision,policy_revision,action,reason,state,applied_at,result)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'applied',clock_timestamp(),$9)`,
		run.ProjectID, run.ID, c.Key, c.Actor, c.Revision, p.Revision, c.Action, c.Reason, raw)
	return err
}

// MCPControlActor binds control retries to the authenticated write token.
func MCPControlActor(fingerprint [sha256.Size]byte) string {
	return fmt.Sprintf("mcp:%x", fingerprint)
}
