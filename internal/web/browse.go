package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/browser"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

const browseQueryTimeout = 20 * time.Second

// sharedServices lists every managed resource across the workspace's apps and
// environments (the shared services catalog) with links to the environment
// page and the built-in browsers.
func (h *Handler) sharedServices(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	rows, err := h.q.ListManagedResourcesForWorkspace(r.Context(), wsName)
	if err != nil {
		serverError(w, err)
		return
	}
	providers, err := h.q.ListEnabledServiceProviders(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	view := SharedServicesView{
		Workspace:       wsName,
		Cluster:         ws.Cluster,
		ClusterServices: h.clusterServicesFor(r.Context(), providers, ws.Cluster),
	}
	_, readable, err := h.appsWith(r.Context(), ws, rbac.ProjectRead)
	if err != nil {
		serverError(w, err)
		return
	}
	_, browsable, err := h.appsWith(r.Context(), ws, rbac.ProjectDataBrowse)
	if err != nil {
		serverError(w, err)
		return
	}
	for _, row := range rows {
		if !readable[row.AppName] {
			continue
		}
		browse := ""
		if browsable[row.AppName] {
			browse = browseURL(wsName, row.AppName, row.EnvName, row.Kind)
		}
		envURL := "/workspaces/" + wsName + "/apps/" + row.AppName + "/environments/" + row.EnvName
		view.Services = append(view.Services, SharedServiceView{
			App:           row.AppName,
			Env:           row.EnvName,
			Kind:          row.Kind,
			Name:          row.Name,
			Ref:           row.Ref,
			ProviderScope: row.ProviderScope,
			ProviderName:  row.ProviderName,
			EnvURL:        envURL,
			BrowseURL:     browse,
		})
	}
	h.renderPage(r, w, "SharedServicesPage", "Shared services · "+view.Workspace, "workspaces", false, httpx.Props{"view": view})
}

// environmentResource returns the managed resource of the given kind for the
// environment, or an error when it is not provisioned.
func (h *Handler) environmentResource(r *http.Request, wsName, appName, envName, kind string) (store.Workspace, store.App, store.Environment, store.ManagedResource, error) {
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		return ws, app, env, store.ManagedResource{}, err
	}
	resources, err := h.q.ListManagedResourcesForEnvironment(r.Context(), env.ID)
	if err != nil {
		return ws, app, env, store.ManagedResource{}, err
	}
	for _, res := range resources {
		if res.Kind == kind {
			return ws, app, env, res, nil
		}
	}
	return ws, app, env, store.ManagedResource{}, pgx.ErrNoRows
}

func (h *Handler) browsePostgres(w http.ResponseWriter, r *http.Request) {
	wsName, appName, envName := chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env")
	_, _, _, res, err := h.environmentResource(r, wsName, appName, envName, "postgres")
	if err != nil {
		notFound(w, r, err)
		return
	}
	if h.prov == nil {
		notFound(w, r, fmt.Errorf("provisioner unavailable"))
		return
	}
	browseBase := browseURL(wsName, appName, envName, "postgres")
	view := SQLBrowseView{
		Workspace: wsName, App: appName, Env: envName,
		Resource: res.Name, BrowseBase: browseBase,
	}
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			badRequest(w, "invalid form")
			return
		}
		query := r.FormValue("query")
		view.Query = query
		view.Executed = true
		if strings.TrimSpace(query) == "" {
			view.Error = "SQL statement is required"
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), browseQueryTimeout)
			defer cancel()
			dsn := h.prov.DatabaseURL(res.Name, res.Secret)
			result, err := browser.PostgresQuery(ctx, dsn, query)
			if err != nil {
				view.Error = err.Error()
			} else {
				view.Columns = result.Columns
				view.Rows = result.Rows
				view.CommandTag = result.CommandTag
				view.Truncated = result.Truncated
			}
		}
	}
	h.renderPage(r, w, "SQLBrowsePage", "PostgreSQL · "+view.Resource, "workspaces", false, httpx.Props{"v": view})
}

