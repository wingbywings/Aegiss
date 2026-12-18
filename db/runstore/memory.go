package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/memory"
)

type Memory struct {
	ID         int64  `json:"id,string"`
	Key        string `json:"key"`
	Revision   int    `json:"revision"`
	Locked     bool   `json:"locked"`
	Conflicted bool   `json:"conflicted"`
	Current    bool   `json:"current"`
	memory.Content
	Source       string    `json:"source"`
	SourceRun    *int64    `json:"source_run,omitempty,string"`
	SourceDigest string    `json:"source_sha256"`
	CreatedAt    time.Time `json:"created_at"`
}

const conflictExists = `EXISTS(SELECT 1 FROM public.memory_proposals p WHERE
	(p.project_id,p.memory_id,p.base_revision)=(v.project_id,v.memory_id,v.revision) AND p.state='pending')`
const activeMemory = `m.revision=v.revision AND NOT v.retired AND (v.valid_until IS NULL OR v.valid_until>statement_timestamp())
	AND NOT ` + conflictExists
const memoryFields = `m.id,m.stable_key,v.revision,v.locked,` + conflictExists + `,m.revision=v.revision,
	v.title,v.body,v.classification,v.conditions,v.source_entity,v.valid_until,v.retired,v.source,v.source_run,v.source_digest,v.created_at`
const memoryJoin = ` FROM public.memories m JOIN public.memory_versions v ON (v.project_id,v.memory_id)=(m.project_id,m.id) `
const memoryByID = `SELECT ` + memoryFields + memoryJoin + `WHERE m.project_id=$1 AND m.id=$2 AND v.revision=m.revision`

func scanMemory(row aegissScanner) (Memory, error) {
	var m Memory
	err := row.Scan(&m.ID, &m.Key, &m.Revision, &m.Locked, &m.Conflicted, &m.Current,
		&m.Title, &m.Text, &m.Class, &m.Conditions, &m.Entity, &m.ValidUntil, &m.Retired, &m.Source, &m.SourceRun, &m.SourceDigest, &m.CreatedAt)
	return m, err
}

func (s *AegissStore) GetMemory(ctx context.Context, project, id int64) (Memory, error) {
	return scanMemory(s.pool.QueryRowContext(ctx, memoryByID, project, id))
}

func (s *AegissStore) ListMemories(ctx context.Context, project, after int64, limit int) ([]Memory, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+memoryFields+memoryJoin+`
		WHERE m.project_id=$1 AND m.id>$2 AND v.revision=m.revision ORDER BY m.id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemory)
}

func (s *AegissStore) MemoryVersions(ctx context.Context, project, id int64, after int, limit int) ([]Memory, error) {
	if _, err := s.GetMemory(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+memoryFields+memoryJoin+`
		WHERE m.project_id=$1 AND m.id=$2 AND v.revision>$3 ORDER BY v.revision LIMIT $4`, project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemory)
}

func collectMemoryRows[T any](rows *sql.Rows, scan func(aegissScanner) (T, error)) ([]T, error) {
	defer rows.Close()
	var items = []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type MemoryCreate struct {
	Key    string `json:"key"`
	Locked bool   `json:"locked"`
	memory.Content
}

func memoryRequest(project int64, action, key string, payload any) (aegissRequest, error) {
	raw, err := json.Marshal(payload)
	return aegissRequest{project: &project, action: action, key: key, hash: sha256.Sum256(raw)}, err
}

func (s *AegissStore) CreateMemory(ctx context.Context, project int64, key string, in MemoryCreate) (Memory, error) {
	if !memory.ValidKey(in.Key) || strings.HasPrefix(in.Key, "note/") || strings.HasPrefix(in.Key, "run/") {
		return Memory{}, memory.ErrInvalid
	}
	if err := in.Content.Validate(); err != nil {
		return Memory{}, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Memory{}, err
	}
	defer tx.Rollback()
	if err = checkMemorySource(ctx, tx, project, in.Entity); err != nil {
		return Memory{}, err
	}
	request, err := memoryRequest(project, "create-memory", key, in)
	if err != nil {
		return Memory{}, err
	}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return Memory{}, err
	}
	if prior != 0 {
		return scanMemory(tx.QueryRowContext(ctx, memoryByID, project, prior))
	}
	id, err := insertMemory(ctx, tx, project, in, "owner", nil, fmt.Sprintf("%x", request.hash))
	if err != nil {
		return Memory{}, err
	}
	if err = request.complete(ctx, tx, id); err != nil {
		return Memory{}, err
	}
	m, err := scanMemory(tx.QueryRowContext(ctx, memoryByID, project, id))
	if err != nil {
		return m, err
	}
	return m, tx.Commit()
}

func checkMemorySource(ctx context.Context, tx *sql.Tx, project int64, entity *int64) error {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1`, project).Scan(&id); err != nil {
		return err
	}
	if entity == nil {
		return nil
	}
	return tx.QueryRowContext(ctx, `SELECT id FROM public.project_entity_versions WHERE project_id=$1 AND id=$2`, project, *entity).Scan(&id)
}

