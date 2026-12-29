package runtimeapi

import (
	"errors"
	"net/http"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
)

func (a *aegissAPI) credentials(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		after, ok := aegissCursor(w, r)
		if !ok {
			return
		}
		items, err := a.store.ListCredentials(r.Context(), project, after, aegissPageSize+1)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		aegissPage(w, items, func(item db.Credential) int64 { return item.ID })
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var input struct {
		Name    string `json:"name"`
		Purpose string `json:"purpose"`
		Value   string `json:"value"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	value := []byte(input.Value)
	defer clear(value)
	if len(value) == 0 || len(value) > credential.MaxSize || !credential.ValidPurpose(input.Purpose) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_credential")
		return
	}
	if input.Purpose == kalshi.CredentialPurpose {
		parsed, err := kalshi.ParseCredentialPayload(value)
		if err != nil {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_kalshi_credential")
			return
		}
		parsed.Clear()
	}
	if input.Purpose == polymarket.RelayerCredentialPurpose {
		parsed, err := polymarket.ParseRelayerCredentialPayload(value)
		if err != nil {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_polymarket_credential")
			return
		}
		parsed.Clear()
	}
	item, err := a.store.CreateCredential(r.Context(), a.vault, project, input.Name, input.Purpose, value, key)
	if err != nil {
		credentialError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, int(item.Version), item)
}

func (a *aegissAPI) rotateCredential(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "credential")
	if !ok {
		return
	}
	version, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	var input struct {
		Value string `json:"value"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	value := []byte(input.Value)
	defer clear(value)
	if len(value) == 0 || len(value) > credential.MaxSize {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_credential")
		return
	}
	existing, err := a.store.GetCredential(r.Context(), project, id)
	if err != nil {
		credentialError(w, err)
		return
	}
	if existing.Purpose == kalshi.CredentialPurpose {
		parsed, perr := kalshi.ParseCredentialPayload(value)
		if perr != nil {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_kalshi_credential")
			return
		}
		parsed.Clear()
	}
	if existing.Purpose == polymarket.RelayerCredentialPurpose {
		parsed, perr := polymarket.ParseRelayerCredentialPayload(value)
		if perr != nil {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_polymarket_credential")
			return
		}
		parsed.Clear()
	}
	item, err := a.store.RotateCredential(r.Context(), a.vault, project, id, int64(version), value)
	if err != nil {
		credentialError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, int(item.Version), item)
}

func (a *aegissAPI) revokeCredential(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "credential")
	if !ok {
		return
	}
	version, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	item, err := a.store.RevokeCredential(r.Context(), a.vault, project, id, int64(version))
	if err != nil {
		credentialError(w, err)
		return
	}
	aegissResource(w, http.StatusOK, int(item.Version), item)
}

func (a *aegissAPI) deleteCredential(w http.ResponseWriter, r *http.Request) {
	project, id, ok := aegissPair(w, r, "credential")
	if !ok {
		return
	}
	version, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteCredential(r.Context(), a.vault, project, id, int64(version)); err != nil {
		credentialError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func credentialError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrCredentialVaultDisabled):
		aegissError(w, http.StatusServiceUnavailable, "credential_vault_disabled")
	case errors.Is(err, db.ErrCredentialUnavailable):
		aegissError(w, http.StatusConflict, "credential_unavailable")
	default:
		aegissStoreError(w, err)
	}
}
