// Package api exposes the central's HTTP surface: deploy POST, agent poll and events.
package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/metrics"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
	"github.com/zkingboos/verto/internal/web"
)

type Server struct {
	cfg          config.Config
	svc          *deploy.Service
	q            *store.Queries
	recipes      deploy.RecipeSource
	prov         *provision.Manager
	integrations *integrations.Service
	settings     integrations.SettingFunc
	metrics      *metrics.Client
	auth         *auth.Service
	oidc         *oidc.Verifier
	cmds         *agentrpc.Service
}

func NewServer(cfg config.Config, svc *deploy.Service, q *store.Queries, recipes deploy.RecipeSource) *Server {
	prov := provision.NewManager(q, provision.Config{
		PGAdminDSN:       cfg.PGAdminDSN,
		RedisAdminURL:    cfg.RedisAdminURL,
		GarageAdminURL:   cfg.GarageAdminURL,
		GarageAdminToken: cfg.GarageAdminToken,
		S3Endpoint:       cfg.S3Endpoint,
		S3Region:         cfg.S3Region,
		PGPublicHost:     cfg.PGPublicHost,
		PGPublicPort:     cfg.PGPublicPort,
		RedisPublicHost:  cfg.RedisPublicHost,
		RedisPublicPort:  cfg.RedisPublicPort,
		BackupDir:        cfg.BackupDir,
	})
	// Interactive integration settings (central_settings) take precedence over
	// the bootstrap environment variables.
	bootstrap := integrations.Config{
		CloudflareAccountID: cfg.CloudflareAccountID,
		CloudflareAPIToken:  cfg.CloudflareAPIToken,
		CloudflareBaseURL:   cfg.CloudflareAPIURL,
		CloudflareIDPGitHub: cfg.CloudflareIDPGitHub,
		CloudflareIDPGoogle: cfg.CloudflareIDPGoogle,
		GlitchTipBaseURL:    cfg.GlitchTipURL,
		GlitchTipToken:      cfg.GlitchTipToken,
		GlitchTipOrg:        cfg.GlitchTipOrg,
		GlitchTipTeam:       cfg.GlitchTipTeam,
		VictoriaMetricsURL:  cfg.VictoriaMetricsURL,
	}
	settings := integrations.DBSettings(q, bootstrap)
	integs := integrations.NewService(q, bootstrap, settings)
	authSvc := auth.NewService(auth.Config{
		ClientID:     cfg.GitHubOAuthClientID,
		ClientSecret: cfg.GitHubOAuthClientSecret,
		OAuthURL:     cfg.GitHubOAuthURL,
		APIURL:       cfg.GitHubAPIURL,
		RedirectURL:  cfg.GitHubOAuthRedirectURL,
		Secret:       cfg.AuthSecret,
		AllowedOrgs:  splitCommaList(cfg.GitHubAllowedOrgs),
	})
	oidcVerifier := oidc.NewVerifier(oidc.Config{
		Issuer:   cfg.OIDCIssuer,
		JWKSURL:  cfg.OIDCJWKSURL,
		Audience: cfg.EffectiveOIDCAudience(),
	})
	cmds := agentrpc.New(q)
	prov.WithAgentRPC(cmds)
	return &Server{
		cfg: cfg, svc: svc, q: q, recipes: recipes, prov: prov,
		integrations: integs, settings: settings, metrics: metrics.New(cfg.VictoriaMetricsURL),
		auth: authSvc, oidc: oidcVerifier, cmds: cmds,
	}
}

func splitCommaList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", s.healthz)
	r.Post("/api/deploy", s.postDeploy)
	r.Get("/api/deploy/{id}", s.getDeploy)
	r.Post("/api/agent/poll", s.agentPoll)
	r.Post("/api/agent/events", s.agentEvents)
	r.Post("/api/agent/commands/claim", s.agentCommandClaim)
	r.Post("/api/agent/commands/{id}/result", s.agentCommandResult)
	// GitHub OAuth login for the UI.
	r.Get("/login", s.loginPage)
	r.Get("/auth/github", s.authGitHub)
	r.Get("/oauth/callback", s.oauthCallback)
	r.Post("/logout", s.logout)
	// Browser UI (behind the session middleware when auth is configured).
	wh := web.NewHandler(s.q, s.prov, s.integrations, s.metrics, s.recipes, s.auth, s.settings)
	ui := chi.NewRouter()
	ui.Use(s.uiAuth)
	ui.Use(web.InertiaMiddleware)
	wh.Mount(ui)
	wh.MountOnboarding(ui)
	r.Mount("/", ui)
	return r
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type deployRequest struct {
	App    string `json:"app"`
	Env    string `json:"env"`
	Sha    string `json:"sha"`
	Image  string `json:"image"`
	RunURL string `json:"run_url"`
	Actor  string `json:"actor"`
}