func insertMemory(ctx context.Context, tx *sql.Tx, project int64, in MemoryCreate, source string, run *int64, digest string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO public.memories(project_id,stable_key,locked) VALUES($1,$2,$3)
		ON CONFLICT(project_id,stable_key) DO NOTHING RETURNING id`, project, in.Key, in.Locked).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrAegissConflict
	}
	if err != nil {
		return 0, err
	}
	if err = insertMemoryVersion(ctx, tx, project, id, 1, in.Locked, in.Content, source, run, digest); err != nil {
		return 0, err
	}
	return id, markMemoryProjection(ctx, tx, project)
}

func insertMemoryVersion(ctx context.Context, tx *sql.Tx, project, id int64, revision int, locked bool, c memory.Content, source string, run *int64, digest string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.memory_versions(project_id,memory_id,revision,title,body,classification,conditions,
		source,source_run,source_entity,source_digest,valid_until,retired,locked) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		project, id, revision, c.Title, c.Text, c.Class, c.Conditions, source, run, c.Entity, digest, c.ValidUntil, c.Retired, locked)
	return err
}

type MemoryChange struct {
	Content          *memory.Content `json:"content,omitempty"`
	Locked           *bool           `json:"locked,omitempty"`
	ResolveProposal  *int64          `json:"resolve_proposal,omitempty,string"`
	DismissProposals bool            `json:"dismiss_proposals,omitempty"`
}

func (s *AegissStore) ChangeMemory(ctx context.Context, project, id int64, revision int, key string, in MemoryChange) (Memory, error) {
	if in.Content == nil && in.Locked == nil && in.ResolveProposal == nil && !in.DismissProposals ||
		in.ResolveProposal != nil && (in.DismissProposals || in.Content != nil || *in.ResolveProposal <= 0) {
		return Memory{}, memory.ErrInvalid
	}
	if in.Content != nil {
		if err := in.Content.Validate(); err != nil {
			return Memory{}, err
		}
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Memory{}, err
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRowContext(ctx, memoryByID+` FOR UPDATE OF m`, project, id))
	if err != nil {
		return m, err
	}
	request, err := memoryRequest(project, "change-memory:"+strconv.FormatInt(id, 10), key, struct {
		Revision int
		MemoryChange
	}{revision, in})
	if err != nil {
		return m, err
	}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return m, err
	}
	if prior != 0 {
		return m, nil
	}
	if m.Revision != revision {
		return m, ErrAegissStale
	}
	var c memory.Content
	source, run, digest := "owner", (*int64)(nil), fmt.Sprintf("%x", request.hash)
	switch {
	case in.ResolveProposal != nil:
		p, err := scanMemoryProposal(tx.QueryRowContext(ctx, proposalSelect+` WHERE project_id=$1 AND memory_id=$2
			AND base_revision=$3 AND state='pending' AND id=$4`, project, id, revision, *in.ResolveProposal))
		if err != nil {
			return m, err
		}
		c, run, digest = p.Content, p.SourceRun, p.SourceDigest
	case in.Content != nil:
		c = *in.Content
	default:
		c, source, run, digest = m.Content, m.Source, m.SourceRun, m.SourceDigest
	}
	if err = checkMemorySource(ctx, tx, project, c.Entity); err != nil {
		return m, err
	}
	if in.Locked != nil {
		m.Locked = *in.Locked
	}
	if err = insertMemoryVersion(ctx, tx, project, id, revision+1, m.Locked, c, source, run, digest); err != nil {
		return m, err
	}
	if in.Content != nil || in.ResolveProposal != nil || in.DismissProposals {
		_, err = tx.ExecContext(ctx, `UPDATE public.memory_proposals SET state=CASE WHEN id=$4 THEN 'accepted' ELSE 'dismissed' END,
			resolved_at=clock_timestamp() WHERE project_id=$1 AND memory_id=$2 AND base_revision=$3 AND state='pending'`, project, id, revision, in.ResolveProposal)
	} else {
		// Lock-only revisions carry conflict state forward without discarding the observations.
		_, err = tx.ExecContext(ctx, `UPDATE public.memory_proposals SET base_revision=$4
			WHERE project_id=$1 AND memory_id=$2 AND base_revision=$3 AND state='pending'`, project, id, revision, revision+1)
	}
	if err != nil {
		return m, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.memories SET revision=$3,locked=$4 WHERE project_id=$1 AND id=$2`, project, id, revision+1, m.Locked); err != nil {
		return m, err
	}
	if err = markMemoryProjection(ctx, tx, project); err != nil {
		return m, err
	}
	if err = request.complete(ctx, tx, id); err != nil {
		return m, err
	}
	m, err = scanMemory(tx.QueryRowContext(ctx, memoryByID, project, id))
	if err != nil {
		return m, err
	}
	return m, tx.Commit()
}

