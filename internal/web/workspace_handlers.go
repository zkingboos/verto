package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/store"
)

// MountOnboarding registers the create/register routes (forms + confirmation
// steps). Every creation goes through a preview/confirm pair, per the design.
func (h *Handler) MountOnboarding(r chi.Router) {
	// workspace
	r.Get("/workspaces/new", h.newWorkspaceForm)
	r.Post("/workspaces/preview", h.previewWorkspace)
	r.Post("/workspaces", h.createWorkspace)
	// app
	r.Get("/workspaces/{workspace}/apps/new", h.newAppForm)
	r.Post("/workspaces/{workspace}/apps/preview", h.previewApp)
	r.Post("/workspaces/{workspace}/apps", h.createApp)
	// environment
	r.Get("/workspaces/{workspace}/apps/{app}/environments/new", h.newEnvironmentForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/preview", h.previewEnvironment)
	r.Post("/workspaces/{workspace}/apps/{app}/environments", h.createEnvironment)
	// deploy tokens & GitHub Actions OIDC trust policies
	r.Get("/workspaces/{workspace}/apps/{app}/tokens", h.tokensPage)
	r.Get("/workspaces/{workspace}/apps/{app}/tokens/new", h.newTokenForm)
	r.Post("/workspaces/{workspace}/apps/{app}/tokens", h.createToken)
	r.Post("/workspaces/{workspace}/apps/{app}/tokens/{id}/revoke", h.revokeToken)
	r.Post("/workspaces/{workspace}/apps/{app}/oidc", h.createOIDCPolicy)
	r.Post("/workspaces/{workspace}/apps/{app}/oidc/{id}/revoke", h.revokeOIDCPolicy)
	// agent registration
	r.Get("/clusters/new", h.newAgentForm)
	r.Post("/clusters/preview", h.previewAgent)
	r.Post("/clusters", h.createAgent)
	// per-environment access (Cloudflare Access)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/access", h.accessForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/access/preview", h.previewAccess)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/access", h.applyAccess)
	// per-environment variables
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/variables", h.upsertVariable)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/variables/delete", h.deleteVariable)
	// per-environment custom domains
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/new", h.domainForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/preview", h.previewDomain)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains", h.createDomain)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/{id}/delete", h.confirmDeleteDomain)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/{id}/delete", h.deleteDomain)
	// environment removal (confirmation + provisioning/integration teardown)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/delete", h.confirmRemoveEnvironment)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/delete", h.removeEnvironment)
}

func redirect(w http.ResponseWriter, r *http.Request, url string) {
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// ---- workspace ----

func (h *Handler) newWorkspaceForm(w http.ResponseWriter, r *http.Request) {
	clusters, err := h.q.ListRegisteredClusters(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	domains, err := h.q.ListManagedDomains(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	options := make([]string, 0, len(domains))
	for _, d := range domains {
		options = append(options, d.Host)
	}
	h.renderPage(r, w, "NewWorkspaceForm", "New workspace", "workspaces", false, httpx.Props{"clusters": clusters, "domains": options})
}

const maxMultipartBodyBytes = 1 << 20 // 1 MB cap covering 512 KB image/base64 + form fields

func parseWorkspaceForm(w http.ResponseWriter, r *http.Request) (func(), error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBodyBytes)
	ct := r.Header.Get("Content-Type")
	var err error
	if strings.HasPrefix(ct, "multipart/form-data") {
		err = r.ParseMultipartForm(MaxAvatarBytes + 64*1024)
	} else {
		err = r.ParseForm()
	}
	cleanup := func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}
	return cleanup, err
}

func writeFormParseError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		http.Error(w, "request body too large (max 1 MB)", http.StatusRequestEntityTooLarge)
		return
	}
	badRequest(w, "invalid form")
}

func extractWorkspaceAvatar(r *http.Request) (avatarURL string, avatarData []byte, avatarCT string, err error) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		data, ct, ok, uploadErr := readAvatarUpload(r, "avatar_file")
		if uploadErr != nil {
			return "", nil, "", uploadErr
		}
		if ok {
			return "", data, ct, nil
		}
	}
	if b64 := r.FormValue("avatar_b64"); strings.TrimSpace(b64) != "" {
		data, ct, decErr := decodeAvatarBase64(b64)
		if decErr != nil {
			return "", nil, "", decErr
		}
		return "", data, ct, nil
	}
	safeURL, urlErr := ValidateAvatarURL(r.FormValue("avatar_url"))
	if urlErr != nil {
		return "", nil, "", urlErr
	}
	return safeURL, nil, "", nil
}