// POST /api/deploy — the CI job makes this POST after building+pushing the image.
func (s *Server) postDeploy(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	if token == "" {
		writeErr(w, http.StatusUnauthorized, "missing Authorization: Bearer <token>")
		return
	}
	var req deployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	var (
		res deploy.CreateResult
		err error
	)
	if oidc.LooksLikeJWT(token) {
		claims, verr := s.oidc.Verify(r.Context(), token)
		if verr != nil {
			log.Printf("oidc verification failed: %v", verr)
			writeErr(w, http.StatusUnauthorized, "invalid oidc token: "+verr.Error())
			return
		}
		res, err = s.svc.CreateFromOIDC(r.Context(), deploy.CreateOIDCInput{
			Claims:  claims,
			AppName: req.App,
			EnvName: req.Env,
			Sha:     req.Sha,
			Image:   req.Image,
			RunURL:  req.RunURL,
			Actor:   req.Actor,
		})
		if err == nil {
			log.Printf("oidc deploy accepted: deploy_id=%s app=%s env=%s repo=%s ref=%s actor=%s gh_env=%s",
				res.DeployID, res.AppName, res.EnvName, claims.Repository, claims.Ref, claims.Actor, claims.Environment)
		}
	} else {
		if req.Env == "" || req.Sha == "" {
			writeErr(w, http.StatusBadRequest, "env and sha are required")
			return
		}
		res, err = s.svc.Create(r.Context(), deploy.CreateInput{
			TokenPlain: token,
			EnvName:    req.Env,
			Sha:        req.Sha,
			Image:      req.Image,
			RunURL:     req.RunURL,
			Actor:      req.Actor,
		})
	}
	switch {
	case err == nil:
	case errors.Is(err, deploy.ErrInvalidToken):
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	case errors.Is(err, deploy.ErrOIDCUnauthorized), errors.Is(err, deploy.ErrTokenScope):
		writeErr(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, deploy.ErrUnknownEnv),
		errors.Is(err, deploy.ErrCannotResolveEnv),
		errors.Is(err, deploy.ErrMissingSHA),
		errors.Is(err, deploy.ErrInvalidInput),
		errors.Is(err, deploy.ErrAmbiguousApp):
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	default:
		log.Printf("error creating deploy: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"deploy_id":       res.DeployID,
		"app":             res.AppName,
		"env":             res.EnvName,
		"state":           res.State,
		"environment_url": deploy.EnvironmentURL(res.BaseDomain, res.AppName, res.EnvName, res.Cluster),
	})
}

// GET /api/deploy/{id} — state + timeline of a deploy (feeds the UI and the demo).
func (s *Server) getDeploy(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	dep, err := s.q.GetDeployDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "deploy not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	events, err := s.q.ListDeployEvents(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	type eventView struct {
		Stage     string `json:"stage"`
		Detail    string `json:"detail"`
		CreatedAt string `json:"created_at"`
	}
	eventViews := make([]eventView, 0, len(events))
	for _, e := range events {
		detail := ""
		if e.Detail != nil {
			detail = *e.Detail
		}
		eventViews = append(eventViews, eventView{
			Stage:     e.Stage,
			Detail:    detail,
			CreatedAt: e.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deploy_id":       deploy.UUIDString(dep.ID),
		"sha":             dep.Sha,
		"image":           dep.Image,
		"state":           dep.State,
		"environment_url": deploy.EnvironmentURL(dep.BaseDomain, dep.AppName, dep.EnvName, dep.Cluster),
		"events":          eventViews,
	})
}

type pollRequest struct {
	Cluster string `json:"cluster"`
}