type MemoryProposal struct {
	ID           int64  `json:"id,string"`
	Base         int    `json:"base_revision"`
	Origin       int    `json:"origin_revision"`
	Source       string `json:"source"`
	SourceRun    *int64 `json:"source_run,omitempty,string"`
	SourceDigest string `json:"source_sha256"`
	State        string `json:"state"`
	memory.Content
}

const proposalSelect = `SELECT id,base_revision,origin_revision,source,source_run,source_digest,state,payload FROM public.memory_proposals`

func scanMemoryProposal(row aegissScanner) (MemoryProposal, error) {
	var p MemoryProposal
	var raw []byte
	err := row.Scan(&p.ID, &p.Base, &p.Origin, &p.Source, &p.SourceRun, &p.SourceDigest, &p.State, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &p.Content)
	}
	return p, err
}

type MemoryObservation struct {
	SourceRun *int64 `json:"source_run,omitempty,string"`
	memory.Content
}

func (s *AegissStore) ProposeMemory(ctx context.Context, project, id int64, expected int, key string, in MemoryObservation) (MemoryProposal, error) {
	p := MemoryProposal{}
	if err := in.Content.Validate(); err != nil {
		return p, err
	}
	if in.SourceRun != nil && *in.SourceRun <= 0 {
		return p, memory.ErrInvalid
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRowContext(ctx, memoryByID+` FOR UPDATE OF m`, project, id))
	if err != nil {
		return p, err
	}
	request, err := memoryRequest(project, "propose-memory:"+strconv.FormatInt(id, 10), key, struct {
		Revision int
		MemoryObservation
	}{expected, in})
	if err != nil {
		return p, err
	}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return p, err
	}
	if prior != 0 {
		return scanMemoryProposal(tx.QueryRowContext(ctx, proposalSelect+` WHERE project_id=$1 AND memory_id=$2 AND id=$3`, project, id, prior))
	}
	if m.Revision != expected {
		return p, ErrAegissStale
	}
	if err = checkMemorySource(ctx, tx, project, in.Entity); err != nil {
		return p, err
	}
	raw, err := json.Marshal(in.Content)
	if err != nil {
		return p, err
	}
	old, err := json.Marshal(m.Content)
	if err != nil {
		return p, err
	}
	if string(raw) == string(old) {
		return p, ErrAegissConflict
	}
	source, digest := "file", fmt.Sprintf("%x", request.hash)
	if in.SourceRun != nil {
		source = "curator"
		err = tx.QueryRowContext(ctx, `SELECT p.digest FROM public.evidence_packages p JOIN public.runs r ON (r.project_id,r.id)=(p.project_id,p.run_id)
			WHERE p.project_id=$1 AND p.run_id=$2 AND r.state='completed' AND p.generation=r.generation AND p.program_passed AND p.judges_passed
			ORDER BY p.id DESC LIMIT 1`, project, *in.SourceRun).Scan(&digest)
		if err != nil {
			return p, err
		}
	}
	var proposalID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO public.memory_proposals(project_id,memory_id,base_revision,origin_revision,payload,source,source_run,source_digest)
		VALUES($1,$2,$3,$3,$4,$5,$6,$7) RETURNING id`, project, id, expected, raw, source, in.SourceRun, digest).Scan(&proposalID)
	if err != nil {
		return p, err
	}
	if err = markMemoryProjection(ctx, tx, project); err != nil {
		return p, err
	}
	if err = request.complete(ctx, tx, proposalID); err != nil {
		return p, err
	}
	p, err = scanMemoryProposal(tx.QueryRowContext(ctx, proposalSelect+` WHERE project_id=$1 AND memory_id=$2 AND id=$3`, project, id, proposalID))
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func (s *AegissStore) MemoryProposals(ctx context.Context, project, id, after int64, limit int) ([]MemoryProposal, error) {
	if _, err := s.GetMemory(ctx, project, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, proposalSelect+` WHERE project_id=$1 AND memory_id=$2 AND id>$3 ORDER BY id LIMIT $4`, project, id, after, limit)
	if err != nil {
		return nil, err
	}
	return collectMemoryRows(rows, scanMemoryProposal)
}

func markMemoryProjection(ctx context.Context, tx *sql.Tx, project int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO public.memory_settings(project_id) VALUES($1)
		ON CONFLICT(project_id) DO UPDATE SET projection_revision=public.memory_settings.projection_revision+1`, project)
	return err
}

func rememberLegacyNote(ctx context.Context, tx *sql.Tx, project int64, note ProjectEntity) error {
	c := memory.Content{Class: "fact", Entity: &note.ID}
	if err := json.Unmarshal(note.Evidence, &c); err != nil {
		return err
	}
	_, err := insertMemory(ctx, tx, project, MemoryCreate{Key: "note/" + strconv.FormatInt(note.ID, 10), Content: c},
		"legacy_note", nil, note.Version)
	if errors.Is(err, ErrAegissConflict) {
		return nil
	}
	return err
}
