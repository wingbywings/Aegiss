package runstore

import (
	"context"
	"crypto/hmac"
	"database/sql"

	"github.com/wingbywings/Aegiss/internal/credential"
)

// RedactProjectText protects an outward-facing or searchable copy. Credentials
// stay inside the vault boundary and are cleared as soon as each match is tested.
func (s *AegissStore) RedactProjectText(ctx context.Context, vault *credential.Vault, project int64, input string) (string, error) {
	redact, err := s.ProjectTextRedactor(ctx, vault, project)
	if err != nil {
		return "", err
	}
	return redact(input), nil
}

func (s *AegissStore) ProjectTextRedactor(ctx context.Context, vault *credential.Vault, project int64) (func(string) string, error) {
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	redact, err := projectTextRedactorTx(ctx, tx, vault, project)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return redact, nil
}

func projectTextRedactorTx(ctx context.Context, tx *sql.Tx, vault *credential.Vault, project int64) (func(string) string, error) {
	var marks []credential.RedactionMark
	stored, err := tx.QueryContext(ctx, `SELECT byte_length,key_tag,prefix_mac,exact_mac
		FROM public.credential_redaction_marks WHERE project_id=$1`, project)
	if err != nil {
		return nil, err
	}
	defer stored.Close()
	var tag [32]byte
	if vault != nil {
		tag = vault.RedactionTag(project)
	}
	for stored.Next() {
		var size int
		var previous, prefix, exact []byte
		if err := stored.Scan(&size, &previous, &prefix, &exact); err != nil {
			return nil, err
		}
		if vault == nil || !hmac.Equal(tag[:], previous) {
			return nil, credential.ErrUnreadable
		}
		mark, err := credential.DecodeRedactionMark(size, prefix, exact)
		if err != nil {
			return nil, err
		}
		marks = append(marks, mark)
	}
	if err := stored.Close(); err != nil {
		return nil, err
	}
	if err := stored.Err(); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,version,purpose,ciphertext FROM public.project_credentials
		WHERE project_id=$1 AND revoked_at IS NULL ORDER BY id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	present := make(map[credential.RedactionMark]bool, len(marks))
	for _, mark := range marks {
		present[mark] = true
	}
	for rows.Next() {
		if vault == nil {
			return nil, ErrCredentialVaultDisabled
		}
		ref := credential.Reference{ProjectID: project}
		var ciphertext []byte
		if err := rows.Scan(&ref.ID, &ref.Version, &ref.Purpose, &ciphertext); err != nil {
			return nil, err
		}
		secret, err := vault.Open(ref, ciphertext)
		if err != nil {
			return nil, err
		}
		value := secret.Bytes()
		for _, mark := range vault.RedactionMarks(project, value) {
			if !present[mark] {
				marks = append(marks, mark)
				present[mark] = true
			}
		}
		clear(value)
		secret.Clear()
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if vault == nil {
		return func(text string) string { return text }, nil
	}
	return vault.HistoricalRedactor(project, marks), nil
}

func recordRedactionMarks(ctx context.Context, tx *sql.Tx, vault *credential.Vault, project int64, value []byte) error {
	tag := vault.RedactionTag(project)
	for _, mark := range vault.RedactionMarks(project, value) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.credential_redaction_marks
			(project_id,byte_length,key_tag,prefix_mac,exact_mac) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
			project, mark.Bytes, tag[:], mark.Prefix[:], mark.Exact[:]); err != nil {
			return err
		}
	}
	return nil
}

func recordOldRedactionMarks(ctx context.Context, tx *sql.Tx, vault *credential.Vault, item Credential) error {
	var ciphertext []byte
	if err := tx.QueryRowContext(ctx, `SELECT ciphertext FROM public.project_credentials WHERE project_id=$1 AND id=$2`,
		item.ProjectID, item.ID).Scan(&ciphertext); err != nil {
		return err
	}
	ref := credential.Reference{ProjectID: item.ProjectID, ID: item.ID, Version: item.Version, Purpose: item.Purpose}
	secret, err := vault.Open(ref, ciphertext)
	if err != nil {
		return err
	}
	defer secret.Clear()
	value := secret.Bytes()
	defer clear(value)
	return recordRedactionMarks(ctx, tx, vault, item.ProjectID, value)
}