// POST /api/agent/poll — long-poll: holds the request until a job exists or PollHold expires.
func (s *Server) agentPoll(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.authenticateAgent(w, r)
	if !ok {
		return
	}
	var req pollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.Cluster != agent.Cluster {
		writeErr(w, http.StatusForbidden, "cluster does not match the agent token")
		return
	}
	// record the check-in so the clusters page shows the agent as connected.
	if err := s.q.TouchAgent(r.Context(), agent.Cluster); err != nil {
		log.Printf("touch agent error: %v", err)
	}

	deadline := time.Now().Add(s.cfg.PollHold)
	for {
		row, err := s.svc.Claim(r.Context(), agent.Cluster)
		switch {
		case err == nil:
			s.respondJob(w, r, row)
			return
		case errors.Is(err, deploy.ErrNoJob):
			// no job: hold until the deadline and return 204.
		default:
			log.Printf("claim error: %v", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		if time.Now().After(deadline) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Server) respondJob(w http.ResponseWriter, r *http.Request, row store.ClaimNextDeployForClusterRow) {
	recipe, err := s.recipes.Load(r.Context(), row.Repo, row.RecipePath, row.Sha)
	if err != nil {
		log.Printf("error loading recipe for job %s: %v", deploy.UUIDString(row.ID), err)
		writeErr(w, http.StatusInternalServerError, "failed to load recipe")
		return
	}

	// Managed provisioning + integrations: inject the environment's credentials
	// (managed resources and the GlitchTip/Sentry DSN) as a native Secret and
	// resolve %VERTO_*% placeholders in the recipe manifests.
	manifests := recipe.Manifests
	resources, err := s.q.ListManagedResourcesForEnvironment(r.Context(), row.EnvironmentID)
	if err != nil {
		log.Printf("error listing managed resources for job %s: %v", deploy.UUIDString(row.ID), err)
	}
	values := s.prov.ValuesFor(resources)
	ints, err := s.integrations.Integrations(r.Context(), row.EnvironmentID)
	if err != nil {
		log.Printf("error listing integrations for job %s: %v", deploy.UUIDString(row.ID), err)
	}
	for _, in := range ints {
		if in.Kind == "glitchtip" {
			values.SentryDSN = in.Value
		}
	}
	vars, err := s.q.ListEnvironmentVariablesForEnvironment(r.Context(), row.EnvironmentID)
	if err != nil {
		log.Printf("error listing variables for job %s: %v", deploy.UUIDString(row.ID), err)
	}
	if len(vars) > 0 {
		values.Variables = make(map[string]string, len(vars))
		for _, v := range vars {
			values.Variables[v.Key] = provision.ResolvePlaceholders(v.Value, values)
		}
	}
	if !values.IsEmpty() {
		if secret, err := provision.SecretManifest(row.Namespace, values); err != nil {
			log.Printf("error building secret for job %s: %v", deploy.UUIDString(row.ID), err)
		} else if secret != "" {
			manifests = append([]deploy.Manifest{{Name: "verto-managed-secret.yaml", Content: secret}}, manifests...)
		}
		for i := range manifests {
			manifests[i].Content = provision.ResolvePlaceholders(manifests[i].Content, values)
		}
	}

	// Container registry pull secrets: resolve matching registry providers for
	// the target cluster, inject kubernetes.io/dockerconfigjson Secrets for
	// external registries, and wire imagePullSecrets onto Deployments.
	if providers, err := s.q.ListEnabledServiceProvidersByKind(r.Context(), services.KindRegistry); err != nil {
		log.Printf("error listing registry providers for job %s: %v", deploy.UUIDString(row.ID), err)
	} else {
		matching := services.ResolveRegistriesForCluster(providers, row.Cluster)
		var pullSecretNames []string
		var regManifests []deploy.Manifest
		for _, reg := range matching {
			dom := services.FromStore(reg)
			secName := services.RegistrySecretName(reg.Name, dom.Config.SecretName)
			pullSecretNames = append(pullSecretNames, secName)
			if reg.Scope == services.ScopeExternal {
				password := dom.Credentials.Password
				if password == "" {
					password = dom.Credentials.Token
				}
				if reg.Endpoint != "" && (dom.Credentials.Username != "" || password != "") {
					secYAML, err := services.RegistryPullSecretManifest(row.Namespace, secName, reg.Endpoint, dom.Credentials.Username, password)
					if err != nil {
						log.Printf("error building registry secret %s for job %s: %v", secName, deploy.UUIDString(row.ID), err)
					} else {
						regManifests = append(regManifests, deploy.Manifest{
							Name:    secName + ".yaml",
							Content: secYAML,
						})
					}
				}
			}
		}
		if len(pullSecretNames) > 0 {
			manifests = deploy.InjectImagePullSecrets(manifests, pullSecretNames)
		}
		if len(regManifests) > 0 {
			manifests = append(regManifests, manifests...)
		}
	}

	// Next.js-style runtime client variables: NEXT_PUBLIC_* leaves the build
	// pipeline and is served from a generated env.js ConfigMap, so variable
	// changes and rollbacks no longer require a rebuild.
	if runtimeEnv, err := provision.RuntimeEnvManifest(row.Namespace, values.Variables); err != nil {
		log.Printf("error building runtime env for job %s: %v", deploy.UUIDString(row.ID), err)
	} else if runtimeEnv != "" {
		manifests = append(manifests, deploy.Manifest{Name: "verto-runtime-env.yaml", Content: runtimeEnv})
	}

	// Ingress: route the automatic environment hostname plus any custom
	// domains to the recipe's Service. Skipped when the recipe has no Service.
	if svcName, svcPort, ok := deploy.ServiceTarget(manifests); ok {
		domains, err := s.q.ListEnvironmentDomainsForEnvironment(r.Context(), row.EnvironmentID)
		if err != nil {
			log.Printf("error listing domains for job %s: %v", deploy.UUIDString(row.ID), err)
		}
		hostEntries := []deploy.IngressHost{{
			Host:  deploy.EnvHostname(row.BaseDomain, row.AppName, row.EnvName, row.Cluster),
			Paths: []string{"/"},
		}}
		for _, d := range domains {
			hostEntries = append(hostEntries, deploy.IngressHost{Host: d.Host, Paths: []string{d.Path}})
		}
		if ingress, err := deploy.BuildIngress(row.Namespace, row.AppName, row.EnvName, svcName, svcPort, hostEntries); err != nil {
			log.Printf("error building ingress for job %s: %v", deploy.UUIDString(row.ID), err)
		} else if ingress != "" {
			manifests = append(manifests, deploy.Manifest{Name: "verto-ingress.yaml", Content: ingress})
		}
	}

	// image: the POST can omit it — fall back to the app's registered image
	// (the recipe/project registration); when both are empty the manifests'
	// own image is applied as-is.
	image := row.Image
	if image == "" {
		image = row.AppImage
	}

	job := deploy.Job{
		DeployID:  deploy.UUIDString(row.ID),
		App:       row.AppName,
		Env:       row.EnvName,
		Namespace: row.Namespace,
		Mode:      row.Mode,
		Sha:       row.Sha,
		Image:     image,
		Cluster:   row.Cluster,
		Manifests: manifests,
	}
	writeJSON(w, http.StatusOK, job)
}

type eventRequest struct {
	DeployID string `json:"deploy_id"`
	Stage    string `json:"stage"`
	Detail   string `json:"detail"`
}

// POST /api/agent/events — the agent reports stages; terminal states update the deploy.
func (s *Server) agentEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateAgent(w, r); !ok {
		return
	}
	var req eventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	deployID, err := deploy.ParseUUID(req.DeployID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid deploy_id")
		return
	}
	if err := s.svc.AddEvent(r.Context(), deployID, req.Stage, req.Detail); err != nil {
		log.Printf("error recording event: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	switch req.Stage {
	case deploy.StateRunning:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateRunning)
	case deploy.StateDone:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateDone)
	case deploy.StateFailed:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateFailed)
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"stage": req.Stage})
}

func (s *Server) authenticateAgent(w http.ResponseWriter, r *http.Request) (store.GetAgentByTokenHashRow, bool) {
	token := bearer(r)
	if token == "" {
		writeErr(w, http.StatusUnauthorized, "missing Authorization: Bearer <agent-token>")
		return store.GetAgentByTokenHashRow{}, false
	}
	agent, err := s.q.GetAgentByTokenHash(r.Context(), deploy.HashToken(token))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid agent token")
		return store.GetAgentByTokenHashRow{}, false
	}
	return agent, true
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
