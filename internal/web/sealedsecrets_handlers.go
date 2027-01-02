package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/sealedsecrets"
	"github.com/zkingboos/verto/internal/store"
)

const (
	sealedSecretsWait        = 10 * time.Second
	sealedSecretsChangesShow = 25
)

// isVertoManagedSealedSecret reports whether a SealedSecret is owned by Verto
// itself (and must never be modified or restarted through this feature).
func isVertoManagedSealedSecret(s agentrpc.SealedSecretInfo) bool {
	return s.Name == provision.SecretName ||
		s.Labels["app.kubernetes.io/managed-by"] == "verto" ||
		s.TemplateLabels["app.kubernetes.io/managed-by"] == "verto"
}

type sealedSecretView struct {
	Name               string   `json:"name"`
	Namespace          string   `json:"namespace"`
	Scope              string   `json:"scope"`
	Keys               []string `json:"keys"`
	LegacyData         bool     `json:"legacy_data,omitempty"`
	Synced             string   `json:"synced"`
	Message            string   `json:"message,omitempty"`
	Generation         int64    `json:"generation"`
	ObservedGeneration int64    `json:"observed_generation"`
	CreatedAt          string   `json:"created_at,omitempty"`
}

type sealedSecretChangeView struct {
	ID                 string   `json:"id"`
	SecretName         string   `json:"secret_name"`
	KeyName            string   `json:"key_name"`
	Operation          string   `json:"operation"`
	Repo               string   `json:"repo"`
	BaseBranch         string   `json:"base_branch"`
	Branch             string   `json:"branch"`
	PRNumber           int32    `json:"pr_number"`
	PRURL              string   `json:"pr_url"`
	Files              []string `json:"files"`
	State              string   `json:"state"`
	Actor              string   `json:"actor"`
	MergedAt           string   `json:"merged_at,omitempty"`
	AppliedAt          string   `json:"applied_at,omitempty"`
	CreatedAt          string   `json:"created_at,omitempty"`
	CheckedAt          string   `json:"checked_at,omitempty"`
	Applied            bool     `json:"applied"`
	Synced             string   `json:"synced,omitempty"`
	SyncMessage        string   `json:"sync_message,omitempty"`
	Generation         int64    `json:"generation,omitempty"`
	ObservedGeneration int64    `json:"observed_generation,omitempty"`
}

type sealedSecretCertView struct {
	SPKI        string `json:"spki"`
	Fingerprint string `json:"fingerprint"`
}

func (h *Handler) sealedSecretsGH(ctx context.Context) (*sealedsecrets.GitHub, bool) {
	if h.recipes == nil {
		return nil, false
	}
	var gh *deploy.GitHubSource
	switch src := h.recipes.(type) {
	case *deploy.GitHubSource:
		gh = src
	case *instance.RecipeSource:
		cur, err := src.Current(ctx)
		if err != nil {
			return nil, false
		}
		if g, ok := cur.(*deploy.GitHubSource); ok {
			gh = g
		}
	}
	if gh == nil {
		return nil, false
	}
	return sealedsecrets.NewGitHub(gh.APIBase(), gh.TokenSource()), true
}

func (h *Handler) fetchLiveSealedSecrets(ctx context.Context, cluster, namespace string, includeCert bool) (agentrpc.SealedSecretsResult, string, error) {
	var empty agentrpc.SealedSecretsResult
	if !h.agentOnline(ctx, cluster) {
		return empty, "", errors.New("agent is offline for cluster " + cluster)
	}
	row, err := h.cmds.Enqueue(ctx, cluster, agentrpc.KindSealedSecrets, agentrpc.SealedSecretsPayload{
		Namespace:   namespace,
		IncludeCert: includeCert,
	})
	if err != nil {
		return empty, "", err
	}
	row, err = h.cmds.Wait(ctx, row.ID, sealedSecretsWait)
	if err != nil {
		return empty, "", err
	}
	if row.Status == agentrpc.StatusPending || row.Status == agentrpc.StatusClaimed {
		return empty, "", errors.New("timed out waiting for the cluster agent to respond")
	}
	if row.Status == agentrpc.StatusError {
		return empty, "", errors.New(row.Error)
	}
	var res agentrpc.SealedSecretsResult
	if err := agentrpc.DecodeResult(row, &res); err != nil {
		return empty, "", errors.New("invalid agent response: " + err.Error())
	}
	return res, timeAgo(row.CompletedAt), nil
}

