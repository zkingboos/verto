package web

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/metrics"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// ServiceProviderView is the credential-safe representation of a service
// provider sent to the Inertia UI and JSON API. Raw passwords, tokens, and
// secret keys are NEVER included.
type ServiceProviderView struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	Kind             string                     `json:"kind"`
	KindLabel        string                     `json:"kind_label"`
	Scope            string                     `json:"scope"`
	ClusterName      string                     `json:"cluster_name"`
	TargetMode       string                     `json:"target_mode"`
	TargetClusters   []string                   `json:"target_clusters"`
	TargetingSummary string                     `json:"targeting_summary"`
	Endpoint         string                     `json:"endpoint"`
	SecretRef        string                     `json:"secret_ref"`
	Credentials      services.MaskedCredentials `json:"credentials"`
	Config           services.Config            `json:"config"`
	Enabled          bool                       `json:"enabled"`
	Updated          string                     `json:"updated"`
}

// ClusterServiceView summarizes one service provider that applies to a cluster
// (shown inside each cluster card on /clusters and on /workspaces/<ws>/shared).
type ClusterServiceView struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	KindLabel        string `json:"kind_label"`
	Scope            string `json:"scope"`
	Endpoint         string `json:"endpoint"`
	SecretRef        string `json:"secret_ref"`
	TargetingSummary string `json:"targeting_summary"`
	Overridden       bool   `json:"overridden"`
}

func toServiceProviderView(row store.ServiceProvider) ServiceProviderView {
	dom := services.FromStore(row)
	targets := dom.TargetClusters
	if targets == nil {
		targets = []string{}
	}
	return ServiceProviderView{
		ID:               deploy.UUIDString(row.ID),
		Name:             row.Name,
		Kind:             row.Kind,
		KindLabel:        services.KindLabel(row.Kind),
		Scope:            row.Scope,
		ClusterName:      row.ClusterName,
		TargetMode:       row.TargetMode,
		TargetClusters:   targets,
		TargetingSummary: services.TargetingSummary(dom),
		Endpoint:         services.MaskEndpoint(row.Endpoint),
		SecretRef:        row.SecretRef,
		Credentials:      services.MaskCredentials(dom.Credentials),
		Config:           dom.Config,
		Enabled:          row.Enabled,
		Updated:          timeAgo(row.UpdatedAt),
	}
}

func (h *Handler) clusterServicesFor(ctx context.Context, all []store.ServiceProvider, cluster string) []ClusterServiceView {
	effective := services.ResolveAllForCluster(all, cluster)
	out := make([]ClusterServiceView, 0, len(effective))
	for _, eff := range effective {
		dom := services.FromStore(eff.Row)
		out = append(out, ClusterServiceView{
			ID:               deploy.UUIDString(eff.Row.ID),
			Name:             eff.Row.Name,
			Kind:             eff.Row.Kind,
			KindLabel:        services.KindLabel(eff.Row.Kind),
			Scope:            eff.Row.Scope,
			Endpoint:         services.MaskEndpoint(eff.Row.Endpoint),
			SecretRef:        eff.Row.SecretRef,
			TargetingSummary: services.TargetingSummary(dom),
			Overridden:       eff.Overridden,
		})
	}
	return out
}

// metricClientForCluster resolves the active Prometheus/VictoriaMetrics client
// for cluster: in-cluster provider > matching external provider > legacy
// central_settings / VERTO_VM_URL.
func (h *Handler) metricClientForCluster(ctx context.Context, cluster string) *metrics.Client {
	if cluster != "" {
		if rows, err := h.q.ListEnabledServiceProvidersByKind(ctx, services.KindMonitoringMetrics); err == nil {
			if row, ok := services.ResolveForCluster(rows, cluster, services.KindMonitoringMetrics); ok && row.Endpoint != "" {
				dom := services.FromStore(row)
				return metrics.NewWithAuth(row.Endpoint, authHeaderFromCreds(dom.Credentials))
			}
		}
	}
	return h.metricClient(ctx)
}

