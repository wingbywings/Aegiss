package execution

import (
	"context"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/kalshi"
)

type storeKalshiResolver struct {
	store *db.AegissStore
	vault *credential.Vault
}

func (r *storeKalshiResolver) ListKalshiAccounts(ctx context.Context, projectID int64) ([]kalshi.AccountSummary, error) {
	items, err := r.store.ListActiveCredentialsByPurpose(ctx, projectID, kalshi.CredentialPurpose)
	if err != nil {
		return nil, err
	}
	out := make([]kalshi.AccountSummary, 0, len(items))
	for _, item := range items {
		out = append(out, kalshi.AccountSummary{
			ID:      item.ID,
			Name:    item.Name,
			Version: item.Version,
		})
	}
	return out, nil
}

func (r *storeKalshiResolver) ResolveKalshiCredential(ctx context.Context, projectID, id, version int64) (*credential.Secret, error) {
	return r.store.ResolveCredential(ctx, r.vault, credential.Reference{
		ProjectID: projectID,
		ID:        id,
		Version:   version,
		Purpose:   kalshi.CredentialPurpose,
	})
}
