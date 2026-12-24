package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

// Acceptance is set only by the operator. All specified checks are mandatory.
type Acceptance struct {
	File       string `json:"file,omitempty"`
	Command    string `json:"command,omitempty"`
	URL        string `json:"url,omitempty"`
	ArtifactID int64  `json:"artifact_id,omitempty"`
	Review     bool   `json:"review,omitempty"`
	Confirm    bool   `json:"confirm,omitempty"`
}

func (a Acceptance) Validate() error {
	if a.URL != "" {
		u, err := url.Parse(a.URL)
		if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Fragment != "" || u.RawQuery != "" || len(a.URL) > 2048 {
			return errors.New("use a public HTTP(S) URL without credentials, query or fragment")
		}
	}
	if a.ArtifactID < 0 || len(a.Command) > 2048 || len(a.File) > 768 {
		return errors.New("invalid acceptance requirements")
	}
	return nil
}

type goalConditions struct {
	Acceptance Acceptance `json:"acceptance"`
	Rework     bool       `json:"rework_requested"`
	Pending    bool       `json:"pending_confirmation"`
	Confirmed  bool       `json:"confirmed"`
}

func conditions(n *ExplorationNode) goalConditions {
	var c goalConditions
	if n != nil {
		_ = json.Unmarshal(n.Payload, &c)
	}
	return c
}

// Check concrete objects, not just tool names. The command target is a digest,
// and WebFetch records the final URL after redirects.
func (g *EvidenceGraph) checkAcceptance(goal int64, ids []int64) error {
	a := conditions(g.nodes[goal]).Acceptance
	if a == (Acceptance{}) {
		return nil
	}
	if a.Review && g.review[goal] == 0 {
		return proofError("review_required", "independent review required")
	}
	for _, id := range ids {
		if g.fields[g.source[id]].ReviewOf != 0 || (a.Review && id != g.fields[g.review[goal]].ReviewOf) {
			continue
		}
		for _, r := range g.fields[id].Receipts {
			switch r.Tool {
			case "Write", "Edit", "MultiEdit", "Read":
				if r.Target == a.File && r.Digest != "" && r.Size > 0 {
					a.File = ""
				}
				if r.Tool == "Read" && r.Target == fmt.Sprintf("artifact:%d", a.ArtifactID) {
					a.ArtifactID = 0
				}
			case "Bash":
				if r.ExitCode != nil && *r.ExitCode == 0 && r.Target == toolreceipt.Hash([]byte(a.Command)) {
					a.Command = ""
				}
			case "WebFetch":
				if u, err := url.Parse(a.URL); err == nil && r.HTTPStatus != nil && *r.HTTPStatus >= 200 && *r.HTTPStatus < 300 && r.Target == toolreceipt.URLTarget(u) {
					a.URL = ""
				}
			case "domain_library":
				if r.Target == fmt.Sprintf("artifact:%d", a.ArtifactID) {
					a.ArtifactID = 0
				}
			}
		}
	}
	switch {
	case a.File != "":
		return proofError("file_missing", "missing successful receipt for the required nonempty file")
	case a.Command != "":
		return proofError("command_missing", "missing successful receipt for the exact command")
	case a.URL != "":
		return proofError("url_missing", "missing successful receipt for the final source URL")
	case a.ArtifactID != 0:
		return proofError("artifact_missing", "missing receipt for required artifact version")
	}
	return nil
}

// Re-read each delivered object at proof time and again under the settlement
// lock. Store the same bytes we checked, never re-open a path after checking.
func (g *EvidenceGraph) checkDeliveries(ctx context.Context, tx *sql.Tx, task, goal int64, ids []int64, save bool) error {
	a := conditions(g.nodes[goal]).Acceptance
	for _, id := range ids {
		fact := g.fields[id]
		n := g.nodes[id]
		for _, r := range fact.Receipts {
			var valid bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.execution_receipts WHERE exploration_id=$1 AND revision=$2 AND attempt_id=$3 AND id=$4 AND state='ok' AND tool=$5 AND target=$6 AND digest=$7 AND size_bytes=$8 AND exit_code IS NOT DISTINCT FROM $9::integer AND http_status IS NOT DISTINCT FROM $10::integer)`, task, n.Revision, n.AttemptID, r.ID, r.Tool, r.Target, r.Digest, r.Size, r.ExitCode, r.HTTPStatus).Scan(&valid)
			if err != nil {
				return err
			}
			if !valid {
				return proofError("receipt_invalid", "receipt does not match fact and attempt")
			}
		}
		if a.ArtifactID > 0 {
			var available bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.domain_artifacts a JOIN public.explorations e ON e.project_id=a.project_id WHERE e.id=$1 AND a.id=$2 AND a.withdrawn_at IS NULL)`, task, a.ArtifactID).Scan(&available)
			if err != nil {
				return err
			}
			if !available {
				return proofError("artifact_unavailable", "artifact withdrawn or outside domain")
			}
		}
		name, digest := fact.Delivery, fact.DeliveryDigest
		if a.File != "" && g.fields[g.source[id]].ReviewOf == 0 {
			for _, r := range fact.Receipts {
				if (r.Tool == "Read" || r.Tool == "Write" || r.Tool == "Edit" || r.Tool == "MultiEdit") && r.Target == a.File {
					if name != "" && name != a.File {
						return proofError("delivery_mixed", "use a separate fact for each delivery")
					}
					name, digest = a.File, r.Digest
				}
			}
		}
		if name == "" {
			continue
		}
		parent, _ := ctx.Value(reportDirectoryKey{}).(string)
		if parent == "" {
			return errors.New("task workspace unavailable")
		}
		root, err := os.OpenRoot(parent)
		if err != nil {
			return errors.New("task workspace unavailable")
		}
		data, err := toolreceipt.ReadRoot(root, strconv.FormatInt(task, 10)+"/"+name)
		root.Close()
		if err != nil || len(data) == 0 || toolreceipt.Hash(data) != digest {
			return proofError("delivery_changed", fmt.Sprintf("delivery %q missing or changed, recheck it and record a new fact", name))
		}
		if strings.HasSuffix(strings.ToLower(name), ".json") && !json.Valid(data) {
			return proofError("delivery_invalid", "invalid JSON delivery")
		}
		if save {
			_, err = tx.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, task, n.Revision, goal, id, name, digest, data)
			if err != nil {
				return err
			}
		}
	}
	return nil
}
func (g *EvidenceGraph) checkAllDeliveries(ctx context.Context, tx *sql.Tx, id int64, save bool) error {
	for _, goal := range slices.Sorted(maps.Keys(g.proofs)) {
		if err := g.checkDeliveries(ctx, tx, id, goal, g.proofs[goal], save); err != nil {
			if gap := AsProofGap(err); gap != nil {
				gap.Goal = goal
			}
			return err
		}
	}
	return nil
}

