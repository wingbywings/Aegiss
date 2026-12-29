package execution

import (
	"context"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/polymarket"
)

type storePolymarketResolver struct {
	store *db.AegissStore
	vault *credential.Vault
}

func (r *storePolymarketResolver) ResolvePolymarketRelayer(ctx context.Context, projectID int64) (*polymarket.RelayerCredential, error) {
	items, err := r.store.ListActiveCredentialsByPurpose(ctx, projectID, polymarket.RelayerCredentialPurpose)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	item := items[0]
	sec, err := r.store.ResolveCredential(ctx, r.vault, credential.Reference{
		ProjectID: projectID,
		ID:        item.ID,
		Version:   item.Version,
		Purpose:   polymarket.RelayerCredentialPurpose,
	})
	if err != nil {
		return nil, err
	}
	defer sec.Clear()
	return polymarket.ParseRelayerCredentialPayload(sec.Bytes())
}