func (h *Handler) browseRedis(w http.ResponseWriter, r *http.Request) {
	wsName, appName, envName := chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env")
	_, _, _, res, err := h.environmentResource(r, wsName, appName, envName, "redis")
	if err != nil {
		notFound(w, r, err)
		return
	}
	if h.prov == nil {
		notFound(w, r, fmt.Errorf("provisioner unavailable"))
		return
	}
	q := r.URL.Query()
	pattern := q.Get("pattern")
	if pattern == "" {
		pattern = "*"
	}
	cursorRaw := q.Get("cursor")
	var cursor uint64
	if cursorRaw != "" {
		if parsed, err := strconv.ParseUint(cursorRaw, 10, 64); err == nil {
			cursor = parsed
		}
	}
	redisURL := func(pattern, cursor, key string) string {
		vals := url.Values{}
		vals.Set("pattern", pattern)
		if cursor != "" && cursor != "0" {
			vals.Set("cursor", cursor)
		}
		if key != "" {
			vals.Set("key", key)
		}
		return browseURL(wsName, appName, envName, "redis") + "?" + vals.Encode()
	}
	view := RedisBrowseView{
		Workspace: wsName, App: appName, Env: envName, Resource: res.Name,
		Pattern: pattern, Cursor: strconv.FormatUint(cursor, 10),
		BrowseBase: browseURL(wsName, appName, envName, "redis"),
		Selected:   q.Get("key"),
	}
	ctx, cancel := context.WithTimeout(r.Context(), browseQueryTimeout)
	defer cancel()
	dsn := h.prov.RedisURL(res.Name, res.Secret)
	keys, next, err := browser.RedisScan(ctx, dsn, pattern, cursor, 100)
	if err != nil {
		view.Error = err.Error()
	} else {
		for _, k := range keys {
			view.Keys = append(view.Keys, RedisKeyView{
				Key: k.Key, Type: k.Type, TTL: k.TTL,
				URL: redisURL(pattern, strconv.FormatUint(next, 10), k.Key),
			})
		}
		if next != 0 {
			view.HasNext = true
			view.NextCursor = strconv.FormatUint(next, 10)
			view.NextURL = redisURL(pattern, view.NextCursor, "")
		}
	}
	if view.Selected != "" {
		val, err := browser.RedisGet(ctx, dsn, view.Selected)
		if err != nil {
			view.ValueError = err.Error()
		} else {
			view.ValueType = val.Type
			view.ValueTTL = val.TTL
			for _, e := range val.Entries {
				view.Entries = append(view.Entries, RedisEntryView{Field: e.Field, Value: e.Value})
			}
		}
	}
	h.renderPage(r, w, "RedisBrowsePage", "Redis · "+view.Resource, "workspaces", false, httpx.Props{"v": view})
}

func (h *Handler) browseS3(w http.ResponseWriter, r *http.Request) {
	wsName, appName, envName := chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env")
	_, _, _, res, err := h.environmentResource(r, wsName, appName, envName, "s3")
	if err != nil {
		notFound(w, r, err)
		return
	}
	if h.prov == nil {
		notFound(w, r, fmt.Errorf("provisioner unavailable"))
		return
	}
	q := r.URL.Query()
	prefix := q.Get("prefix")
	s3URL := func(prefix, key string) string {
		vals := url.Values{}
		if prefix != "" {
			vals.Set("prefix", prefix)
		}
		if key != "" {
			vals.Set("key", key)
		}
		base := browseURL(wsName, appName, envName, "s3")
		if enc := vals.Encode(); enc != "" {
			return base + "?" + enc
		}
		return base
	}
	endpoint := res.Ref
	if endpoint == "" {
		endpoint = h.prov.S3Endpoint()
	}
	region := h.prov.S3Region()
	view := S3BrowseView{
		Workspace: wsName, App: appName, Env: envName, Bucket: res.Name,
		Prefix: prefix, BrowseBase: browseURL(wsName, appName, envName, "s3"),
		Key: q.Get("key"),
	}
	ctx, cancel := context.WithTimeout(r.Context(), browseQueryTimeout)
	defer cancel()
	objects, err := browser.S3ListObjects(ctx, endpoint, region, res.AccessKeyID, res.Secret, res.Name, prefix)
	if err != nil {
		view.Error = err.Error()
	} else {
		for _, o := range objects {
			view.Objects = append(view.Objects, S3ObjectView{
				Key: o.Key, Size: formatBytes(o.Size), LastModified: o.LastModified,
				URL: s3URL(prefix, o.Key),
			})
		}
	}
	if view.Key != "" {
		obj, err := browser.S3GetObject(ctx, endpoint, region, res.AccessKeyID, res.Secret, res.Name, view.Key, 0)
		if err != nil {
			view.PreviewError = err.Error()
		} else {
			view.HasPreview = true
			view.ContentType = obj.ContentType
			view.Size = formatBytes(obj.Size)
			view.Preview = obj.Text
			view.Binary = obj.Binary
			view.Truncated = obj.Truncated
		}
	}
	h.renderPage(r, w, "S3BrowsePage", "S3 · "+view.Bucket, "workspaces", false, httpx.Props{"v": view})
}

func formatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}