func (es *ExplorationStore) Delivery(ctx context.Context, goal, fact int64) (string, []byte, error) {
	var name string
	var data []byte
	err := es.store.pool.QueryRowContext(ctx, `SELECT name,content FROM public.exploration_deliveries WHERE exploration_id=$1 AND goal_id=$2 AND fact_id=$3 AND digest=encode(sha256(content),'hex')`, es.expID, goal, fact).Scan(&name, &data)
	return name, data, err
}

// Human decisions bind to a particular pending proof. A later proof increments
// content_version and always needs a new confirmation.
func (es *ExplorationStore) DecideGoal(ctx context.Context, goal int64, version int, approve bool) error {
	tx, err := es.store.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1 AND status='open' FOR UPDATE`, es.expID).Scan(&rev); err != nil {
		return err
	}
	g, err := evidenceTx(ctx, tx, es.expID)
	if err != nil {
		return err
	}
	n := g.nodes[goal]
	if n == nil || n.Kind != "goal" || n.ContentVersion != version || !conditions(n).Pending {
		return ErrAegissStale
	}
	if approve {
		if err = g.CheckProof(goal, g.proofs[goal]); err != nil {
			return err
		}
		if err = g.checkDeliveries(ctx, tx, es.expID, goal, g.proofs[goal], false); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.exploration_nodes SET state=CASE WHEN $3 THEN 'met' ELSE 'open' END,payload=(payload-'pending_confirmation')||jsonb_build_object('confirmed',$3::boolean,'rework_requested',NOT $3::boolean),content_version=content_version+1,updated_at=now(),completed_at=CASE WHEN $3 THEN now() END WHERE exploration_id=$1 AND id=$2`, es.expID, goal, approve)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,worker,kind,summary,detail) SELECT $1,'human','goal_decision',$2,jsonb_build_object('goal_id',$3::bigint,'version',$4::integer,'facts',$5::bigint[])::text`, es.expID, fmt.Sprintf("Goal #%d confirmed: %t", goal, approve), goal, version, g.proofs[goal])
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Defer automated planning while the remaining open goals all require a human.
func (es *ExplorationStore) WaitingForConfirmation(ctx context.Context) (bool, error) {
	var wait bool
	err := es.store.pool.QueryRowContext(ctx, `SELECT coalesce(bool_and(payload @> '{"pending_confirmation":true}'::jsonb),false) FROM public.exploration_nodes WHERE exploration_id=$1 AND revision=$2 AND kind='goal' AND state='open'`, es.expID, ExecutionRevision(ctx)).Scan(&wait)
	return wait, err
}

// GoalChecks describes the submitted evidence. Final settlement independently
// revalidates receipt ownership, mutable files and artifact availability.
func (g *EvidenceGraph) GoalChecks() map[int64]string {
	checks := map[int64]string{}
	for id, n := range g.nodes {
		if n.Kind != "goal" {
			continue
		}
		c := conditions(n)
		review := g.nodes[g.review[id]]
		switch {
		case c.Pending:
			checks[id] = "pending_confirmation"
		case n.State == StateGoalMet:
			if g.CheckProof(id, g.proofs[id]) != nil || c.Acceptance.Confirm && !c.Confirmed {
				checks[id] = "stale_proof"
			} else {
				checks[id] = "met"
			}
		case c.Rework:
			checks[id] = "rework"
		case review == nil && c.Acceptance.Review:
			checks[id] = "review_required"
		case review != nil && (review.State == "running" || review.State == "open" || review.State == "paused"):
			checks[id] = "review_pending"
		case review != nil && (review.State != "done" || !g.observed(g.verdict[review.ID]) || g.fields[g.verdict[review.ID]].Result != "passed"):
			checks[id] = "review_failed"
		case review != nil:
			checks[id] = "review_passed"
		case c.Acceptance.File != "" || c.Acceptance.URL != "" || c.Acceptance.Command != "" || c.Acceptance.ArtifactID != 0:
			checks[id] = "receipts_required"
		default:
			checks[id] = "open"
		}
	}
	return checks
}
