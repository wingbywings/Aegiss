package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/wingbywings/Aegiss/internal/evolution"
)

type PlannerProfile struct {
	ID int64 `json:"id,string"`
	evolution.PlannerProfile
	Digest string `json:"sha256"`
}

const plannerProfileFields = "id,definition,digest"

func scanPlannerProfile(row aegissScanner) (PlannerProfile, error) {
	var p PlannerProfile
	var raw []byte
	err := row.Scan(&p.ID, &raw, &p.Digest)
	if err == nil {
		err = json.Unmarshal(raw, &p.PlannerProfile)
	}
	return p, err
}

func (s *AegissStore) CreatePlannerProfile(ctx context.Context, project int64, key string, def evolution.PlannerProfile) (PlannerProfile, error) {
	var profile PlannerProfile
	if err := def.Validate(); err != nil {
		return profile, err
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return profile, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return profile, err
	}
	defer tx.Rollback()
	if err = lockPlannerProject(ctx, tx, project); err != nil {
		return profile, err
	}
	hash := sha256.Sum256(raw)
	request := aegissRequest{project: &project, action: "planner-profile-create", key: key, hash: hash}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return profile, err
	}
	if prior != 0 {
		return scanPlannerProfile(tx.QueryRowContext(ctx, `SELECT `+plannerProfileFields+` FROM public.planner_profiles WHERE project_id=$1 AND id=$2`, project, prior))
	}
	profile, err = scanPlannerProfile(tx.QueryRowContext(ctx, `INSERT INTO public.planner_profiles(project_id,definition,digest)
  VALUES($1,$2,$3) RETURNING `+plannerProfileFields, project, raw, fmt.Sprintf("%x", hash)))
	if err != nil {
		return profile, err
	}
	if err = request.complete(ctx, tx, profile.ID); err != nil {
		return profile, err
	}
	return profile, tx.Commit()
}

func (s *AegissStore) PlannerProfiles(ctx context.Context, project, after int64, limit int) ([]PlannerProfile, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+plannerProfileFields+` FROM public.planner_profiles
 WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanPlannerProfile)
}

type PlannerSwitch struct {
	ID           int64   `json:"id,string"`
	Epoch        int     `json:"epoch"`
	Active       *int64  `json:"active_id,string,omitempty"`
	Previous     *int64  `json:"previous_id,string,omitempty"`
	Binding      *string `json:"-"`
	PriorBinding *string `json:"-"`
	Check        *int64  `json:"check_id,string,omitempty"`
	Rollout      int     `json:"rollout"`
	Decision     string  `json:"decision,omitempty"`
}

const switchFields = "id,epoch,active_id,previous_id,active_binding,previous_binding,check_id,rollout,decision"

func scanPlannerSwitch(row aegissScanner) (PlannerSwitch, error) {
	var head PlannerSwitch
	err := row.Scan(&head.ID, &head.Epoch, &head.Active, &head.Previous, &head.Binding, &head.PriorBinding, &head.Check, &head.Rollout, &head.Decision)
	return head, err
}

type plannerReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func latestPlannerSwitch(ctx context.Context, q plannerReader, project int64) (PlannerSwitch, error) {
	head, err := scanPlannerSwitch(q.QueryRowContext(ctx, `SELECT `+switchFields+` FROM public.planner_profile_switches WHERE project_id=$1 ORDER BY epoch DESC LIMIT 1`, project))
	if errors.Is(err, sql.ErrNoRows) {
		return PlannerSwitch{Epoch: 1, Rollout: 100}, nil
	}
	return head, err
}

func (s *AegissStore) PlannerStatus(ctx context.Context, project int64) (PlannerSwitch, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return PlannerSwitch{}, err
	}
	return latestPlannerSwitch(ctx, s.pool, project)
}

func lockPlannerProject(ctx context.Context, tx *sql.Tx, project int64) error {
	var id int64
	return tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR NO KEY UPDATE`, project).Scan(&id)
}

type PlannerCheck struct {
	ID       int64                    `json:"id,string"`
	Profile  int64                    `json:"profile_id,string"`
	Baseline *int64                   `json:"baseline_id,string,omitempty"`
	Epoch    int                      `json:"baseline_epoch"`
	Binding  string                   `json:"binding"`
	State    string                   `json:"state"`
	Report   *evolution.PlannerReport `json:"report,omitempty"`
	Digest   string                   `json:"sha256,omitempty"`
	Created  time.Time                `json:"created_at"`
}

const plannerCheckFields = "id,profile_id,baseline_id,baseline_epoch,binding,state,report,coalesce(digest,''),created_at"

func scanPlannerCheck(row aegissScanner) (PlannerCheck, error) {
	var c PlannerCheck
	var raw []byte
	err := row.Scan(&c.ID, &c.Profile, &c.Baseline, &c.Epoch, &c.Binding, &c.State, &raw, &c.Digest, &c.Created)
	if err == nil && raw != nil {
		c.Report = &evolution.PlannerReport{}
		err = json.Unmarshal(raw, c.Report)
	}
	return c, err
}

