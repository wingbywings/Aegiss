package runstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"
	"unicode/utf8"
)

type DomainProfile struct {
	Description string `json:"description"`
	Goal        string `json:"goal"`
	Rules       string `json:"rules"`
	Revision    int    `json:"revision"`
}

func (s *AegissStore) DomainProfile(ctx context.Context, project int64) (d DomainProfile, err error) {
	err = s.pool.QueryRowContext(ctx, `SELECT coalesce(d.description,''),coalesce(d.goal,''),coalesce(d.rules,''),coalesce(d.revision,0)
 FROM public.projects p LEFT JOIN public.domain_profiles d ON d.project_id=p.id WHERE p.id=$1`, project).Scan(&d.Description, &d.Goal, &d.Rules, &d.Revision)
	return
}

func (s *AegissStore) SaveDomainProfile(ctx context.Context, project int64, d DomainProfile) (DomainProfile, error) {
	var row *sql.Row
	if d.Revision == 0 {
		row = s.pool.QueryRowContext(ctx, `INSERT INTO public.domain_profiles(project_id,description,goal,rules)
 SELECT id,$2,$3,$4 FROM public.projects WHERE id=$1 ON CONFLICT DO NOTHING RETURNING revision`, project, d.Description, d.Goal, d.Rules)
	} else {
		row = s.pool.QueryRowContext(ctx, `UPDATE public.domain_profiles SET description=$2,goal=$3,rules=$4,revision=revision+1 WHERE project_id=$1 AND revision=$5 RETURNING revision`, project, d.Description, d.Goal, d.Rules, d.Revision)
	}
	err := row.Scan(&d.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrAegissStale
	}
	return d, err
}

type DomainArtifact struct {
	Material    bool       `json:"is_material,omitempty"`
	TextSize    *int       `json:"text_size,omitempty"`
	Excerpt     string     `json:"excerpt,omitempty"`
	MatchOffset *int       `json:"match_offset,omitempty"`
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Summary     string     `json:"summary"`
	Version     int        `json:"version"`
	Task        *int64     `json:"source_task,omitempty"`
	Path        string     `json:"source_path"`
	Digest      string     `json:"sha256"`
	Size        int        `json:"size"`
	Created     time.Time  `json:"created_at"`
	Withdrawn   *time.Time `json:"withdrawn_at,omitempty"`
	Referenced  *time.Time `json:"referenced_at,omitempty"`
}

const domainFields = `a.id,a.name,a.summary,a.version,a.source_task,a.source_path,a.digest,octet_length(a.content),a.created_at,a.withdrawn_at,a.is_material,octet_length(a.body)`

func (a *DomainArtifact) fields() []any {
	return []any{&a.ID, &a.Name, &a.Summary, &a.Version, &a.Task, &a.Path, &a.Digest, &a.Size, &a.Created, &a.Withdrawn, &a.Material, &a.TextSize}
}

// Serialize version allocation, including the first publication of a name.
func (s *AegissStore) PublishDomainArtifact(ctx context.Context, project int64, a DomainArtifact, data []byte) (DomainArtifact, error) {
	var body *string
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		text := string(data)
		body = &text
	}
	return s.PublishDomainDocument(ctx, project, a, data, body)
}

func (s *AegissStore) PublishDomainDocument(ctx context.Context, project int64, a DomainArtifact, data []byte, body *string) (DomainArtifact, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT id FROM public.projects WHERE id=$1 FOR UPDATE`, project).Scan(&id); err != nil {
		return a, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.domain_artifacts AS a(project_id,name,summary,source_task,source_path,content,digest,version,body,is_material)
 VALUES($1,$2,$3,$4,$5,$6,encode(sha256($6::bytea),'hex'),(SELECT coalesce(max(version),0)+1 FROM public.domain_artifacts WHERE project_id=$1 AND name=$2),$7,$8)
 RETURNING `+domainFields, project, a.Name, a.Summary, a.Task, a.Path, data, body, a.Material).Scan(a.fields()...)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// History is for the owner. The agent catalogue never includes withdrawn entries.