func (h *Handler) latestLiveSealedSecrets(ctx context.Context, cluster, namespace string) (agentrpc.SealedSecretsResult, string, bool) {
	row, ok, err := h.cmds.LatestForNamespace(ctx, cluster, agentrpc.KindSealedSecrets, namespace)
	if err != nil || !ok {
		return agentrpc.SealedSecretsResult{}, "", false
	}
	if row.Status != agentrpc.StatusDone {
		return agentrpc.SealedSecretsResult{}, timeAgo(row.CompletedAt), false
	}
	var res agentrpc.SealedSecretsResult
	if err := agentrpc.DecodeResult(row, &res); err != nil {
		return agentrpc.SealedSecretsResult{}, timeAgo(row.CompletedAt), false
	}
	return res, timeAgo(row.CompletedAt), true
}

func toSealedSecretViews(secrets []agentrpc.SealedSecretInfo) []sealedSecretView {
	out := make([]sealedSecretView, 0, len(secrets))
	for _, s := range secrets {
		if isVertoManagedSealedSecret(s) {
			continue
		}
		keys := make([]string, 0, len(s.EncryptedData))
		for k := range s.EncryptedData {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out = append(out, sealedSecretView{
			Name:               s.Name,
			Namespace:          s.Namespace,
			Scope:              string(sealedsecrets.ScopeFromAnnotations(s.Annotations)),
			Keys:               keys,
			LegacyData:         s.LegacyData,
			Synced:             s.Synced,
			Message:            s.Message,
			Generation:         s.Generation,
			ObservedGeneration: s.ObservedGeneration,
			CreatedAt:          s.CreatedAt,
		})
	}
	return out
}

func findLiveSealedSecret(secrets []agentrpc.SealedSecretInfo, name string) (agentrpc.SealedSecretInfo, bool) {
	for _, s := range secrets {
		if s.Name == name {
			return s, true
		}
	}
	return agentrpc.SealedSecretInfo{}, false
}

func toSealedSecretChangeViews(rows []store.SealedSecretChange, live []agentrpc.SealedSecretInfo) []sealedSecretChangeView {
	byName := make(map[string]agentrpc.SealedSecretInfo, len(live))
	for _, s := range live {
		byName[s.Name] = s
	}
	out := make([]sealedSecretChangeView, 0, len(rows))
	for _, c := range rows {
		files := c.Files
		if files == nil {
			files = []string{}
		}
		v := sealedSecretChangeView{
			ID:         deploy.UUIDString(c.ID),
			SecretName: c.SecretName,
			KeyName:    c.KeyName,
			Operation:  c.Operation,
			Repo:       c.Repo,
			BaseBranch: c.BaseBranch,
			Branch:     c.Branch,
			PRNumber:   c.PrNumber,
			PRURL:      c.PrUrl,
			Files:      files,
			State:      c.State,
			Actor:      c.Actor,
			Applied:    c.AppliedAt.Valid,
		}
		if c.MergedAt.Valid {
			v.MergedAt = c.MergedAt.Time.UTC().Format(time.RFC3339)
		}
		if c.AppliedAt.Valid {
			v.AppliedAt = c.AppliedAt.Time.UTC().Format(time.RFC3339)
		}
		if c.CreatedAt.Valid {
			v.CreatedAt = c.CreatedAt.Time.UTC().Format(time.RFC3339)
		}
		if c.CheckedAt.Valid {
			v.CheckedAt = c.CheckedAt.Time.UTC().Format(time.RFC3339)
		}
		if s, ok := byName[c.SecretName]; ok {
			v.Synced = s.Synced
			v.SyncMessage = s.Message
			v.Generation = s.Generation
			v.ObservedGeneration = s.ObservedGeneration
			if ct, exists := s.EncryptedData[c.KeyName]; exists && sealedsecrets.Fingerprint(ct) == c.CiphertextSha256 {
				v.Applied = true
			}
		}
		out = append(out, v)
	}
	return out
}

func writeSealedJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSealedError(w http.ResponseWriter, status int, code, msg string) {
	body := map[string]string{"error": msg}
	if code != "" {
		body["code"] = code
	}
	writeSealedJSON(w, status, body)
}

func (h *Handler) buildSealedSecretsResponse(r *http.Request, ws store.Workspace, env store.Environment, res agentrpc.SealedSecretsResult, updated string, liveErr string, hasData bool) (map[string]any, error) {
	ctx := r.Context()
	reposRows, err := h.q.ListSealedSecretRepos(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	repos := make([]string, 0, len(reposRows))
	for _, rr := range reposRows {
		repos = append(repos, rr.Repo)
	}
	changeRows, err := h.q.ListSealedSecretChangesForEnvironment(ctx, store.ListSealedSecretChangesForEnvironmentParams{
		EnvironmentID: env.ID,
		Limit:         sealedSecretsChangesShow,
	})
	if err != nil {
		return nil, err
	}
	_, ghOK := h.sealedSecretsGH(ctx)
	var certView *sealedSecretCertView
	var certErr string
	if res.Cert != "" {
		if parsed, err := sealedsecrets.ParseCert([]byte(res.Cert)); err == nil {
			certView = &sealedSecretCertView{
				SPKI:        base64.StdEncoding.EncodeToString(parsed.SPKI),
				Fingerprint: parsed.Fingerprint,
			}
		} else {
			certErr = err.Error()
		}
	} else if res.CertError != "" {
		certErr = res.CertError
	}

	return map[string]any{
		"available":         res.Available,
		"has_data":          hasData,
		"updated":           updated,
		"error":             liveErr,
		"agent_online":      h.agentOnline(ctx, ws.Cluster),
		"secrets":           toSealedSecretViews(res.Secrets),
		"repos":             repos,
		"changes":           toSealedSecretChangeViews(changeRows, res.Secrets),
		"cert":              certView,
		"cert_error":        certErr,
		"github_configured": ghOK,
		"can_edit":          can(r, rbac.ProjectSealedSecretsEdit),
		"can_manage_repos":  can(r, rbac.ProjectUpdate),
		"can_restart":       can(r, rbac.ProjectPodsRestart),
	}, nil
}

// GET .../sealed-secrets
func (h *Handler) sealedSecretsState(w http.ResponseWriter, r *http.Request) {
	ws, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	wantCert := r.URL.Query().Get("cert") == "1" && can(r, rbac.ProjectSealedSecretsEdit)
	var (
		res     agentrpc.SealedSecretsResult
		updated string
		hasData bool
		liveErr string
	)
	if wantCert {
		res, updated, err = h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, true)
		if err != nil {
			liveErr = err.Error()
		} else {
			hasData = true
		}
	} else {
		res, updated, hasData = h.latestLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace)
		res.Cert = ""
		res.CertError = ""
	}
	resp, err := h.buildSealedSecretsResponse(r, ws, env, res, updated, liveErr, hasData)
	if err != nil {
		slog.Error("build sealed secrets response", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeSealedJSON(w, http.StatusOK, resp)
}

// POST .../sealed-secrets/refresh
func (h *Handler) sealedSecretsRefresh(w http.ResponseWriter, r *http.Request) {
	ws, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	wantCert := r.URL.Query().Get("cert") == "1" && can(r, rbac.ProjectSealedSecretsEdit)
	res, updated, fetchErr := h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, wantCert)
	var liveErr string
	hasData := fetchErr == nil
	if fetchErr != nil {
		liveErr = fetchErr.Error()
	}
	resp, err := h.buildSealedSecretsResponse(r, ws, env, res, updated, liveErr, hasData)
	if err != nil {
		slog.Error("build sealed secrets refresh response", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeSealedJSON(w, http.StatusOK, resp)
}

// POST .../sealed-secrets/repos
func (h *Handler) sealedSecretsRepoAdd(w http.ResponseWriter, r *http.Request) {
	_, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	var req struct {
		Repo string `json:"repo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	repo := strings.TrimSpace(req.Repo)
	if !sealedsecrets.ValidRepo(repo) {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "repository must be in owner/name format")
		return
	}
	actor := auth.RequestAuthFromContext(r.Context()).User.Login
	if err := h.q.AddSealedSecretRepo(r.Context(), store.AddSealedSecretRepoParams{
		EnvironmentID: env.ID,
		Repo:          repo,
		AddedBy:       actor,
	}); err != nil {
		slog.Error("add sealed secret repo", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	audit.AddMeta(r.Context(), "repo", repo)
	repos, err := h.q.ListSealedSecretRepos(r.Context(), env.ID)
	if err != nil {
		slog.Error("list sealed secret repos", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	out := make([]string, 0, len(repos))
	for _, rr := range repos {
		out = append(out, rr.Repo)
	}
	writeSealedJSON(w, http.StatusOK, map[string]any{"repos": out})
}

// POST .../sealed-secrets/repos/delete
func (h *Handler) sealedSecretsRepoDelete(w http.ResponseWriter, r *http.Request) {
	_, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	var req struct {
		Repo string `json:"repo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	repo := strings.TrimSpace(req.Repo)
	if err := h.q.DeleteSealedSecretRepo(r.Context(), store.DeleteSealedSecretRepoParams{
		EnvironmentID: env.ID,
		Repo:          repo,
	}); err != nil {
		slog.Error("delete sealed secret repo", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	audit.AddMeta(r.Context(), "repo", repo)
	repos, err := h.q.ListSealedSecretRepos(r.Context(), env.ID)
	if err != nil {
		slog.Error("list sealed secret repos", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	out := make([]string, 0, len(repos))
	for _, rr := range repos {
		out = append(out, rr.Repo)
	}
	writeSealedJSON(w, http.StatusOK, map[string]any{"repos": out})
}

func (h *Handler) repoAllowlisted(ctx context.Context, envID pgtype.UUID, repo string) (bool, error) {
	rows, err := h.q.ListSealedSecretRepos(ctx, envID)
	if err != nil {
		return false, err
	}
	for _, rr := range rows {
		if rr.Repo == repo {
			return true, nil
		}
	}
	return false, nil
}

// POST .../sealed-secrets/plan
func (h *Handler) sealedSecretsPlan(w http.ResponseWriter, r *http.Request) {
	ws, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	var req struct {
		Secret string `json:"secret"`
		Key    string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	secretName := strings.TrimSpace(req.Secret)
	keyName := strings.TrimSpace(req.Key)
	if err := sealedsecrets.ValidateObjectName(secretName); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sealedsecrets.ValidateKeyName(keyName); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	gh, ok := h.sealedSecretsGH(r.Context())
	if !ok {
		writeSealedError(w, http.StatusBadRequest, "github_not_configured", "GitHub App is not configured on this Verto instance")
		return
	}
	repoRows, err := h.q.ListSealedSecretRepos(r.Context(), env.ID)
	if err != nil {
		slog.Error("list sealed secret repos for plan", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if len(repoRows) == 0 {
		writeSealedError(w, http.StatusBadRequest, "no_repos", "no repositories are allowlisted for this environment yet")
		return
	}
	res, _, err := h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, false)
	if err != nil {
		writeSealedError(w, http.StatusBadGateway, "agent_error", err.Error())
		return
	}
	sec, found := findLiveSealedSecret(res.Secrets, secretName)
	if !found {
		writeSealedError(w, http.StatusNotFound, "secret_not_found", "SealedSecret not found in namespace "+env.Namespace)
		return
	}
	if isVertoManagedSealedSecret(sec) {
		writeSealedError(w, http.StatusForbidden, "managed_secret", "verto-managed secrets cannot be edited via pull request")
		return
	}
	if sec.LegacyData {
		writeSealedError(w, http.StatusBadRequest, "legacy_data", "this SealedSecret uses the deprecated single-blob spec.data format and cannot be updated per key")
		return
	}
	live := sealedsecrets.Live{
		Name:      sec.Name,
		Namespace: sec.Namespace,
		Scope:     sealedsecrets.ScopeFromAnnotations(sec.Annotations),
		Keys:      sec.EncryptedData,
	}
	repos := make([]string, 0, len(repoRows))
	for _, rr := range repoRows {
		repos = append(repos, rr.Repo)
	}
	audit.AddMeta(r.Context(), "secret", secretName)
	audit.AddMeta(r.Context(), "key", keyName)
	audit.AddMeta(r.Context(), "operation", string(live.OperationFor(keyName)))
	svc := &sealedsecrets.Service{GH: gh}
	plans := svc.Plan(r.Context(), live, keyName, repos)
	writeSealedJSON(w, http.StatusOK, map[string]any{
		"secret":    secretName,
		"namespace": sec.Namespace,
		"key":       keyName,
		"operation": string(live.OperationFor(keyName)),
		"scope":     string(live.Scope),
		"plans":     plans,
	})
}

// POST .../sealed-secrets/apply
func (h *Handler) sealedSecretsApply(w http.ResponseWriter, r *http.Request) {
	ws, app, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	var req struct {
		Secret          string                 `json:"secret"`
		Key             string                 `json:"key"`
		Ciphertext      string                 `json:"ciphertext"`
		Scope           string                 `json:"scope"`
		CertFingerprint string                 `json:"cert_fingerprint"`
		Repo            string                 `json:"repo"`
		Targets         []sealedsecrets.Target `json:"targets"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	secretName := strings.TrimSpace(req.Secret)
	keyName := strings.TrimSpace(req.Key)
	repo := strings.TrimSpace(req.Repo)
	if err := sealedsecrets.ValidateObjectName(secretName); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sealedsecrets.ValidateKeyName(keyName); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !sealedsecrets.ValidRepo(repo) {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid repository")
		return
	}
	allowed, err := h.repoAllowlisted(r.Context(), env.ID, repo)
	if err != nil {
		slog.Error("check sealed secret repo allowlist", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if !allowed {
		writeSealedError(w, http.StatusForbidden, "repo_not_allowed", repo+" is not allowlisted for this environment")
		return
	}
	gh, ok := h.sealedSecretsGH(r.Context())
	if !ok {
		writeSealedError(w, http.StatusBadRequest, "github_not_configured", "GitHub App is not configured on this Verto instance")
		return
	}
	res, _, err := h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, true)
	if err != nil {
		writeSealedError(w, http.StatusBadGateway, "agent_error", err.Error())
		return
	}
	if res.Cert == "" {
		msg := res.CertError
		if msg == "" {
			msg = "could not read the controller sealing certificate"
		}
		writeSealedError(w, http.StatusBadGateway, "cert_unavailable", msg)
		return
	}
	cert, err := sealedsecrets.ParseCert([]byte(res.Cert))
	if err != nil {
		writeSealedError(w, http.StatusBadGateway, "cert_invalid", err.Error())
		return
	}
	if req.CertFingerprint != "" && req.CertFingerprint != cert.Fingerprint {
		writeSealedError(w, http.StatusConflict, "cert_changed", "controller sealing certificate rotated; retry to re-seal")
		return
	}
	if err := sealedsecrets.ValidateCiphertext(req.Ciphertext, cert.Public); err != nil {
		writeSealedError(w, http.StatusBadRequest, "invalid_ciphertext", err.Error())
		return
	}
	sec, found := findLiveSealedSecret(res.Secrets, secretName)
	if !found {
		writeSealedError(w, http.StatusNotFound, "secret_not_found", "SealedSecret not found in namespace "+env.Namespace)
		return
	}
	if sec.Namespace != "" && sec.Namespace != env.Namespace {
		writeSealedError(w, http.StatusForbidden, "namespace_mismatch", "SealedSecret does not belong to environment namespace")
		return
	}
	if isVertoManagedSealedSecret(sec) {
		writeSealedError(w, http.StatusForbidden, "managed_secret", "verto-managed secrets cannot be edited via pull request")
		return
	}
	if sec.LegacyData {
		writeSealedError(w, http.StatusBadRequest, "legacy_data", "this SealedSecret uses the deprecated single-blob spec.data format and cannot be updated per key")
		return
	}
	actor := auth.RequestAuthFromContext(r.Context()).User.Login
	liveScope := sealedsecrets.ScopeFromAnnotations(sec.Annotations)
	if req.Scope != "" && req.Scope != string(liveScope) {
		writeSealedError(w, http.StatusConflict, "scope_changed", "SealedSecret scope changed; refresh and retry")
		return
	}
	live := sealedsecrets.Live{
		Name:      sec.Name,
		Namespace: env.Namespace,
		Scope:     liveScope,
		Keys:      sec.EncryptedData,
	}
	svc := &sealedsecrets.Service{GH: gh}
	applyRes, err := svc.Apply(r.Context(), sealedsecrets.ApplyInput{
		Live:            live,
		Key:             keyName,
		Ciphertext:      req.Ciphertext,
		Repo:            repo,
		Targets:         req.Targets,
		Actor:           actor,
		Environment:     app.Name + "/" + env.Name,
		CertFingerprint: cert.Fingerprint,
	})
	if err != nil {
		var ref *sealedsecrets.Refusal
		if errors.As(err, &ref) {
			status := http.StatusConflict
			if ref.Code == sealedsecrets.CodeBadRequest || ref.Code == sealedsecrets.CodeNoTargets {
				status = http.StatusBadRequest
			}
			writeSealedError(w, status, ref.Code, ref.Message)
			return
		}
		if errors.Is(err, sealedsecrets.ErrWritePermission) {
			writeSealedError(w, http.StatusForbidden, sealedsecrets.CodeAuth, err.Error())
			return
		}
		writeSealedError(w, http.StatusBadGateway, "github_error", err.Error())
		return
	}

	files := make([]string, 0, len(applyRes.Files))
	for _, f := range applyRes.Files {
		files = append(files, f.Path)
	}
	row, err := h.q.CreateSealedSecretChange(r.Context(), store.CreateSealedSecretChangeParams{
		EnvironmentID:    env.ID,
		SecretName:       secretName,
		KeyName:          keyName,
		Operation:        string(applyRes.Operation),
		Repo:             repo,
		BaseBranch:       applyRes.BaseBranch,
		Branch:           applyRes.Branch,
		PrNumber:         int32(applyRes.PR.Number),
		PrUrl:            applyRes.PR.URL,
		Files:            files,
		CiphertextSha256: sealedsecrets.Fingerprint(req.Ciphertext),
		Actor:            actor,
	})
	if err != nil {
		slog.Error("record sealed secret change", "pr_url", applyRes.PR.URL, "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "PR opened ("+applyRes.PR.URL+") but failed to record it")
		return
	}
	audit.AddMeta(r.Context(), "secret", secretName)
	audit.AddMeta(r.Context(), "key", keyName)
	audit.AddMeta(r.Context(), "operation", string(applyRes.Operation))
	audit.AddMeta(r.Context(), "repo", repo)
	audit.AddMeta(r.Context(), "scope", string(live.Scope))
	audit.AddMeta(r.Context(), "pr_url", applyRes.PR.URL)
	audit.AddList(r.Context(), "files", files)

	views := toSealedSecretChangeViews([]store.SealedSecretChange{row}, res.Secrets)
	writeSealedJSON(w, http.StatusCreated, map[string]any{
		"change": views[0],
		"files":  applyRes.Files,
	})
}

// POST .../sealed-secrets/changes/{id}/refresh
func (h *Handler) sealedSecretsChangeRefresh(w http.ResponseWriter, r *http.Request) {
	ws, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid change id")
		return
	}
	ch, err := h.q.GetSealedSecretChange(r.Context(), store.GetSealedSecretChangeParams{
		ID:            id,
		EnvironmentID: env.ID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSealedError(w, http.StatusNotFound, "not_found", "change not found")
			return
		}
		slog.Error("get sealed secret change", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if gh, ok := h.sealedSecretsGH(r.Context()); ok {
		pr, err := gh.GetPullRequest(r.Context(), ch.Repo, int(ch.PrNumber))
		if err == nil {
			state := "open"
			var mergedAt pgtype.Timestamptz
			if pr.Merged {
				state = "merged"
				if !pr.MergedAt.IsZero() {
					mergedAt = pgtype.Timestamptz{Time: pr.MergedAt, Valid: true}
				}
			} else if pr.State == "closed" {
				state = "closed"
			}
			if updated, uerr := h.q.UpdateSealedSecretChangeState(r.Context(), store.UpdateSealedSecretChangeStateParams{
				ID:            ch.ID,
				EnvironmentID: env.ID,
				State:         state,
				MergedAt:      mergedAt,
			}); uerr == nil {
				ch = updated
			}
		}
	}
	var liveSecrets []agentrpc.SealedSecretInfo
	if res, _, err := h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, false); err == nil {
		liveSecrets = res.Secrets
		if s, ok := findLiveSealedSecret(liveSecrets, ch.SecretName); ok {
			if ct, exists := s.EncryptedData[ch.KeyName]; exists && sealedsecrets.Fingerprint(ct) == ch.CiphertextSha256 {
				if !ch.AppliedAt.Valid {
					_ = h.q.MarkSealedSecretChangeApplied(r.Context(), store.MarkSealedSecretChangeAppliedParams{
						ID:            ch.ID,
						EnvironmentID: env.ID,
					})
					if reloaded, err := h.q.GetSealedSecretChange(r.Context(), store.GetSealedSecretChangeParams{
						ID:            ch.ID,
						EnvironmentID: env.ID,
					}); err == nil {
						ch = reloaded
					}
				}
			}
		}
	}
	views := toSealedSecretChangeViews([]store.SealedSecretChange{ch}, liveSecrets)
	writeSealedJSON(w, http.StatusOK, map[string]any{"change": views[0]})
}

// POST .../sealed-secrets/restart
func (h *Handler) sealedSecretsRestart(w http.ResponseWriter, r *http.Request) {
	ws, _, env, err := h.requireEnvironment(r, chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env"))
	if err != nil {
		writeSealedError(w, http.StatusNotFound, "not_found", "environment not found")
		return
	}
	var req struct {
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	secretName := strings.TrimSpace(req.Secret)
	if err := sealedsecrets.ValidateObjectName(secretName); err != nil {
		writeSealedError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if secretName == provision.SecretName {
		writeSealedError(w, http.StatusForbidden, "managed_secret", "verto-managed secrets cannot be restarted here")
		return
	}
	if !h.agentOnline(r.Context(), ws.Cluster) {
		writeSealedError(w, http.StatusBadGateway, "agent_offline", "agent is offline for cluster "+ws.Cluster)
		return
	}
	liveRes, _, err := h.fetchLiveSealedSecrets(r.Context(), ws.Cluster, env.Namespace, false)
	if err != nil {
		writeSealedError(w, http.StatusBadGateway, "agent_error", err.Error())
		return
	}
	sec, found := findLiveSealedSecret(liveRes.Secrets, secretName)
	if !found {
		writeSealedError(w, http.StatusNotFound, "secret_not_found", "SealedSecret not found in namespace "+env.Namespace)
		return
	}
	if isVertoManagedSealedSecret(sec) {
		writeSealedError(w, http.StatusForbidden, "managed_secret", "verto-managed secrets cannot be restarted here")
		return
	}
	row, err := h.cmds.Enqueue(r.Context(), ws.Cluster, agentrpc.KindRestartWorkloads, agentrpc.RestartWorkloadsPayload{
		Namespace: env.Namespace,
		Secret:    secretName,
	})
	if err != nil {
		slog.Error("enqueue restart workloads", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	row, err = h.cmds.Wait(r.Context(), row.ID, sealedSecretsWait)
	if err != nil {
		slog.Error("wait restart workloads", "err", err)
		writeSealedError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if row.Status == agentrpc.StatusPending || row.Status == agentrpc.StatusClaimed {
		writeSealedError(w, http.StatusGatewayTimeout, "agent_timeout", "timed out waiting for the cluster agent to restart workloads")
		return
	}
	if row.Status == agentrpc.StatusError {
		writeSealedError(w, http.StatusBadGateway, "agent_error", row.Error)
		return
	}
	var res agentrpc.RestartWorkloadsResult
	if err := agentrpc.DecodeResult(row, &res); err != nil {
		writeSealedError(w, http.StatusBadGateway, "agent_error", "invalid agent response: "+err.Error())
		return
	}
	audit.AddMeta(r.Context(), "secret", secretName)
	audit.AddList(r.Context(), "restarted", res.Restarted)
	writeSealedJSON(w, http.StatusOK, map[string]any{"restarted": res.Restarted})
}