func (h *Handler) previewWorkspace(w http.ResponseWriter, r *http.Request) {
	cleanup, err := parseWorkspaceForm(w, r)
	defer cleanup()
	if err != nil {
		writeFormParseError(w, err)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	domain := strings.TrimSpace(r.FormValue("base_domain"))
	if name == "" || cluster == "" || domain == "" {
		badRequest(w, "name, cluster and base domain are required")
		return
	}
	if err := h.validateWorkspaceDomain(r.Context(), cluster, domain); err != nil {
		badRequest(w, err.Error())
		return
	}
	avatarURL, avatarData, avatarCT, err := extractWorkspaceAvatar(r)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	avatarB64 := ""
	avatarPreview := avatarURL
	if len(avatarData) > 0 {
		avatarB64 = base64.StdEncoding.EncodeToString(avatarData)
		avatarPreview = "data:" + avatarCT + ";base64," + avatarB64
	}
	h.renderPage(r, w, "ConfirmWorkspace", "Confirm workspace", "workspaces", false, httpx.Props{
		"name":          name,
		"cluster":       cluster,
		"baseDomain":    domain,
		"avatarURL":     avatarURL,
		"avatarB64":     avatarB64,
		"avatarPreview": avatarPreview,
	})
}

// ErrClusterHasNoAgent and ErrDomainNotRegistered are the sentinel causes of
// workspace validation failures; callers can match them with errors.Is while
// the wrapped error keeps the user-facing detail.
var (
	ErrClusterHasNoAgent   = errors.New("has no registered agent; register one under Clusters first")
	ErrDomainNotRegistered = errors.New("is not registered; add it under Domains first")
)

// validateWorkspaceDomain enforces pre-existing values: the cluster must have
// a registered agent and the base domain must be registered in the domains
// registry. Domains are not bound to a cluster: the automatic hostname carries
// the cluster (<app>-<env>-<cluster>.<domain>), so the same domain works on
// any cluster without collisions.
func (h *Handler) validateWorkspaceDomain(ctx context.Context, cluster, domain string) error {
	if _, err := h.q.GetAgentByCluster(ctx, cluster); err != nil {
		return fmt.Errorf("cluster %s %w", cluster, ErrClusterHasNoAgent)
	}
	if _, err := h.q.GetManagedDomainByHost(ctx, domain); err != nil {
		return fmt.Errorf("base domain %s %w", domain, ErrDomainNotRegistered)
	}
	return nil
}

func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	cleanup, err := parseWorkspaceForm(w, r)
	defer cleanup()
	if err != nil {
		writeFormParseError(w, err)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	domain := strings.TrimSpace(r.FormValue("base_domain"))
	if name == "" || cluster == "" || domain == "" {
		badRequest(w, "name, cluster and base domain are required")
		return
	}
	if err := h.validateWorkspaceDomain(r.Context(), cluster, domain); err != nil {
		badRequest(w, err.Error())
		return
	}
	avatarURL, avatarData, avatarCT, err := extractWorkspaceAvatar(r)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	_, err = h.q.CreateWorkspace(r.Context(), store.CreateWorkspaceParams{
		Name:              name,
		Cluster:           cluster,
		BaseDomain:        domain,
		AvatarUrl:         avatarURL,
		AvatarData:        avatarData,
		AvatarContentType: avatarCT,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "workspace "+name+" already exists")
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+name)
}

// ---- helpers ----

// requireApp resolves workspace+app by name, returning the app row.
func (h *Handler) requireApp(r *http.Request, wsName, appName string) (store.App, error) {
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		return store.App{}, err
	}
	return h.q.GetAppByWorkspaceIDAndName(r.Context(), store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: appName,
	})
}

// isUniqueViolation reports a Postgres unique-constraint violation (23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func badRequest(w http.ResponseWriter, msg string) {
	http.Error(w, msg, http.StatusBadRequest)
}