func (s *AegissStore) PlannerChecks(ctx context.Context, project, profile, after int64, limit int) ([]PlannerCheck, error) {
	if _, err := scanPlannerProfile(s.pool.QueryRowContext(ctx, `SELECT `+plannerProfileFields+` FROM public.planner_profiles WHERE project_id=$1 AND id=$2`, project, profile)); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+plannerCheckFields+` FROM public.planner_profile_checks
 WHERE project_id=$1 AND profile_id=$2 AND id>$3 ORDER BY id LIMIT $4`, project, profile, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanPlannerCheck)
}

func (s *AegissStore) BeginPlannerCheck(ctx context.Context, project, id int64, key, binding string, timeout time.Duration) (PlannerCheck, []PlannerProfile, error) {
	var c PlannerCheck
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return c, nil, err
	}
	defer tx.Rollback()
	if err = lockPlannerProject(ctx, tx, project); err != nil {
		return c, nil, err
	}
	req, err := memoryRequest(project, fmt.Sprintf("planner-check:%d", id), key, binding)
	if err != nil {
		return c, nil, err
	}
	prior, err := req.reserve(ctx, tx)
	if err != nil {
		return c, nil, err
	}
	if prior != 0 {
		c, err = scanPlannerCheck(tx.QueryRowContext(ctx, `SELECT `+plannerCheckFields+` FROM public.planner_profile_checks WHERE project_id=$1 AND id=$2`, project, prior))
		return c, nil, err
	}
	head, err := latestPlannerSwitch(ctx, tx, project)
	if err != nil {
		return c, nil, err
	}
	if head.Rollout < 100 {
		return c, nil, ErrAegissConflict
	}
	// A deployment change disqualifies the active profile. The effective baseline is then the standard planner.
	baselineID := head.Active
	if head.Binding != nil && *head.Binding != binding {
		baselineID = nil
	}
	before := PlannerProfile{}
	if baselineID != nil {
		before, err = scanPlannerProfile(tx.QueryRowContext(ctx, `SELECT `+plannerProfileFields+` FROM public.planner_profiles WHERE project_id=$1 AND id=$2`, project, *baselineID))
		if err != nil {
			return c, nil, err
		}
	}
	after, err := scanPlannerProfile(tx.QueryRowContext(ctx, `SELECT `+plannerProfileFields+` FROM public.planner_profiles WHERE project_id=$1 AND id=$2`, project, id))
	if err != nil {
		return c, nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.planner_profile_checks SET state='inconclusive' WHERE project_id=$1 AND state='evaluating' AND lease_until<=clock_timestamp()`, project); err != nil {
		return c, nil, err
	}
	c, err = scanPlannerCheck(tx.QueryRowContext(ctx, `INSERT INTO public.planner_profile_checks(project_id,profile_id,baseline_id,baseline_epoch,binding,lease_until)
 VALUES($1,$2,$3,$4,$5,clock_timestamp()+$6*interval '1 millisecond') ON CONFLICT(project_id) WHERE state='evaluating'
 DO NOTHING RETURNING `+plannerCheckFields, project, id, baselineID, head.Epoch, binding, (timeout + 20*time.Second).Milliseconds()))
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil, ErrAegissConflict
	}
	if err != nil {
		return c, nil, err
	}
	if err = req.complete(ctx, tx, c.ID); err != nil {
		return c, nil, err
	}
	return c, []PlannerProfile{before, after}, tx.Commit()
}

func (s *AegissStore) FinishPlannerCheck(ctx context.Context, project int64, c PlannerCheck, report evolution.PlannerReport) (PlannerCheck, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return c, err
	}
	receipt, err := json.Marshal([]any{c.ID, project, c.Profile, c.Baseline, c.Epoch, c.Binding, report})
	if err != nil {
		return c, err
	}
	saved, err := scanPlannerCheck(s.pool.QueryRowContext(ctx, `UPDATE public.planner_profile_checks SET state=$3,report=$4,digest=$5
 WHERE project_id=$1 AND id=$2 AND state='evaluating' AND lease_until>clock_timestamp() RETURNING `+plannerCheckFields,
		project, c.ID, report.Result(), raw, fmt.Sprintf("%x", sha256.Sum256(receipt))))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrAegissStale
	}
	return saved, err
}

type PlannerDecision struct {
	Action  string `json:"action"`
	Check   int64  `json:"check_id,string,omitempty"`
	Digest  string `json:"check_sha256,omitempty"`
	Rollout int    `json:"rollout,omitempty"`
}

func (s *AegissStore) DecidePlannerProfile(ctx context.Context, project int64, epoch int, key, binding string, d PlannerDecision) (PlannerSwitch, error) {
	var head PlannerSwitch
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return head, err
	}
	defer tx.Rollback()
	if err = lockPlannerProject(ctx, tx, project); err != nil {
		return head, err
	}
	req, err := memoryRequest(project, "planner-profile-decision", key, []any{epoch, d})
	if err != nil {
		return head, err
	}
	prior, err := req.reserve(ctx, tx)
	if err != nil {
		return head, err
	}
	if prior != 0 {
		return scanPlannerSwitch(tx.QueryRowContext(ctx, `SELECT `+switchFields+` FROM public.planner_profile_switches WHERE project_id=$1 AND id=$2`, project, prior))
	}
	head, err = latestPlannerSwitch(ctx, tx, project)
	if err != nil {
		return head, err
	}
	if epoch != head.Epoch {
		return head, ErrAegissStale
	}
	switch d.Action {
	case "rollback":
		if d.Check != 0 || d.Digest != "" || d.Rollout != 0 {
			return head, evolution.ErrInvalid
		}
		if head.Active == nil {
			return head, ErrAegissConflict
		}
		head.Active, head.Binding = head.Previous, head.PriorBinding
		head.Previous, head.PriorBinding, head.Check = nil, nil, nil
		head.Rollout = 100
	case "activate":
		if d.Check <= 0 || len(d.Digest) != 64 || d.Rollout < 1 || d.Rollout > 100 {
			return head, evolution.ErrInvalid
		}
		check, err := scanPlannerCheck(tx.QueryRowContext(ctx, `SELECT `+plannerCheckFields+` FROM public.planner_profile_checks WHERE project_id=$1 AND id=$2`, project, d.Check))
		if err != nil {
			return head, err
		}
		if check.Digest != d.Digest || check.State != "qualified" || check.Binding != binding {
			return head, ErrAegissConflict
		}
		switch {
		case head.Check != nil && *head.Check == check.ID:
			if d.Rollout <= head.Rollout {
				return head, ErrAegissConflict
			}
		case head.Rollout == 100 && check.Epoch == head.Epoch:
			head.Previous, head.PriorBinding = head.Active, head.Binding
			head.Active, head.Binding, head.Check = &check.Profile, &check.Binding, &check.ID
		default:
			return head, ErrAegissStale
		}
		head.Rollout = d.Rollout
	default:
		return head, evolution.ErrInvalid
	}
	head, err = scanPlannerSwitch(tx.QueryRowContext(ctx, `INSERT INTO public.planner_profile_switches
 (project_id,epoch,active_id,previous_id,active_binding,previous_binding,check_id,rollout,decision)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+switchFields, project, epoch+1, head.Active, head.Previous, head.Binding, head.PriorBinding, head.Check, head.Rollout, d.Action))
	if err != nil {
		return head, err
	}
	if err = req.complete(ctx, tx, head.ID); err != nil {
		return head, err
	}
	return head, tx.Commit()
}

