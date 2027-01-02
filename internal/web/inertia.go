package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/oullin/inertia-go/core/inertia"
	"github.com/zkingboos/verto/internal/rbac"
)

// Frontend assets are built by Vite from frontend/ and committed under
// internal/web/dist so the central binary embeds the whole UI and needs no
// Node.js at runtime.
//
//go:embed dist/app.js dist/app.css dist/favicon.svg
var distFS embed.FS

const rootTemplate = `<!DOCTYPE html>
<html lang="en">
	<head>
		<meta charset="utf-8"/>
		<meta name="viewport" content="width=device-width, initial-scale=1"/>
		<link rel="icon" type="image/svg+xml" href="/favicon.svg"/>
		{{ .inertiaHead }}
		<link rel="stylesheet" href="/assets/app.css"/>
		<script type="module" src="/assets/app.js"></script>
	</head>
	<body>
		{{ .inertia }}
	</body>
</html>`

var (
	distAppJS   []byte
	distAppCSS  []byte
	distFavicon []byte
	assetVer    string
	pageEngine  *inertia.Inertia
)

func init() {
	var err error
	distAppJS, err = distFS.ReadFile("dist/app.js")
	if err != nil {
		panic("web: embedded dist/app.js missing: " + err.Error())
	}
	distAppCSS, err = distFS.ReadFile("dist/app.css")
	if err != nil {
		panic("web: embedded dist/app.css missing: " + err.Error())
	}
	distFavicon, err = distFS.ReadFile("dist/favicon.svg")
	if err != nil {
		panic("web: embedded dist/favicon.svg missing: " + err.Error())
	}
	sum := sha256.Sum256(append(append([]byte{}, distAppJS...), distAppCSS...))
	assetVer = hex.EncodeToString(sum[:8])
	pageEngine, err = inertia.New(rootTemplate, inertia.WithVersion(assetVer))
	if err != nil {
		panic("web: parse root template: " + err.Error())
	}
}

// InertiaMiddleware installs the Inertia protocol middleware (Vary header,
// asset version check, redirect status handling).
func InertiaMiddleware(next http.Handler) http.Handler {
	return pageEngine.Middleware(next)
}

// serveJS serves the embedded frontend bundle.
func serveJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(distAppJS)
}

// serveCSS serves the embedded Tailwind stylesheet.
func serveCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(distAppCSS)
}

// serveFavicon serves the embedded SVG favicon.
func serveFavicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(distFavicon)
}

// renderPage renders an Inertia page component with the layout props shared
// by every authenticated screen (title, active nav entry, agent census,
// refresh flag and auth chrome).
func (h *Handler) renderPage(r *http.Request, w http.ResponseWriter, component, title, active string, refresh bool, props httpx.Props) {
	if props == nil {
		props = httpx.Props{}
	}
	subject, res := rbac.SubjectFrom(r.Context()), routeResource(r.Context())
	// The permissions held on this page's resource let the UI hide controls;
	// the server enforces them regardless.
	held := map[string]bool{}
	for _, p := range rbac.Catalog() {
		if subject.Can(p.Key, res) {
			held[p.Key] = true
		}
	}
	props["can"] = held
	var census AgentCensus
	if held[rbac.ClusterRead] {
		census, _ = h.agentCensus(r.Context())
	}
	var sidebarWorkspaces []SidebarWorkspace
	if wsList, err := h.q.ListWorkspaces(r.Context()); err == nil {
		sidebarWorkspaces = make([]SidebarWorkspace, 0, len(wsList))
		for _, ws := range wsList {
			if !subject.SeesWorkspace(ws.ID) {
				continue
			}
			sidebarWorkspaces = append(sidebarWorkspaces, SidebarWorkspace{
				Name:      ws.Name,
				Cluster:   ws.Cluster,
				AvatarURL: workspaceAvatarSrc(ws),
			})
		}
	}
	props["title"] = title
	props["active"] = active
	props["refresh"] = refresh
	props["chrome"] = h.chrome(r)
	props["census"] = census
	props["sidebarWorkspaces"] = sidebarWorkspaces
	if curWS := chi.URLParam(r, "workspace"); curWS != "" && res.WorkspaceID.Valid && subject.SeesWorkspace(res.WorkspaceID) {
		props["currentWorkspace"] = curWS
	}
	ctx := inertia.SetTitle(r.Context(), title+" · Verto")
	if err := pageEngine.Render(w, r.WithContext(ctx), component, props); err != nil {
		serverError(w, err)
	}
}

// RenderLogin renders the sign-in screen (outside the authenticated shell).
func RenderLogin(w http.ResponseWriter, r *http.Request, errorMessage, next string) {
	props := httpx.Props{
		"title":        "Sign in",
		"errorMessage": errorMessage,
		"next":         next,
		"authURL":      authStartURL(next),
	}
	ctx := inertia.SetTitle(r.Context(), "Sign in · Verto")
	if err := pageEngine.Render(w, r.WithContext(ctx), "LoginPage", props); err != nil {
		http.Error(w, "render error: "+err.Error(), http.StatusInternalServerError)
	}
}
