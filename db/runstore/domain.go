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

const (
	ArtifactMaterial = "material"
	ArtifactFile     = "file"
	ArtifactWallet   = "wallet"
)

type DomainArtifact struct {
	Kind              string     `json:"kind"`
	ImportedPath      string     `json:"imported_path,omitempty"`
	ImportMissing     bool       `json:"import_missing,omitempty"`
	ResearchVersionID int64      `json:"research_version_id,omitempty"`
	ResearchReport    bool       `json:"research_report,omitempty"`
	Material          bool       `json:"is_material,omitempty"`
	TextSize          *int       `json:"text_size,omitempty"`
	Excerpt           string     `json:"excerpt,omitempty"`
	MatchOffset       *int       `json:"match_offset,omitempty"`
	ID                int64      `json:"id"`
	Name              string     `json:"name"`
	Summary           string     `json:"summary"`
	Version           int        `json:"version"`
	Task              *int64     `json:"source_task,omitempty"`
	Path              string     `json:"source_path"`
	Digest            string     `json:"sha256"`
	Size              int        `json:"size"`
	Created           time.Time  `json:"created_at"`
	Withdrawn         *time.Time `json:"withdrawn_at,omitempty"`
	Referenced        *time.Time `json:"referenced_at,omitempty"`
}

const domainFields = `a.id,a.name,a.summary,a.version,a.source_task,a.source_path,a.digest,octet_length(a.content),a.created_at,a.withdrawn_at,a.is_material,octet_length(a.body),a.kind`

