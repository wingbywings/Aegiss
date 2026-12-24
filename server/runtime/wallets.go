package runtimeapi

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/wallet"
)

func (a *aegissAPI) createDomainWallet(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Mode          string `json:"mode"`
		Alias         string `json:"alias"`
		Note          string `json:"note"`
		EVMPrivateKey string `json:"evm_private_key"`
		SOLPrivateKey string `json:"sol_private_key"`
		Mnemonic      string `json:"mnemonic"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "generate"
	}
	var (
		secret wallet.WalletSecret
		err    error
	)
	switch mode {
	case "generate":
		secret, err = wallet.GenerateWallet(req.Alias, req.Note)
	case "import":
		secret, err = wallet.ImportWallet(req.Alias, req.Note, req.EVMPrivateKey, req.SOLPrivateKey, req.Mnemonic)
	default:
		aegissError(w, 422, "invalid_wallet_mode")
		return
	}
	if err != nil {
		aegissError(w, 422, "invalid_wallet")
		return
	}
	envelope, err := wallet.EncodeEnvelope(secret)
	if err != nil {
		aegissError(w, 500, "wallet_encode_failed")
		return
	}
	meta := wallet.PublicMeta{
		Alias:      secret.Alias,
		Note:       secret.Note,
		EVMAddress: secret.EVMAddress,
		SOLAddress: secret.SOLAddress,
		CreatedAt:  secret.CreatedAt,
	}
	filename := wallet.SafeFilename(secret.Alias)
	summary := wallet.FormatPublicSummary(meta)

	// Store binary envelope with nil text body so secrets are never indexed as text.
	item, err := a.store.PublishDomainDocument(r.Context(), project, db.DomainArtifact{
		Kind:     db.ArtifactWallet,
		Name:     secret.Alias,
		Summary:  summary,
		Path:     filename,
		Material: true,
	}, envelope, nil)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.syncDomainLibrary(r.Context(), project)

	// Record creation event in the centralized sharded audit log (zero secrets).
	var evID [8]byte
	_, _ = rand.Read(evID[:])
	auditStore := wallet.NewAuditStore(a.dataDir, wallet.DefaultShardMaxBytes)
	_ = auditStore.Append(project, wallet.AuditEvent{
		EventID:       "web-" + hex.EncodeToString(evID[:]),
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		Action:        "web_" + mode,
		WalletAlias:   meta.Alias,
		WalletAddress: meta.EVMAddress,
		Status:        "ok",
		Source:        "web-ui",
		Params: map[string]any{
			"evm_address": meta.EVMAddress,
			"sol_address": meta.SOLAddress,
			"filename":    filename,
		},
	})

	aegissJSON(w, http.StatusCreated, map[string]any{
		"artifact": item,
		"wallet":   meta,
	})
}

func (a *aegissAPI) listWalletAudit(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()

	var roots []string
	if exps, err := a.store.ListExplorations(ctx, project); err == nil {
		for _, exp := range exps {
			if exp != nil && exp.ID > 0 {
				roots = append(roots, a.explorationWorkspaceRoot(exp.ID))
			}
		}
	}
	if convs, err := a.store.ListConversations(ctx, project); err == nil {
		for _, c := range convs {
			if c.ID > 0 {
				roots = append(roots, a.conversationWorkspaceRoot(c.ID))
			}
		}
	}

	auditStore := wallet.NewAuditStore(a.dataDir, wallet.DefaultShardMaxBytes)
	if len(roots) > 0 {
		_ = auditStore.SyncFromWorkspaces(project, roots)
	}

	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	res, err := auditStore.Query(project, wallet.AuditFilter{
		Shard:    q.Get("shard"),
		Action:   q.Get("action"),
		Chain:    q.Get("chain"),
		Wallet:   q.Get("wallet"),
		Status:   q.Get("status"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		aegissError(w, http.StatusInternalServerError, "wallet_audit_unavailable")
		return
	}
	aegissJSON(w, http.StatusOK, res)
}
