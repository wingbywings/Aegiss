package runtimeapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/skills"
	"gopkg.in/yaml.v3"
)

type skillCandidateView struct {
	db.SkillCandidate
	Bindings               db.SkillBindings      `json:"bindings"`
	Usage                  db.SkillStats         `json:"usage"`
	ReactCalls             int64                 `json:"react_calls"`
	LastUsedAt             *time.Time            `json:"last_used_at,omitempty"`
	LastAgent              string                `json:"last_agent,omitempty"`
	BrowserCLIMode         string                `json:"browser_cli_mode,omitempty"`
	BrowserExports         bool                  `json:"browser_exports,omitempty"`
	BrowserCLIReady        bool                  `json:"browser_cli_ready,omitempty"`
	WalletSandboxReady     bool                  `json:"wallet_sandbox_ready,omitempty"`
	WalletSandboxImage     string                `json:"wallet_sandbox_image,omitempty"`
	WDKSandboxReady        bool                  `json:"wdk_sandbox_ready,omitempty"`
	WDKSandboxImage        string                `json:"wdk_sandbox_image,omitempty"`
	PolymarketSandboxReady bool                  `json:"polymarket_sandbox_ready,omitempty"`
	PolymarketSandboxImage string                `json:"polymarket_sandbox_image,omitempty"`
	KalshiCredentialsReady bool                  `json:"kalshi_credentials_ready,omitempty"`
	KalshiCredentialCount  int                   `json:"kalshi_credential_count,omitempty"`
	State                  string                `json:"state"`
	Issues                 []resource.SkillIssue `json:"dependency_issues"`
}

func (a *aegissAPI) skillView(project int64, candidate db.SkillCandidate) skillCandidateView {
	issues := candidate.Manifest.CheckDependencies(true)
	if candidate.Builtin {
		if _, ok := candidate.BuiltinPackage(); !ok {
			issues = append(issues, resource.SkillIssue{Kind: "skill", Name: candidate.Manifest.Name, Reason: "version_mismatch"})
		}
	}
	state := candidate.ReviewState
	if state == "candidate" {
		state = "pending_review"
	}
	if len(issues) != 0 && (state == "enabled" || state == "pending_review") {
		state = "blocked"
	}
	view := skillCandidateView{SkillCandidate: candidate, State: state, Issues: issues}
	if candidate.Builtin && candidate.Manifest.Name == skills.PlaywrightName {
		view.BrowserExports = a.engine.BrowserExportsReady(project)
		view.BrowserCLIMode = a.engine.BrowserCLIMode(project)
		view.BrowserCLIReady = a.engine.BrowserCLIReady(project)
	}
	if candidate.Builtin && candidate.Manifest.Name == skills.BitgetWalletName {
		if sb := a.activeSandbox(); sb != nil {
			view.WalletSandboxImage = sb.WalletImage()
			view.WalletSandboxReady = sb.WalletImageReady(context.Background())
		} else {
			view.WalletSandboxImage = "aegiss-sandbox-wallet:local"
		}
	}
	if candidate.Builtin && candidate.Manifest.Name == skills.TetherWDKName {
		if sb := a.activeSandbox(); sb != nil {
			view.WDKSandboxImage = sb.WDKImage()
			view.WDKSandboxReady = sb.WDKImageReady(context.Background())
		} else {
			view.WDKSandboxImage = "aegiss-sandbox-wdk:local"
		}
	}
	if candidate.Builtin && candidate.Manifest.Name == skills.PolymarketName {
		if sb := a.activeSandbox(); sb != nil {
			view.PolymarketSandboxImage = sb.PolymarketImage()
			view.PolymarketSandboxReady = sb.PolymarketImageReady(context.Background())
		} else {
			view.PolymarketSandboxImage = "aegiss-sandbox-polymarket:local"
		}
	}
	if candidate.Builtin && candidate.Manifest.Name == skills.KalshiName && project > 0 && a.store != nil {
		if creds, err := a.store.ListActiveCredentialsByPurpose(context.Background(), project, kalshi.CredentialPurpose); err == nil {
			view.KalshiCredentialCount = len(creds)
			view.KalshiCredentialsReady = len(creds) > 0
		}
	}
	return view
}

func (a *aegissAPI) listSkills(w http.ResponseWriter, r *http.Request) {
	project := queryProjectID(r)
	after, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := a.store.ListSkillCandidates(ctx, after, aegissPageSize+1)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	views, err := a.skillViews(ctx, project, rows)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissPage(w, views, func(item skillCandidateView) int64 { return item.ID })
}