// logsClientForCluster resolves the active Loki/VictoriaLogs client for
// cluster: in-cluster provider > matching external provider.
func (h *Handler) logsClientForCluster(ctx context.Context, cluster string) *metrics.LogsClient {
	if cluster != "" {
		if rows, err := h.q.ListEnabledServiceProvidersByKind(ctx, services.KindMonitoringLogs); err == nil {
			if row, ok := services.ResolveForCluster(rows, cluster, services.KindMonitoringLogs); ok && row.Endpoint != "" {
				dom := services.FromStore(row)
				return metrics.NewLogsClient(row.Endpoint, authHeaderFromCreds(dom.Credentials))
			}
		}
	}
	return metrics.NewLogsClient("", "")
}

func authHeaderFromCreds(c services.Credentials) string {
	if c.AuthHeader != "" {
		return c.AuthHeader
	}
	if c.Token != "" {
		return "Bearer " + c.Token
	}
	return ""
}

// GET /settings/services — 2-layer Managed / Shared Services catalog & CRUD UI.
func (h *Handler) servicesPage(w http.ResponseWriter, r *http.Request) {
	rows, err := h.q.ListServiceProviders(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	clusters, err := h.q.ListRegisteredClusters(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if clusters == nil {
		clusters = []string{}
	}
	views := make([]ServiceProviderView, 0, len(rows))
	for _, row := range rows {
		if canManageProvider(r, row.Scope) {
			views = append(views, toServiceProviderView(row))
		}
	}
	initialScope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if initialScope != services.ScopeInCluster && initialScope != services.ScopeExternal {
		initialScope = ""
	}
	initialCluster := strings.TrimSpace(r.URL.Query().Get("cluster"))
	initialAdd := r.URL.Query().Get("add") == "1" || initialScope != "" || initialCluster != ""
	h.renderPage(r, w, "ServicesPage", "Services & providers", "services", false, httpx.Props{
		"providers":      views,
		"clusters":       clusters,
		"saved":          r.URL.Query().Get("saved") == "1",
		"synced":         r.URL.Query().Get("synced"),
		"initialScope":   initialScope,
		"initialCluster": initialCluster,
		"initialAdd":     initialAdd,
	})
}

// GET /api/services/providers — JSON list of service providers with all
// credentials strictly masked.
func (h *Handler) listServiceProvidersAPI(w http.ResponseWriter, r *http.Request) {
	rows, err := h.q.ListServiceProviders(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]ServiceProviderView, 0, len(rows))
	for _, row := range rows {
		if canManageProvider(r, row.Scope) {
			views = append(views, toServiceProviderView(row))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"providers": views})
}

// canManageProvider limits cluster:services_manage to in-cluster providers;
// settings:services_manage covers every provider.
func canManageProvider(r *http.Request, scope string) bool {
	return can(r, rbac.SettingsServicesManage) ||
		scope == services.ScopeInCluster && can(r, rbac.ClusterServicesManage)
}

func parseServiceProviderForm(r *http.Request, existing *services.Provider) (services.Provider, error) {
	if err := r.ParseForm(); err != nil {
		return services.Provider{}, err
	}
	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if r.Form.Has("enabled") {
		enabled = r.FormValue("enabled") != "false"
	}
	p := services.Provider{
		Name:        strings.TrimSpace(r.FormValue("name")),
		Kind:        strings.TrimSpace(r.FormValue("kind")),
		Scope:       strings.TrimSpace(r.FormValue("scope")),
		ClusterName: strings.TrimSpace(r.FormValue("cluster_name")),
		TargetMode:  strings.TrimSpace(r.FormValue("target_mode")),
		Endpoint:    strings.TrimSpace(r.FormValue("endpoint")),
		SecretRef:   strings.TrimSpace(r.FormValue("secret_ref")),
		Enabled:     enabled,
	}

	// Collect target_clusters from repeated checkbox/select inputs and/or
	// comma-separated input.
	var targets []string
	for _, v := range r.Form["target_clusters"] {
		for _, part := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				targets = append(targets, trimmed)
			}
		}
	}
	p.TargetClusters = targets

	p.Config = services.Config{
		ProviderFlavor: strings.TrimSpace(r.FormValue("provider_flavor")),
		Region:         strings.TrimSpace(r.FormValue("region")),
		S3Endpoint:     strings.TrimSpace(r.FormValue("s3_endpoint")),
		PublicHost:     strings.TrimSpace(r.FormValue("public_host")),
		PublicPort:     strings.TrimSpace(r.FormValue("public_port")),
		Org:            strings.TrimSpace(r.FormValue("org")),
		Team:           strings.TrimSpace(r.FormValue("team")),
		SecretName:     strings.TrimSpace(r.FormValue("secret_name")),
		Namespace:      strings.TrimSpace(r.FormValue("namespace")),
		RedisIsolation: strings.TrimSpace(r.FormValue("redis_isolation")),
	}

	if p.Scope == services.ScopeExternal {
		var creds services.Credentials
		if existing != nil && existing.Scope == services.ScopeExternal {
			creds = existing.Credentials
		}
		if v := strings.TrimSpace(r.FormValue("admin_dsn")); v != "" {
			creds.AdminDSN = v
		}
		if v := strings.TrimSpace(r.FormValue("admin_url")); v != "" {
			creds.AdminURL = v
		}
		if v := strings.TrimSpace(r.FormValue("admin_token")); v != "" {
			creds.AdminToken = v
		}
		if v := strings.TrimSpace(r.FormValue("username")); v != "" {
			creds.Username = v
		}
		if v := strings.TrimSpace(r.FormValue("password")); v != "" {
			creds.Password = v
		}
		if v := strings.TrimSpace(r.FormValue("token")); v != "" {
			creds.Token = v
		}
		if v := strings.TrimSpace(r.FormValue("access_key_id")); v != "" {
			creds.AccessKeyID = v
		}
		if v := strings.TrimSpace(r.FormValue("secret_access_key")); v != "" {
			creds.SecretAccessKey = v
		}
		if v := strings.TrimSpace(r.FormValue("auth_header")); v != "" {
			creds.AuthHeader = v
		}
		p.Credentials = creds
	}

	if err := services.Validate(&p); err != nil {
		return services.Provider{}, err
	}
	return p, nil
}

