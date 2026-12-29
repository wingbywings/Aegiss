package runstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/artifactgit"
)

type GitProposal struct {
	ID      int64     `json:"id"`
	Task    int64     `json:"task"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Digest  string    `json:"digest"`
	Base    string    `json:"base"`
	Branch  string    `json:"branch"`
	State   string    `json:"state"`
	Created time.Time `json:"created_at"`
}

const proposalFields = "id,task_id,name,source_path,digest,base_oid,branch_oid,state,created_at"

func (p *GitProposal) fields() []any {
	return []any{&p.ID, &p.Task, &p.Name, &p.Path, &p.Digest, &p.Base, &p.Branch, &p.State, &p.Created}
}

func safeSnapshot(name, source, kind string, data []byte) bool {
	return (kind == ArtifactFile || kind == ArtifactMaterial) && strings.TrimSpace(name) != "" &&
		!strings.ContainsAny(name, "\x00\r\n") && !strings.ContainsAny(source, "\x00\r\n") &&
		source != "" && source != "." && source != ".." && !strings.HasPrefix(source, "../") &&
		!path.IsAbs(source) && path.Clean(source) == source && !strings.Contains(source, "\\") &&
		artifactgit.Exclusion(name, source, kind, data) == ""
}

func (p GitProposal) entry(project int64, kind string, data []byte) artifactgit.Entry {
	return artifactgit.Entry{Project: project, Seq: p.ID, Artifact: p.Task, Name: p.Name, Path: p.Path, Kind: kind,
		Content: data, Digest: p.Digest, At: p.Created, Version: 1, Operation: "publish"}
}

func checkProposalTask(ctx context.Context, tx *sql.Tx, project, task int64) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.explorations WHERE project_id=$1 AND id=$2 FOR KEY SHARE`, project, task).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrArtifactKind
	}
	return err
}

// Check the authoritative ledger, including any publication which has not
// reached the Git mirror yet. An empty project has a valid empty base.
func proposalHead(ctx context.Context, tx *sql.Tx, project int64) (string, error) {
	var head sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT commit_oid FROM public.domain_artifact_history WHERE project_id=$1 ORDER BY seq DESC LIMIT 1`, project).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !head.Valid {
		return "", ErrAegissStale
	}
	return head.String, nil
}

func beginProposal(ctx context.Context, db *sql.DB, project int64) (*sql.Tx, string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	if err = lockArtifactProject(ctx, tx, project); err == nil {
		err = gitWriterLock(ctx, tx, project)
	}
	var head string
	if err == nil {
		head, err = proposalHead(ctx, tx, project)
	}
	if err != nil {
		tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrArtifactKind
		}
		return nil, "", err
	}
	return tx, head, nil
}

func (s *AegissStore) ProposeArtifact(ctx context.Context, root string, project, task int64, name, source string, data []byte) (GitProposal, error) {
	var p GitProposal
	if project <= 0 || task <= 0 || root == "" || data == nil || !safeSnapshot(name, source, ArtifactFile, data) {
		return p, ErrArtifactKind
	}
	tx, head, err := beginProposal(ctx, s.pool, project)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err = checkProposalTask(ctx, tx, project, task); err != nil {
		return p, err
	}
	actual, err := artifactgit.Head(ctx, root, project)
	if err != nil {
		return p, err
	}
	if actual != head {
		return p, ErrAegissStale
	}
	p = GitProposal{Task: task, Name: name, Path: source, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Base: head, State: "pending"}
	// Allocate identity and PostgreSQL-precision time before hashing, so a
	// recovery can reproduce the exact same branch from the row alone.
	var kind string
	err = tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence('public.git_proposals','id')),clock_timestamp(),public.artifact_default_kind($1)`, source).Scan(&p.ID, &p.Created, &kind)
	if err != nil {
		return GitProposal{}, err
	}
	if !safeSnapshot(name, source, kind, data) {
		return GitProposal{}, ErrArtifactKind
	}
	p.Branch, err = artifactgit.Propose(ctx, root, p.entry(project, kind, data), head)
	if err != nil {
		return GitProposal{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.git_proposals(id,project_id,task_id,name,source_path,kind,content,digest,base_oid,branch_oid,created_at)
	OVERRIDING SYSTEM VALUE VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, p.ID, project, task, name, source, kind, data, p.Digest, head, p.Branch, p.Created)
	if err != nil {
		return GitProposal{}, err
	}
	return p, tx.Commit()
}