// Candidates arrive in ascending ID order, including single-item responses.
func (a *aegissAPI) skillViews(ctx context.Context, project int64, rows []db.SkillCandidate) ([]skillCandidateView, error) {
	views := make([]skillCandidateView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	first, last := rows[0].ID, rows[len(rows)-1].ID
	bindings, err := a.store.SkillBindings(ctx, first, last)
	if err != nil {
		return nil, err
	}
	stats, err := a.store.SkillStats(ctx, first, last)
	if err != nil {
		return nil, err
	}
	reactStats, _, _ := a.store.GlobalSkillUsage(ctx)
	for _, item := range rows {
		view := a.skillView(project, item)
		view.Bindings = bindings[item.ID]
		view.Usage = stats[item.ID]
		if ru, ok := reactStats[item.ID]; ok {
			view.ReactCalls = ru.Calls
			view.LastAgent = ru.LastAgent
			if !ru.LastUsedAt.IsZero() {
				ts := ru.LastUsedAt
				view.LastUsedAt = &ts
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func (a *aegissAPI) getSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	item, err := a.store.GetSkillCandidate(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.writeSkill(w, r, http.StatusOK, queryProjectID(r), item, item.ReviewRevision)
}

func (a *aegissAPI) deleteSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteSkillCandidate(r.Context(), id, int64(revision)); err != nil {
		var conflict *db.SkillDeleteConflict
		if errors.As(err, &conflict) {
			aegissJSON(w, http.StatusConflict, map[string]string{"code": conflict.Code, "reason": conflict.Reference})
			return
		}
		aegissStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *aegissAPI) downloadBuiltinSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	item, err := a.store.GetSkillCandidate(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	pkg, ok := item.BuiltinPackage()
	if !ok {
		aegissError(w, http.StatusNotFound, "skill_package_unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+pkg.Manifest.Name+`.zip"`)
	_, _ = w.Write(pkg.Archive)
}

func (a *aegissAPI) importSkill(w http.ResponseWriter, r *http.Request) {
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var input struct {
		ProjectID int64  `json:"project_id,string"`
		UploadID  string `json:"input_version"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	project := input.ProjectID
	id, err := strconv.ParseInt(input.UploadID, 10, 64)
	if err != nil || id <= 0 || input.UploadID != strconv.FormatInt(id, 10) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_input_version")
		return
	}
	ctx := r.Context()
	upload, path, err := a.store.GetProjectUpload(ctx, project, id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	if upload.Size > resource.MaxSkillArchive {
		aegissError(w, http.StatusRequestEntityTooLarge, "skill_package_too_large")
		return
	}
	archive, err := execution.ReadProjectUpload(a.dataDir, project, path, upload, resource.MaxSkillArchive)
	if err != nil {
		aegissError(w, http.StatusConflict, "skill_input_unavailable")
		return
	}
	m, err := resource.InspectSkill(archive)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_skill_package")
		return
	}
	item, err := a.store.RegisterSkillCandidate(ctx, key, archive, m, nil, false)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.writeSkill(w, r, http.StatusCreated, project, item, item.ReviewRevision)
}

func (a *aegissAPI) reviewSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	revision, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	var input struct {
		Digest   string `json:"sha256"`
		Decision string `json:"decision"`
	}
	if !aegissDecode(w, r, &input) {
		return
	}
	var state string
	switch input.Decision {
	case "enable":
		state = "enabled"
	case "reject":
		state = "rejected"
	case "revoke":
		state = "revoked"
	default:
		aegissError(w, http.StatusUnprocessableEntity, "invalid_skill_review")
		return
	}
	ctx := r.Context()
	if state == "enabled" {
		candidate, err := a.store.GetSkillCandidate(ctx, id)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if candidate.SHA256 != input.Digest || candidate.ReviewRevision != int64(revision) {
			aegissStoreError(w, db.ErrAegissStale)
			return
		}
		if issues := a.skillView(queryProjectID(r), candidate).Issues; len(issues) != 0 {
			aegissJSON(w, http.StatusConflict, map[string]any{"code": "skill_dependencies_unavailable", "dependency_issues": issues})
			return
		}
		if candidate.Builtin && candidate.Manifest.Name == skills.BitgetWalletName {
			if sb := a.activeSandbox(); sb != nil && sb.Enabled() && !sb.WalletImageReady(ctx) {
				aegissJSON(w, http.StatusConflict, map[string]any{
					"code":  "wallet_sandbox_image_missing",
					"image": sb.WalletImage(),
				})
				return
			}
		}
		if candidate.Builtin && candidate.Manifest.Name == skills.TetherWDKName {
			if sb := a.activeSandbox(); sb != nil && sb.Enabled() && !sb.WDKImageReady(ctx) {
				aegissJSON(w, http.StatusConflict, map[string]any{
					"code":  "wdk_sandbox_image_missing",
					"image": sb.WDKImage(),
				})
				return
			}
		}
		if _, err := execution.ReadSkillGuidance(ctx, a.store, a.dataDir, candidate); err != nil {
			aegissError(w, http.StatusConflict, "skill_input_unavailable")
			return
		}
	}
	item, err := a.store.ReviewSkillCandidate(ctx, id, int64(revision), input.Digest, state)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	a.writeSkill(w, r, http.StatusOK, queryProjectID(r), item, item.ReviewRevision)
}

func (a *aegissAPI) writeSkill(w http.ResponseWriter, r *http.Request, status int, project int64, item db.SkillCandidate, revision int64) {
	views, err := a.skillViews(r.Context(), project, []db.SkillCandidate{item})
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, status, int(revision), views[0])
}

func (a *aegissAPI) skillUsage(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	before, ok := aegissCursor(w, r)
	if !ok {
		return
	}
	if _, err := a.store.GetSkillCandidate(r.Context(), id); err != nil {
		aegissStoreError(w, err)
		return
	}
	rows, err := a.store.ListSkillUsage(r.Context(), id, before, aegissPageSize+1, r.URL.Query().Get("agent"))
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	_, reactEvents, _ := a.store.GlobalSkillUsage(r.Context())
	filteredReact := make([]db.ReactSkillUseEvent, 0, len(reactEvents))
	agentFilter := r.URL.Query().Get("agent")
	for _, ev := range reactEvents {
		if ev.SkillID == id && (agentFilter == "" || ev.AgentRole == agentFilter) {
			filteredReact = append(filteredReact, ev)
		}
	}
	var next string
	if len(rows) > aegissPageSize {
		rows = rows[:aegissPageSize]
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(rows[len(rows)-1].ID, 10)))
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"items":        rows,
		"next_cursor":  next,
		"react_events": filteredReact,
	})
}

func buildSkillZip(name, description, version, rawContent string) ([]byte, resource.SkillManifest, error) {
	content := strings.ReplaceAll(rawContent, "\r\n", "\n")
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "---\n") && trimmed != "---" {
		fmBytes, err := yaml.Marshal(struct {
			Name        string `yaml:"name"`
			Description string `yaml:"description"`
		}{
			Name:        strings.TrimSpace(name),
			Description: strings.TrimSpace(description),
		})
		if err != nil {
			return nil, resource.SkillManifest{}, err
		}
		content = "---\n" + string(fmBytes) + "---\n\n" + strings.TrimLeft(content, "\n")
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	sf, err := zw.Create("SKILL.md")
	if err != nil {
		return nil, resource.SkillManifest{}, err
	}
	if _, err := sf.Write([]byte(content)); err != nil {
		return nil, resource.SkillManifest{}, err
	}
	version = strings.TrimSpace(version)
	if version != "" && version != "1" {
		cfgRaw, err := json.Marshal(struct {
			SchemaVersion int    `json:"schema_version"`
			Version       string `json:"version"`
		}{
			SchemaVersion: 1,
			Version:       version,
		})
		if err != nil {
			return nil, resource.SkillManifest{}, err
		}
		cf, err := zw.Create("aegiss.json")
		if err != nil {
			return nil, resource.SkillManifest{}, err
		}
		if _, err := cf.Write(cfgRaw); err != nil {
			return nil, resource.SkillManifest{}, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, resource.SkillManifest{}, err
	}
	zipBytes := buf.Bytes()
	manifest, err := resource.InspectSkill(zipBytes)
	if err != nil {
		return nil, resource.SkillManifest{}, err
	}
	return zipBytes, manifest, nil
}

func (a *aegissAPI) getSkillContent(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	item, err := a.store.GetSkillCandidate(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	content, err := execution.ReadSkillGuidance(r.Context(), a.store, a.dataDir, item)
	if err != nil {
		aegissError(w, http.StatusConflict, "skill_content_unavailable")
		return
	}
	aegissJSON(w, http.StatusOK, map[string]any{
		"id":          strconv.FormatInt(item.ID, 10),
		"name":        item.Manifest.Name,
		"description": item.Manifest.Description,
		"version":     item.Manifest.Version,
		"builtin":     item.Builtin,
		"editable":    !item.Builtin,
		"content":     content,
	})
}

func (a *aegissAPI) persistInlineSkill(w http.ResponseWriter, r *http.Request, replaceCandidate *db.SkillCandidate, name, description, version, content string, enable bool) {
	zipBytes, manifest, err := buildSkillZip(name, description, version, content)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_skill_package")
		return
	}
	enable = enable && len(manifest.CheckDependencies(true)) == 0
	item, err := a.store.RegisterSkillCandidate(r.Context(), "", zipBytes, manifest, replaceCandidate, enable)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	status := http.StatusCreated
	if replaceCandidate != nil {
		status = http.StatusOK
	}
	a.writeSkill(w, r, status, queryProjectID(r), item, item.ReviewRevision)
}

func (a *aegissAPI) createInlineSkill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Content     string `json:"content"`
		Enable      bool   `json:"enable"`
	}
	if !aegissDecodeLimit(w, r, &req, resource.MaxSkillArchive) {
		return
	}
	a.persistInlineSkill(w, r, nil, req.Name, req.Description, req.Version, req.Content, req.Enable)
}