// POST /settings/services — create a new service provider.
func (h *Handler) createServiceProvider(w http.ResponseWriter, r *http.Request) {
	p, err := parseServiceProviderForm(r, nil)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if !canManageProvider(r, p.Scope) {
		h.forbidden(w, r, rbac.SettingsServicesManage)
		return
	}
	credsJSON, err := json.Marshal(p.Credentials)
	if err != nil {
		serverError(w, err)
		return
	}
	if p.Scope == services.ScopeInCluster {
		credsJSON = []byte(`{}`)
	}
	cfgJSON, err := json.Marshal(p.Config)
	if err != nil {
		serverError(w, err)
		return
	}
	_, err = h.q.CreateServiceProvider(r.Context(), store.CreateServiceProviderParams{
		Name:           p.Name,
		Kind:           p.Kind,
		Scope:          p.Scope,
		ClusterName:    p.ClusterName,
		TargetMode:     p.TargetMode,
		TargetClusters: p.TargetClusters,
		Endpoint:       p.Endpoint,
		SecretRef:      p.SecretRef,
		Column9:        credsJSON,
		Column10:       cfgJSON,
		Enabled:        p.Enabled,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "service provider "+p.Name+" already exists")
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/services?saved=1")
}

// POST /settings/services/{id} — update an existing service provider.
func (h *Handler) updateServiceProvider(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid provider id")
		return
	}
	cur, err := h.q.GetServiceProvider(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	curDom := services.FromStore(cur)
	p, err := parseServiceProviderForm(r, &curDom)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if !canManageProvider(r, cur.Scope) || !canManageProvider(r, p.Scope) {
		h.forbidden(w, r, rbac.SettingsServicesManage)
		return
	}
	credsJSON, err := json.Marshal(p.Credentials)
	if err != nil {
		serverError(w, err)
		return
	}
	if p.Scope == services.ScopeInCluster {
		credsJSON = []byte(`{}`)
	}
	cfgJSON, err := json.Marshal(p.Config)
	if err != nil {
		serverError(w, err)
		return
	}
	_, err = h.q.UpdateServiceProvider(r.Context(), store.UpdateServiceProviderParams{
		ID:             id,
		Name:           p.Name,
		Kind:           p.Kind,
		Scope:          p.Scope,
		ClusterName:    p.ClusterName,
		TargetMode:     p.TargetMode,
		TargetClusters: p.TargetClusters,
		Endpoint:       p.Endpoint,
		SecretRef:      p.SecretRef,
		Column10:       credsJSON,
		Column11:       cfgJSON,
		Enabled:        p.Enabled,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "service provider "+p.Name+" already exists")
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/services?saved=1")
}

// POST /settings/services/{id}/toggle — enable or disable a service provider.
func (h *Handler) toggleServiceProvider(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid provider id")
		return
	}
	cur, err := h.q.GetServiceProvider(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !canManageProvider(r, cur.Scope) {
		h.forbidden(w, r, rbac.SettingsServicesManage)
		return
	}
	if _, err := h.q.SetServiceProviderEnabled(r.Context(), store.SetServiceProviderEnabledParams{
		ID: id, Enabled: !cur.Enabled,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/services")
}

// POST /settings/services/{id}/delete — remove a service provider.
func (h *Handler) deleteServiceProvider(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid provider id")
		return
	}
	cur, err := h.q.GetServiceProvider(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !canManageProvider(r, cur.Scope) {
		h.forbidden(w, r, rbac.SettingsServicesManage)
		return
	}
	if err := h.q.DeleteServiceProvider(r.Context(), id); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/services")
}

// POST /settings/services/{id}/sync — enqueue sync_registry_secret commands on
// every registered cluster matching a container registry provider.
func (h *Handler) syncRegistryProvider(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid provider id")
		return
	}
	row, err := h.q.GetServiceProvider(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !canManageProvider(r, row.Scope) {
		h.forbidden(w, r, rbac.SettingsServicesManage)
		return
	}
	if row.Kind != services.KindRegistry {
		badRequest(w, "sync is only supported for container registry providers")
		return
	}
	if !row.Enabled {
		badRequest(w, "cannot sync a disabled registry provider")
		return
	}
	_ = r.ParseForm()
	dom := services.FromStore(row)
	ns := strings.TrimSpace(r.FormValue("namespace"))
	if ns == "" {
		ns = dom.Config.Namespace
	}
	if ns == "" {
		ns = "default"
	}
	if err := services.ValidateK8sName(ns); err != nil {
		badRequest(w, "invalid namespace: "+err.Error())
		return
	}
	secName := services.RegistrySecretName(row.Name, dom.Config.SecretName)

	clusters, err := h.q.ListRegisteredClusters(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	password := dom.Credentials.Password
	if password == "" {
		password = dom.Credentials.Token
	}

	var synced []string
	for _, cluster := range clusters {
		if !dom.MatchesCluster(cluster) {
			continue
		}
		payload := agentrpc.SyncRegistrySecretPayload{
			Namespace:   ns,
			SecretName:  secName,
			RegistryURL: row.Endpoint,
		}
		if row.Scope == services.ScopeInCluster {
			payload.SecretRef = row.SecretRef
		} else {
			payload.Username = dom.Credentials.Username
			payload.Password = password
		}
		if _, err := h.cmds.Enqueue(r.Context(), cluster, agentrpc.KindSyncRegistrySecret, payload); err != nil {
			log.Printf("sync registry %s on cluster %s: %v", row.Name, cluster, err)
			continue
		}
		synced = append(synced, cluster)
	}
	redirect(w, r, "/settings/services?synced="+strings.Join(synced, ","))
}