type RunPlannerProfile struct {
	ID         *int64                   `json:"profile_id,string,omitempty"`
	Epoch      int                      `json:"epoch"`
	Binding    string                   `json:"binding,omitempty"`
	Definition evolution.PlannerProfile `json:"definition,omitzero"`
}

func readRunPlannerProfile(ctx context.Context, q plannerReader, project, run int64) (RunPlannerProfile, error) {
	var pinned RunPlannerProfile
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT r.profile_id,r.epoch,coalesce(r.binding,''),p.definition
 FROM public.run_planner_profiles r LEFT JOIN public.planner_profiles p ON (p.project_id,p.id)=(r.project_id,r.profile_id)
 WHERE r.project_id=$1 AND r.run_id=$2`, project, run).Scan(&pinned.ID, &pinned.Epoch, &pinned.Binding, &raw)
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &pinned.Definition)
	}
	return pinned, err
}

func (s *AegissStore) RunPlannerProfile(ctx context.Context, project, run int64) (RunPlannerProfile, error) {
	if _, err := s.GetProjectRun(ctx, project, run); err != nil {
		return RunPlannerProfile{}, err
	}
	p, err := readRunPlannerProfile(ctx, s.pool, project, run)
	if errors.Is(err, sql.ErrNoRows) {
		return RunPlannerProfile{Epoch: 1}, nil
	}
	return p, err
}

func pinPlannerProfile(ctx context.Context, tx *sql.Tx, run ProjectRun) error {
	head, err := latestPlannerSwitch(ctx, tx, run.ProjectID)
	if err != nil {
		return err
	}
	id, binding := head.Active, head.Binding
	if run.ID%100 >= int64(head.Rollout) {
		id, binding = head.Previous, head.PriorBinding
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.run_planner_profiles(project_id,run_id,profile_id,binding,epoch)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT(project_id,run_id) DO NOTHING`, run.ProjectID, run.ID, id, binding, head.Epoch)
	return err
}
