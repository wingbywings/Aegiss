package runstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

const (
	APITokenPrefix    = "aegiss_mcp_"
	APIScopeRead      = "read"
	APIScopeWrite     = "write"
	APIScopeRunCreate = "run_create"
	APIScopeRunCtrl   = "run_control"
	mcpAuditKeep      = 2000
)

type APIToken struct {
	ID            int64      `json:"id"`
	ProjectID     *int64     `json:"project_id,omitempty"`
	Name          string     `json:"name"`
	TokenHash     string     `json:"-"`
	TokenPrefix   string     `json:"token_prefix"`
	Scopes        []string   `json:"scopes"`
	MaxActiveRuns int        `json:"max_active_runs"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type MCPAuditEntry struct {
	ID         int64     `json:"id"`
	ProjectID  *int64    `json:"project_id,omitempty"`
	TokenID    int64     `json:"token_id"`
	TokenName  string    `json:"token_name"`
	Tool       string    `json:"tool"`
	Args       string    `json:"args"`
	OK         bool      `json:"ok"`
	Result     string    `json:"result"`
	RemoteAddr string    `json:"remote_addr"`
	DurationMS int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

var ErrAPITokenNotFound = errors.New("API token not found")

func HashAPIToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

func (t *APIToken) HasScope(scope string) bool {
	if t == nil {
		return false
	}
	if slices.Contains(t.Scopes, APIScopeWrite) {
		return true
	}
	return slices.Contains(t.Scopes, scope)
}

func (t *APIToken) AllowsProject(project int64) bool {
	if t == nil {
		return false
	}
	return t.ProjectID == nil || *t.ProjectID == project
}

func (t *APIToken) Active(now time.Time) bool {
	if t == nil || t.RevokedAt != nil {
		return false
	}
	if t.ExpiresAt != nil && now.After(*t.ExpiresAt) {
		return false
	}
	return true
}

const apiTokenCols = `id, project_id, name, token_hash, token_prefix, scopes, max_active_runs, expires_at, revoked_at, last_used_at, created_at`

func scanAPIToken(sc aegissScanner) (*APIToken, error) {
	var t APIToken
	var scopesRaw []byte
	if err := sc.Scan(
		&t.ID, &t.ProjectID, &t.Name, &t.TokenHash, &t.TokenPrefix,
		&scopesRaw, &t.MaxActiveRuns, &t.ExpiresAt, &t.RevokedAt, &t.LastUsedAt, &t.CreatedAt,
	); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(scopesRaw, &t.Scopes)
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	return &t, nil
}

func (s *AegissStore) CreateAPIToken(ctx context.Context, projectID *int64, name string, scopes []string, maxActiveRuns int, expiresAt *time.Time) (*APIToken, string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, "", err
	}
	plaintext := APITokenPrefix + hex.EncodeToString(raw[:])
	if len(scopes) == 0 {
		scopes = []string{APIScopeRead}
	}
	scopesJSON, _ := json.Marshal(scopes)
	t, err := scanAPIToken(s.pool.QueryRowContext(ctx, `
		INSERT INTO public.api_tokens(project_id, name, token_hash, token_prefix, scopes, max_active_runs, expires_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7)
		RETURNING `+apiTokenCols,
		projectID, name, HashAPIToken(plaintext), plaintext[:len(APITokenPrefix)+6], string(scopesJSON), maxActiveRuns, expiresAt,
	))
	if err != nil {
		return nil, "", err
	}
	return t, plaintext, nil
}

func (s *AegissStore) ListAPITokens(ctx context.Context, projectID int64) ([]*APIToken, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT `+apiTokenCols+` FROM public.api_tokens
		WHERE ($1::bigint = 0 OR project_id IS NULL OR project_id = $1)
		ORDER BY id DESC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *AegissStore) APITokenByHash(ctx context.Context, hash string) (*APIToken, error) {
	t, err := scanAPIToken(s.pool.QueryRowContext(ctx, `SELECT `+apiTokenCols+` FROM public.api_tokens WHERE token_hash=$1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func (s *AegissStore) TouchAPIToken(ctx context.Context, id int64) error {
	_, err := s.pool.ExecContext(ctx, `
		UPDATE public.api_tokens SET last_used_at = now()
		WHERE id=$1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')
	`, id)
	return err
}

func (s *AegissStore) RevokeAPIToken(ctx context.Context, id int64) error {
	res, err := s.pool.ExecContext(ctx, `UPDATE public.api_tokens SET revoked_at = COALESCE(revoked_at, now()) WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (s *AegissStore) DeleteAPIToken(ctx context.Context, id int64) error {
	res, err := s.pool.ExecContext(ctx, `DELETE FROM public.api_tokens WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAPITokenNotFound
	}
	return nil
}

func (s *AegissStore) InsertMCPAudit(ctx context.Context, e MCPAuditEntry) error {
	var id int64
	if err := s.pool.QueryRowContext(ctx, `
		INSERT INTO public.mcp_audit_log(project_id, token_id, token_name, tool, args, ok, result, remote_addr, duration_ms)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id
	`, e.ProjectID, e.TokenID, e.TokenName, e.Tool, e.Args, e.OK, e.Result, e.RemoteAddr, e.DurationMS).Scan(&id); err != nil {
		return err
	}
	_, err := s.pool.ExecContext(ctx, `DELETE FROM public.mcp_audit_log WHERE id <= $1`, id-mcpAuditKeep)
	return err
}

func (s *AegissStore) ListMCPAudit(ctx context.Context, projectID, tokenID int64, limit int) ([]MCPAuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT id, project_id, token_id, token_name, tool, args, ok, result, remote_addr, duration_ms, created_at
		FROM public.mcp_audit_log
		WHERE ($1::bigint = 0 OR project_id = $1) AND ($2::bigint = 0 OR token_id = $2)
		ORDER BY id DESC LIMIT $3
	`, projectID, tokenID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPAuditEntry{}
	for rows.Next() {
		var e MCPAuditEntry
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.TokenID, &e.TokenName, &e.Tool, &e.Args, &e.OK, &e.Result, &e.RemoteAddr, &e.DurationMS, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