func (a *aegissAPI) updateInlineSkill(w http.ResponseWriter, r *http.Request) {
	id, ok := aegissID(w, r, "skill")
	if !ok {
		return
	}
	existing, err := a.store.GetSkillCandidate(r.Context(), id)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	expected, ok := aegissExpected(w, r)
	if !ok {
		return
	}
	if existing.ReviewRevision != int64(expected) {
		aegissStoreError(w, db.ErrAegissStale)
		return
	}
	if existing.Builtin {
		aegissError(w, http.StatusConflict, "builtin_skill_readonly")
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Content     string `json:"content"`
		Enable      *bool  `json:"enable"`
	}
	if !aegissDecodeLimit(w, r, &req, resource.MaxSkillArchive) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = existing.Manifest.Name
	}
	if strings.TrimSpace(req.Description) == "" {
		req.Description = existing.Manifest.Description
	}
	if strings.TrimSpace(req.Version) == "" {
		req.Version = existing.Manifest.Version
	}
	enable := existing.ReviewState == "enabled"
	if req.Enable != nil {
		enable = *req.Enable
	}
	a.persistInlineSkill(w, r, &existing, req.Name, req.Description, req.Version, req.Content, enable)
}

func (a *aegissAPI) agentSkills(w http.ResponseWriter, r *http.Request) {
	project, agent, ok := agentBindingTarget(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPut {
		revision, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var req struct {
			Skills []string `json:"skills"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		if req.Skills == nil {
			aegissError(w, 422, "invalid_skill_grant")
			return
		}
		ids := make([]int64, len(req.Skills))
		for i, v := range req.Skills {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id <= 0 || strconv.FormatInt(id, 10) != v {
				aegissError(w, 422, "invalid_skill_grant")
				return
			}
			ids[i] = id
		}
		err := a.store.SaveSkillSelection(r.Context(), project, agent, revision, ids)
		if errors.Is(err, db.ErrInvalidSkillGrant) {
			aegissError(w, 422, "invalid_skill_grant")
			return
		}
		if err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	data, err := a.store.SkillSelection(r.Context(), project, agent)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, 200, data.Revision, data)
}

func (a *aegissAPI) skillPolicy(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	if r.Method == http.MethodPut {
		var req struct {
			Revision int      `json:"revision"`
			Inherit  bool     `json:"inherit"`
			Allowed  []string `json:"allowed"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		if !req.Inherit && req.Allowed == nil {
			aegissError(w, 422, "missing_allowlist")
			return
		}
		if req.Inherit {
			req.Allowed = nil
		}
		if err := a.store.SaveProjectSkillPolicy(r.Context(), project, db.ProjectSkillPolicy{Revision: req.Revision, Allowed: req.Allowed}); err != nil {
			aegissStoreError(w, err)
			return
		}
	}
	policy, err := a.store.ProjectSkillPolicy(r.Context(), project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissJSON(w, 200, policy)
}