func (a *DomainArtifact) fields() []any {
	return []any{&a.ID, &a.Name, &a.Summary, &a.Version, &a.Task, &a.Path, &a.Digest, &a.Size, &a.Created, &a.Withdrawn, &a.Material, &a.TextSize, &a.Kind}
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
	if err = lockArtifactProject(ctx, tx, project); err != nil {
		return a, err
	}
	a, err = publishDomainDocumentTx(ctx, tx, project, a, data, body)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// publishDomainDocumentTx requires the project lock and never commits the
// caller's transaction. The artifact and its event become visible together.
func publishDomainDocumentTx(ctx context.Context, tx *sql.Tx, project int64, a DomainArtifact, data []byte, body *string) (DomainArtifact, error) {
	err := tx.QueryRowContext(ctx, `INSERT INTO public.domain_artifacts AS a(project_id,name,summary,source_task,source_path,content,digest,version,body,is_material,kind)
 VALUES($1,$2,$3,$4,$5,$6,encode(sha256($6::bytea),'hex'),(SELECT coalesce(max(version),0)+1 FROM public.domain_artifacts WHERE project_id=$1 AND name=$2),$7,$8,coalesce(nullif($9,''),public.artifact_default_kind($5)))
 RETURNING `+domainFields, project, a.Name, a.Summary, a.Task, a.Path, data, body, a.Material, a.Kind).Scan(a.fields()...)
	if err != nil {
		return a, err
	}
	return a, appendArtifactHistory(ctx, tx, project, "publish", a)
}

// Source task alone cannot identify a research version. Match only the
// published snapshot or report bytes. A blocked match must not fall back to
// creating a new series as an ordinary report.
const artifactResearchFields = `
 CASE WHEN a.withdrawn_at IS NULL AND a.source_path ~* '[.](md|markdown|txt|json)$' THEN
 (SELECT CASE WHEN v.withdrawn_at IS NULL AND v.status IN ('validated','accepted','confirmed') THEN v.id ELSE 0 END
  FROM public.research_versions v
  WHERE v.project_id=a.project_id AND v.exploration_id=a.source_task AND
   (v.digest=a.digest OR encode(sha256(convert_to(v.data::text,'UTF8')),'hex')=a.digest OR
    (v.report<>'' AND encode(sha256(convert_to(v.report,'UTF8')),'hex')=a.digest))
  ORDER BY v.id DESC LIMIT 1) END,
 a.kind='material' AND a.withdrawn_at IS NULL AND a.source_path ~* '[.](md|markdown|txt|pdf|docx?|rtf)$'
 AND a.source_path !~* '(^|/)([0-9]+[-_])?readme[.]'`

// History is for the owner. The agent catalogue never includes withdrawn entries.
func (s *AegissStore) DomainArtifacts(ctx context.Context, project, task int64, query string, history bool, before int64) ([]DomainArtifact, error) {
	return s.domainArtifacts(ctx, project, task, query, history, before, "", history)
}

// DomainArtifactsByKind serves the owner UI. Even when withdrawn entries
// are excluded before pagination the picker needs each local copy's path.
func (s *AegissStore) DomainArtifactsByKind(ctx context.Context, project, task int64, query string, history bool, before int64, kind string) ([]DomainArtifact, error) {
	return s.domainArtifacts(ctx, project, task, query, history, before, kind, true)
}

func (s *AegissStore) domainArtifacts(ctx context.Context, project, task int64, query string, history bool, before int64, kind string, owner bool) ([]DomainArtifact, error) {
	// Only the owner UI needs workspace status and research actions.
	extra := `'', NULL::bigint, false`
	if owner && task == 0 {
		extra = `'',` + artifactResearchFields
	} else if owner {
		extra = `coalesce((SELECT e.artifact_imports->>(a.id::text) FROM public.explorations e
   WHERE e.id=$2 AND e.project_id=a.project_id),''),NULL::bigint,false`
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+domainFields+`,r.created_at,
 CASE WHEN hit.pos>0 THEN substr(a.body,greatest(1,hit.pos-60),200) ELSE '' END,
 CASE WHEN hit.pos>0 THEN octet_length(left(a.body,greatest(0,hit.pos-61))) END,`+extra+`
 FROM public.domain_artifacts a
 CROSS JOIN LATERAL (SELECT CASE WHEN $4<>'' THEN strpos(lower(a.body),lower($4)) END AS pos OFFSET 0) hit
 LEFT JOIN public.domain_references r ON r.project_id=a.project_id AND r.artifact_id=a.id AND r.exploration_id=$2 AND r.unpinned_at IS NULL
 WHERE a.project_id=$1 AND ($6='' OR a.kind=$6) AND ($3 OR a.withdrawn_at IS NULL) AND (a.kind='wallet' OR `+ordinaryArtifactSQL+`)
 AND ($4='' OR strpos(lower(a.name||' '||a.summary),lower($4))>0 OR hit.pos>0) AND ($5::bigint=0 OR a.id<$5)
 ORDER BY a.id DESC LIMIT 50`, project, task, history, query, before, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainArtifact{}
	for rows.Next() {
		var a DomainArtifact
		var match sql.NullInt64
		if err = rows.Scan(append(a.fields(), &a.Referenced, &a.Excerpt, &a.MatchOffset, &a.ImportedPath, &match, &a.ResearchReport)...); err != nil {
			return nil, err
		}
		if match.Valid {
			a.ResearchVersionID = match.Int64
			a.ResearchReport = false
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type DomainArtifactBlob struct {
	DomainArtifact
	Content []byte
	Body    *string
}

func (s *AegissStore) ActiveDomainArtifactsForMirror(ctx context.Context, project int64) ([]DomainArtifactBlob, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+domainFields+`,a.content,a.body
 FROM public.domain_artifacts a
 WHERE a.project_id=$1 AND a.withdrawn_at IS NULL AND (a.kind='wallet' OR `+ordinaryArtifactSQL+`)
 ORDER BY a.id DESC`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainArtifactBlob{}
	for rows.Next() {
		var item DomainArtifactBlob
		var body sql.NullString
		if err = rows.Scan(append(item.fields(), &item.Content, &body)...); err != nil {
			return nil, err
		}
		if body.Valid {
			s := body.String
			item.Body = &s
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *AegissStore) LatestDomainArtifacts(ctx context.Context, project int64, limit int) ([]DomainArtifact, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+domainFields+` FROM (
 SELECT DISTINCT ON (a.name) a.*
 FROM public.domain_artifacts a
 WHERE a.project_id=$1 AND a.withdrawn_at IS NULL AND (a.kind='wallet' OR `+ordinaryArtifactSQL+`)
 ORDER BY a.name, a.version DESC, a.id DESC
) a
ORDER BY a.id DESC LIMIT $2`, project, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainArtifact{}
	for rows.Next() {
		var a DomainArtifact
		if err = rows.Scan(a.fields()...); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *AegissStore) UpdateDomainArtifactMeta(ctx context.Context, project, id int64, name, summary, kind string) (DomainArtifact, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return DomainArtifact{}, err
	}
	defer tx.Rollback()
	if err = lockArtifactProject(ctx, tx, project); err != nil {
		return DomainArtifact{}, err
	}
	var current DomainArtifact
	err = tx.QueryRowContext(ctx, `SELECT `+domainFields+` FROM public.domain_artifacts a WHERE a.project_id=$1 AND a.id=$2 AND a.withdrawn_at IS NULL FOR UPDATE`, project, id).Scan(current.fields()...)
	if err != nil {
		return DomainArtifact{}, err
	}
	nextName := current.Name
	if name != "" {
		nextName = name
	}
	nextVersion := current.Version
	if nextName != current.Name {
		if err = tx.QueryRowContext(ctx, `SELECT coalesce(max(version),0)+1 FROM public.domain_artifacts WHERE project_id=$1 AND name=$2`, project, nextName).Scan(&nextVersion); err != nil {
			return DomainArtifact{}, err
		}
	}
	nextKind := current.Kind
	if kind != "" {
		if (kind == ArtifactWallet) != (current.Kind == ArtifactWallet) {
			return DomainArtifact{}, ErrArtifactKind
		}
		nextKind = kind
	}
	err = tx.QueryRowContext(ctx, `UPDATE public.domain_artifacts AS a SET name=$3, summary=$4, kind=$5, version=$6
 WHERE a.project_id=$1 AND a.id=$2 AND a.withdrawn_at IS NULL
 RETURNING `+domainFields, project, id, nextName, summary, nextKind, nextVersion).Scan(current.fields()...)
	if err != nil {
		return DomainArtifact{}, err
	}
	if err = appendArtifactHistory(ctx, tx, project, "meta", current); err != nil {
		return DomainArtifact{}, err
	}
	return current, tx.Commit()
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
	return s.withdrawArtifacts(ctx, project, nil, path)
}

func (s *AegissStore) WithdrawDomainArtifact(ctx context.Context, project, id int64) error {
	return s.withdrawArtifacts(ctx, project, &id, "")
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

// Guard historical wallet envelopes whose classification predates wallet support.
const ordinaryArtifactSQL = `(a.kind <> 'wallet' AND a.source_path !~* '[.]bgwkey$' AND a.name !~* '[.]bgwkey$' AND substring(a.content from 1 for 6) <> convert_to('BGWKEY','UTF8'))`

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
 FROM public.domain_artifacts a WHERE a.project_id=$1 AND a.id=$2 AND ($3 OR a.withdrawn_at IS NULL) AND (a.kind='wallet' OR `+ordinaryArtifactSQL+`)
 AND ($6::bigint=0 OR EXISTS(SELECT FROM public.explorations WHERE id=$6 AND project_id=$1))
 AND $4<=coalesce(octet_length(a.body),octet_length(a.content)) FOR SHARE OF a`, project, id, owner && task == 0, offset, limit, task).Scan(append(a.fields(), &data)...)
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
	if task > 0 && owner && a.Kind != ArtifactMaterial {
		return a, nil, ErrArtifactKind
	}
	if task > 0 && a.Kind == ArtifactMaterial {
		err = tx.QueryRowContext(ctx, `INSERT INTO public.domain_references AS r(project_id,exploration_id,artifact_id)
 SELECT project_id,id,$3 FROM public.explorations WHERE project_id=$1 AND id=$2
 ON CONFLICT(project_id,exploration_id,artifact_id) DO UPDATE SET
 unpinned_at=CASE WHEN $4 THEN NULL ELSE r.unpinned_at END,
 created_at=CASE WHEN $4 AND r.unpinned_at IS NOT NULL THEN now() ELSE r.created_at END
 RETURNING CASE WHEN unpinned_at IS NULL THEN created_at END`, project, task, id, owner).Scan(&a.Referenced)
		if err != nil {
			return a, nil, err
		}
	}
	return a, data, tx.Commit()
}

func unpinArtifact(ctx context.Context, tx *sql.Tx, e *Exploration, id int64) error {
	var found int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM public.domain_artifacts WHERE project_id=$1 AND id=$2`, e.ProjectID, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDependencyUnavailable
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.domain_references SET unpinned_at=now()
 WHERE project_id=$1 AND exploration_id=$2 AND artifact_id=$3 AND unpinned_at IS NULL`, e.ProjectID, e.ID, id)
	return err
}

func (s *AegissStore) DomainPins(ctx context.Context, p, task int64) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRowContext(ctx, `SELECT json_agg(artifact_id) FROM (SELECT r.artifact_id FROM public.domain_references r JOIN public.domain_artifacts a ON a.id=r.artifact_id AND a.project_id=r.project_id WHERE r.project_id=$1 AND r.exploration_id=$2 AND r.unpinned_at IS NULL AND a.withdrawn_at IS NULL ORDER BY r.created_at DESC LIMIT 100) pins`, p, task).Scan(&raw)
	return raw, err
}

// DomainEventVisible filters the owner console's optional per-domain subscription.
func (s *AegissStore) DomainEventVisible(ctx context.Context, project, task, chat int64) bool {
	var match bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.explorations WHERE project_id=$1 AND id=$2)
 OR EXISTS(SELECT 1 FROM public.conversations WHERE project_id=$1 AND id=$3)`, project, task, chat).Scan(&match)
	return err == nil && match
}
