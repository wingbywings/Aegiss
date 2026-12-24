package runstore

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/credential"
)

var ErrCredentialUnavailable = errors.New("credential version or purpose unavailable")
var ErrCredentialVaultDisabled = errors.New("credential vault is not configured")

// HasCredentialData includes revoked credentials and historical redaction
// fingerprints. Neither may be silently assigned a newly generated key.
func (s *AegissStore) HasCredentialData(ctx context.Context) (bool, error) {
	var used bool
	err := s.pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM public.project_credentials)
		OR EXISTS (SELECT FROM public.credential_redaction_marks)
		OR EXISTS (SELECT 1 FROM public.llm_profiles WHERE api_key LIKE 'enc:v1:%')
		OR EXISTS (SELECT 1 FROM public.mcp_servers WHERE env::text LIKE '%"enc:v1:%')`).Scan(&used)
	return used, err
}

// CheckCredentialVault rejects an unrelated key before it can be locked into
// settings or used for new credentials alongside existing ones.
func (s *AegissStore) CheckCredentialVault(ctx context.Context, vault *credential.Vault) error {
	rows, err := s.pool.QueryContext(ctx, `SELECT DISTINCT project_id,key_tag FROM public.credential_redaction_marks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var project int64
		var tag []byte
		if err := rows.Scan(&project, &tag); err != nil {
			return err
		}
		expected := vault.RedactionTag(project)
		if !hmac.Equal(expected[:], tag) {
			return credential.ErrUnreadable
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Credentials created before migration 11 may not have a fingerprint.
	var ref credential.Reference
	var sealed []byte
	err = s.pool.QueryRowContext(ctx, `SELECT project_id,id,version,purpose,ciphertext
		FROM public.project_credentials WHERE revoked_at IS NULL LIMIT 1`).
		Scan(&ref.ProjectID, &ref.ID, &ref.Version, &ref.Purpose, &sealed)
	if err == nil {
		secret, openErr := vault.Open(ref, sealed)
		if openErr == nil {
			secret.Clear()
		}
		if openErr != nil {
			return openErr
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var sealedKey string
	err = s.pool.QueryRowContext(ctx, `SELECT api_key FROM public.llm_profiles WHERE api_key LIKE 'enc:v1:%' LIMIT 1`).Scan(&sealedKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = vault.OpenString("llm_profile.api_key", sealedKey)
	return err
}

type Credential struct {
	ID        int64      `json:"id,string"`
	ProjectID int64      `json:"project_id,string"`
	Version   int64      `json:"version"`
	Name      string     `json:"name"`
	Purpose   string     `json:"purpose"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

const credentialFields = "id,project_id,version,name,purpose,created_at,updated_at,revoked_at"

func scanCredential(row aegissScanner) (Credential, error) {
	var item Credential
	err := row.Scan(&item.ID, &item.ProjectID, &item.Version, &item.Name, &item.Purpose, &item.CreatedAt, &item.UpdatedAt, &item.RevokedAt)
	return item, err
}

func (s *AegissStore) CreateCredential(ctx context.Context, vault *credential.Vault, project int64, name, purpose string, value []byte, key string) (Credential, error) {
	if vault == nil {
		return Credential{}, ErrCredentialVaultDisabled
	}
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 120 || !credential.ValidPurpose(purpose) || len(value) == 0 || len(value) > credential.MaxSize {
		return Credential{}, ErrAegissConflict
	}
	if _, err := s.GetProject(ctx, project); err != nil {
		return Credential{}, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Credential{}, err
	}
	defer tx.Rollback()
	request := aegissRequest{project: &project, action: "create-credential", key: key, hash: vault.CreateDigest(name, purpose, value)}
	prior, err := request.reserve(ctx, tx)
	if err != nil {
		return Credential{}, err
	}
	if prior != 0 {
		return scanCredential(tx.QueryRowContext(ctx, `SELECT `+credentialFields+` FROM public.project_credentials WHERE project_id=$1 AND id=$2`, project, prior))
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence('public.project_credentials','id'))`).Scan(&id); err != nil {
		return Credential{}, err
	}
	sealed, err := vault.Seal(credential.Reference{ProjectID: project, ID: id, Version: 1, Purpose: purpose}, value)
	if err != nil {
		return Credential{}, err
	}
	item, err := scanCredential(tx.QueryRowContext(ctx, `INSERT INTO public.project_credentials(id,project_id,name,purpose,ciphertext)
  OVERRIDING SYSTEM VALUE VALUES ($1,$2,$3,$4,$5) ON CONFLICT (project_id,name) DO NOTHING RETURNING `+credentialFields,
		id, project, name, purpose, sealed))
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, ErrAegissConflict
	}
	if err != nil {
		return Credential{}, err
	}
	if err := request.complete(ctx, tx, item.ID); err != nil {
		return Credential{}, err
	}
	if err := recordRedactionMarks(ctx, tx, vault, project, value); err != nil {
		return Credential{}, err
	}
	return item, tx.Commit()
}

func (s *AegissStore) ListCredentials(ctx context.Context, project, after int64, limit int) ([]Credential, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+credentialFields+` FROM public.project_credentials
  WHERE project_id=$1 AND id>$2 ORDER BY id LIMIT $3`, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Credential{}
	for rows.Next() {
		item, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetCredential returns metadata for a single project credential without decrypting it.
func (s *AegissStore) GetCredential(ctx context.Context, project, id int64) (Credential, error) {
	return scanCredential(s.pool.QueryRowContext(ctx, `SELECT `+credentialFields+` FROM public.project_credentials
  WHERE project_id=$1 AND id=$2`, project, id))
}

// ListActiveCredentialsByPurpose lists non-revoked credentials matching purpose inside a project.
func (s *AegissStore) ListActiveCredentialsByPurpose(ctx context.Context, project int64, purpose string) ([]Credential, error) {
	if _, err := s.GetProject(ctx, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT `+credentialFields+` FROM public.project_credentials
  WHERE project_id=$1 AND purpose=$2 AND revoked_at IS NULL ORDER BY id ASC`, project, purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Credential{}
	for rows.Next() {
		item, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) RotateCredential(ctx context.Context, vault *credential.Vault, project, id, expected int64, value []byte) (Credential, error) {
	if vault == nil {
		return Credential{}, ErrCredentialVaultDisabled
	}
	if len(value) == 0 || len(value) > credential.MaxSize {
		return Credential{}, ErrAegissConflict
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Credential{}, err
	}
	defer tx.Rollback()
	item, err := scanCredential(tx.QueryRowContext(ctx, `SELECT `+credentialFields+` FROM public.project_credentials WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return Credential{}, err
	}
	if item.Version != expected {
		return Credential{}, ErrAegissStale
	}
	if item.RevokedAt != nil {
		return Credential{}, ErrCredentialUnavailable
	}
	if err := recordOldRedactionMarks(ctx, tx, vault, item); err != nil {
		return Credential{}, err
	}
	if err := recordRedactionMarks(ctx, tx, vault, project, value); err != nil {
		return Credential{}, err
	}
	sealed, err := vault.Seal(credential.Reference{ProjectID: project, ID: id, Version: item.Version + 1, Purpose: item.Purpose}, value)
	if err != nil {
		return Credential{}, err
	}
	item, err = scanCredential(tx.QueryRowContext(ctx, `UPDATE public.project_credentials
  SET ciphertext=$3,version=version+1,updated_at=clock_timestamp() WHERE project_id=$1 AND id=$2 RETURNING `+credentialFields, project, id, sealed))
	if err != nil {
		return Credential{}, err
	}
	return item, tx.Commit()
}

func (s *AegissStore) RevokeCredential(ctx context.Context, vault *credential.Vault, project, id, expected int64) (Credential, error) {
	return s.removeCredential(ctx, vault, project, id, expected, false)
}

// DeleteCredential frees the name but keeps historical redaction marks and
// the creation request key so a replay cannot recreate a deleted secret.
func (s *AegissStore) DeleteCredential(ctx context.Context, vault *credential.Vault, project, id, expected int64) error {
	_, err := s.removeCredential(ctx, vault, project, id, expected, true)
	return err
}

func (s *AegissStore) removeCredential(ctx context.Context, vault *credential.Vault, project, id, expected int64, permanent bool) (Credential, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return Credential{}, err
	}
	defer tx.Rollback()
	item, err := scanCredential(tx.QueryRowContext(ctx, `SELECT `+credentialFields+`
		FROM public.project_credentials WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
	if err != nil {
		return Credential{}, err
	}
	if !permanent && item.RevokedAt != nil {
		if item.Version == expected+1 {
			return item, nil
		}
		return Credential{}, ErrAegissStale
	}
	if item.Version != expected {
		return Credential{}, ErrAegissStale
	}
	if item.RevokedAt == nil && vault != nil {
		if err := recordOldRedactionMarks(ctx, tx, vault, item); err != nil && !errors.Is(err, credential.ErrUnreadable) {
			return Credential{}, err
		}
	}
	if permanent {
		if _, err := tx.ExecContext(ctx, `DELETE FROM public.project_credentials WHERE project_id=$1 AND id=$2`, project, id); err != nil {
			return Credential{}, err
		}
		return Credential{}, tx.Commit()
	}
	item, err = scanCredential(tx.QueryRowContext(ctx, `UPDATE public.project_credentials
		SET ciphertext=NULL,version=version+1,updated_at=clock_timestamp(),revoked_at=clock_timestamp()
		WHERE project_id=$1 AND id=$2 RETURNING `+credentialFields, project, id))
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

// ResolveCredential is for a connector after runtime authorization. Its
// caller supplies the project's pinned reference and the required purpose.
func (s *AegissStore) ResolveCredential(ctx context.Context, vault *credential.Vault, ref credential.Reference) (*credential.Secret, error) {
	if vault == nil {
		return nil, ErrCredentialVaultDisabled
	}
	var ciphertext []byte
	err := s.pool.QueryRowContext(ctx, `SELECT ciphertext FROM public.project_credentials
  WHERE project_id=$1 AND id=$2 AND version=$3 AND purpose=$4 AND revoked_at IS NULL`, ref.ProjectID, ref.ID, ref.Version, ref.Purpose).Scan(&ciphertext)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCredentialUnavailable
	}
	if err != nil {
		return nil, err
	}
	return vault.Open(ref, ciphertext)
}