func (s *AegissStore) GitProposals(ctx context.Context, project int64) ([]GitProposal, error) {
	rows, err := s.pool.QueryContext(ctx, "SELECT "+proposalFields+" FROM public.git_proposals WHERE project_id=$1 ORDER BY id DESC", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitProposal{}
	for rows.Next() {
		var p GitProposal
		if err = rows.Scan(p.fields()...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scanProposal(row interface{ Scan(...any) error }) (GitProposal, artifactgit.Entry, error) {
	var p GitProposal
	var kind string
	var project int64
	var data []byte
	err := row.Scan(append(p.fields(), &project, &kind, &data)...)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrArtifactKind
	}
	if err != nil {
		return GitProposal{}, artifactgit.Entry{}, err
	}
	if !safeSnapshot(p.Name, p.Path, kind, data) || fmt.Sprintf("%x", sha256.Sum256(data)) != p.Digest {
		return GitProposal{}, artifactgit.Entry{}, ErrArtifactKind
	}
	return p, p.entry(project, kind, data), nil
}

const proposalQuery = "SELECT " + proposalFields + ",project_id,kind,content FROM public.git_proposals WHERE project_id=$1"

func (s *AegissStore) GitProposalData(ctx context.Context, project, id int64) (GitProposal, []byte, error) {
	p, e, err := scanProposal(s.pool.QueryRowContext(ctx, proposalQuery+" AND id=$2", project, id))
	return p, e.Content, err
}

func publishSnapshot(ctx context.Context, tx *sql.Tx, project int64, a DomainArtifact, data []byte) error {
	var body *string
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		text := string(data)
		body = &text
	}
	_, err := publishDomainDocumentTx(ctx, tx, project, a, data, body)
	return err
}

func (s *AegissStore) ReviewArtifact(ctx context.Context, root string, project, id int64, main, branch string, merge bool) error {
	tx, head, err := beginProposal(ctx, s.pool, project)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, e, err := scanProposal(tx.QueryRowContext(ctx, proposalQuery+" AND id=$2 FOR UPDATE", project, id))
	if err != nil {
		return err
	}
	if p.State != "pending" || main != head || p.Branch != branch || (merge && p.Base != head) {
		return ErrAegissStale
	}
	var sourceTask *int64
	if merge {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.explorations WHERE id=$1)`, p.Task).Scan(&exists); err != nil {
			return err
		}
		if exists {
			if err = checkProposalTask(ctx, tx, project, p.Task); err != nil {
				return err
			}
			taskID := p.Task
			sourceTask = &taskID
		}
	}
	actual, err := artifactgit.Head(ctx, root, project)
	if err != nil {
		return err
	}
	if actual != main {
		return ErrAegissStale
	}
	oid, err := artifactgit.Propose(ctx, root, e, p.Base)
	if err != nil || oid != branch {
		return ErrAegissStale
	}
	state := "rejected"
	if merge {
		if err = publishSnapshot(ctx, tx, project, DomainArtifact{Name: p.Name, Task: sourceTask, Path: p.Path, Kind: e.Kind}, e.Content); err != nil {
			return err
		}
		state = "merged"
	}
	if _, err = tx.ExecContext(ctx, "UPDATE public.git_proposals SET state=$3 WHERE project_id=$1 AND id=$2", project, id, state); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) RestoreArtifact(ctx context.Context, project, id int64, main string) error {
	tx, head, err := beginProposal(ctx, s.pool, project)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if main != head {
		return ErrAegissStale
	}
	var a DomainArtifact
	var data []byte
	var body *string
	err = tx.QueryRowContext(ctx, `SELECT `+domainFields+`,a.content,a.body FROM public.domain_artifacts a
	WHERE project_id=$1 AND a.id=$2 AND a.withdrawn_at IS NULL FOR UPDATE`, project, id).Scan(append(a.fields(), &data, &body)...)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrArtifactKind
	}
	if err != nil {
		return err
	}
	if !safeSnapshot(a.Name, a.Path, a.Kind, data) || fmt.Sprintf("%x", sha256.Sum256(data)) != a.Digest {
		return ErrArtifactKind
	}
	// Preserve the original extraction for binary documents such as PDFs.
	if _, err = publishDomainDocumentTx(ctx, tx, project, a, data, body); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) RebuildProposals(ctx context.Context, root string, project int64) error {
	tx, _, err := beginProposal(ctx, s.pool, project)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, proposalQuery+" ORDER BY id", project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		p, e, err := scanProposal(rows)
		if err != nil {
			return err
		}
		oid, err := artifactgit.Propose(ctx, root, e, p.Base)
		if err != nil {
			return err
		}
		if oid != p.Branch {
			return ErrArtifactProjection
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