func (s *AegissStore) DomainArtifacts(ctx context.Context, project, task int64, query string, history bool, before int64) ([]DomainArtifact, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+domainFields+`,r.created_at,
 CASE WHEN hit.pos>0 THEN substr(a.body,greatest(1,hit.pos-60),200) ELSE '' END,
 CASE WHEN hit.pos>0 THEN octet_length(left(a.body,greatest(0,hit.pos-61))) END
 FROM public.domain_artifacts a
 CROSS JOIN LATERAL (SELECT CASE WHEN $4<>'' THEN strpos(lower(a.body),lower($4)) END AS pos OFFSET 0) hit
 LEFT JOIN public.domain_references r ON r.project_id=a.project_id AND r.artifact_id=a.id AND r.exploration_id=$2
 WHERE a.project_id=$1 AND ($3 OR a.withdrawn_at IS NULL)
 AND ($4='' OR strpos(lower(a.name||' '||a.summary),lower($4))>0 OR hit.pos>0) AND ($5::bigint=0 OR a.id<$5)
 ORDER BY a.id DESC LIMIT 50`, project, task, history, query, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainArtifact{}
	for rows.Next() {
		var a DomainArtifact
		if err = rows.Scan(append(a.fields(), &a.Referenced, &a.Excerpt, &a.MatchOffset)...); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// A material switch covers all published snapshots of the same workspace path.
// Task outputs and MCP snapshots have independent lifetimes.
func (s *AegissStore) ActiveMaterial(ctx context.Context, project int64, path string) (*DomainArtifact, error) {
	var a DomainArtifact
	err := s.pool.QueryRowContext(ctx, `SELECT `+domainFields+` FROM public.domain_artifacts a WHERE project_id=$1 AND is_material AND source_path=$2 AND withdrawn_at IS NULL ORDER BY id DESC LIMIT 1`, project, path).Scan(a.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

func (s *AegissStore) WithdrawMaterial(ctx context.Context, project int64, path string) error {
	_, err := s.pool.ExecContext(ctx, `UPDATE public.domain_artifacts SET withdrawn_at=now() WHERE project_id=$1 AND source_path=$2 AND is_material AND withdrawn_at IS NULL`, project, path)
	return err
}

func (s *AegissStore) WithdrawDomainArtifact(ctx context.Context, project, id int64) error {
	return s.pool.QueryRowContext(ctx, `UPDATE public.domain_artifacts SET withdrawn_at=coalesce(withdrawn_at,now()) WHERE project_id=$1 AND id=$2 RETURNING id`, project, id).Scan(&id)
}

// A task can pin a live version once. Withdrawal and pinning lock the same row.
// The owner can still inspect receipts. Agents may not read withdrawn bytes.
func (s *AegissStore) ReadDomainArtifact(ctx context.Context, project, task, id int64, owner bool) (DomainArtifact, []byte, error) {
	return s.readDomain(ctx, project, task, id, owner, -1, 0)
}

// ReadDomainChunk returns a bounded slice of the searchable representation.
// Legacy and opaque snapshots retain the original byte representation.
func (s *AegissStore) ReadDomainChunk(ctx context.Context, project, task, id int64, owner bool, offset, limit int) (DomainArtifact, []byte, error) {
	if offset < 0 || offset > 32<<20 || limit < utf8.UTFMax || limit > 32768 {
		return DomainArtifact{}, nil, sql.ErrNoRows
	}
	return s.readDomain(ctx, project, task, id, owner, offset, limit)
}

func (s *AegissStore) readDomain(ctx context.Context, project, task, id int64, owner bool, offset, limit int) (DomainArtifact, []byte, error) {
	var a DomainArtifact
	var data []byte
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return a, nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT `+domainFields+`,CASE WHEN $4::int<0 OR a.body IS NULL THEN a.content
 ELSE substring(convert_to(a.body,'UTF8') FROM $4+1 FOR $5::int) END
 FROM public.domain_artifacts a WHERE a.project_id=$1 AND a.id=$2 AND ($3 OR a.withdrawn_at IS NULL)
 AND $4<=coalesce(octet_length(a.body),octet_length(a.content)) FOR SHARE`, project, id, owner && task == 0, offset, limit).Scan(append(a.fields(), &data)...)
	if err != nil {
		return a, nil, err
	}
	if offset >= 0 {
		if a.TextSize == nil {
			// Preserve whole-file encoding detection for pre-v64 publications.
			if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
				size := len(data)
				a.TextSize = &size
			}
			data = data[offset:min(offset+limit, len(data))]
		}
		if a.TextSize != nil {
			if len(data) > 0 && !utf8.RuneStart(data[0]) {
				return a, nil, sql.ErrNoRows
			}
			for !utf8.Valid(data) {
				data = data[:len(data)-1]
			}
		}
	}
	if task > 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO public.domain_references(project_id,exploration_id,artifact_id)
 SELECT project_id,id,$3 FROM public.explorations WHERE project_id=$1 AND id=$2
 ON CONFLICT(project_id,exploration_id,artifact_id) DO UPDATE SET artifact_id=excluded.artifact_id RETURNING created_at`, project, task, id).Scan(&a.Referenced)
		if err != nil {
			return a, nil, err
		}
	}
	return a, data, tx.Commit()
}

func (s *AegissStore) DomainPins(ctx context.Context, p, task int64) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRowContext(ctx, `SELECT json_agg(artifact_id) FROM (SELECT r.artifact_id FROM public.domain_references r JOIN public.domain_artifacts a ON a.id=r.artifact_id AND a.project_id=r.project_id WHERE r.project_id=$1 AND r.exploration_id=$2 AND a.withdrawn_at IS NULL ORDER BY r.created_at DESC LIMIT 100) pins`, p, task).Scan(&raw)
	return raw, err
}

// DomainEventVisible filters the owner console's optional per-domain subscription.
func (s *AegissStore) DomainEventVisible(ctx context.Context, project, task, chat int64) bool {
	var match bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.explorations WHERE project_id=$1 AND id=$2)
 OR EXISTS(SELECT 1 FROM public.conversations WHERE project_id=$1 AND id=$3)`, project, task, chat).Scan(&match)
	return err == nil && match
}
