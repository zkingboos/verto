package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

type depNode struct {
	id    string
	label string
	kind  string // "app" or "service"
}

// workspaceHealth renders the tenant Health tab: a dependency map (explicit
// recipe depends_on plus shared services inferred from %VERTO_*% placeholders
// in manifests and environment variables), recent deployments and events
// across every app/environment of the workspace.
func (h *Handler) workspaceHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wsName := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(ctx, wsName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	apps, _, err := h.appsWith(ctx, ws, rbac.ProjectRead)
	if err != nil {
		serverError(w, err)
		return
	}
	_, showDeploys, err := h.appsWith(ctx, ws, rbac.ProjectDeploysRead)
	if err != nil {
		serverError(w, err)
		return
	}
	view := WorkspaceHealthView{Workspace: wsName, Cluster: ws.Cluster}

	nodes := map[string]depNode{}
	for _, app := range apps {
		nodes["app:"+app.Name] = depNode{id: "app:" + app.Name, label: app.Name, kind: "app"}
	}
	edgeSet := map[[2]string]bool{}
	for _, app := range apps {
		envs, err := h.q.ListEnvironmentsForApp(ctx, app.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		var varValues []string
		ref := ""
		for _, env := range envs {
			vars, err := h.q.ListEnvironmentVariablesForEnvironment(ctx, env.ID)
			if err != nil {
				serverError(w, err)
				return
			}
			for _, v := range vars {
				varValues = append(varValues, v.Key, v.Value)
			}
			deploys, err := h.q.ListDeploysForEnvironment(ctx, store.ListDeploysForEnvironmentParams{
				EnvironmentID: env.ID, Limit: 1,
			})
			if err == nil && len(deploys) > 0 && ref == "" {
				ref = deploys[0].Sha
			}
		}
		if h.recipes == nil {
			continue
		}
		recipe, err := h.recipes.Load(ctx, app.Repo, app.RecipePath, ref)
		if err != nil {
			view.RecipeErrors = append(view.RecipeErrors, fmt.Sprintf("%s: recipe unavailable: %v", app.Name, err))
			continue
		}
		for _, dep := range deploy.RecipeDependencies(recipe, varValues) {
			from := "app:" + app.Name
			if kind, ok := deploy.ServiceKind(dep); ok {
				id := "svc:" + kind
				nodes[id] = depNode{id: id, label: deploy.ServiceDisplayName(kind), kind: "service"}
				edgeSet[[2]string{from, id}] = true
			} else {
				id := "app:" + dep
				if _, ok := nodes[id]; !ok {
					nodes[id] = depNode{id: id, label: dep, kind: "app"}
				}
				edgeSet[[2]string{from, id}] = true
			}
		}
	}

	nodeList := make([]depNode, 0, len(nodes))
	for _, n := range nodes {
		nodeList = append(nodeList, n)
	}
	sort.Slice(nodeList, func(i, j int) bool {
		if nodeList[i].kind != nodeList[j].kind {
			return nodeList[i].kind < nodeList[j].kind
		}
		return nodeList[i].label < nodeList[j].label
	})
	edges := make([][2]string, 0, len(edgeSet))
	for e := range edgeSet {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i][0] != edges[j][0] {
			return edges[i][0] < edges[j][0]
		}
		return edges[i][1] < edges[j][1]
	})
	if len(nodeList) > 0 {
		view.Graph = buildDependencyGraph(nodeList, edges)
		for _, e := range edges {
			from, to := nodes[e[0]].label, nodes[e[1]].label
			view.EdgeLabels = append(view.EdgeLabels, DepEdgeLabelView{
				From: from, To: to, Text: from + " → " + to,
			})
		}
	}

	wsDeploys, err := h.q.ListDeploysForWorkspace(ctx, store.ListDeploysForWorkspaceParams{
		Name: wsName, Limit: 50,
	})
	if err != nil {
		serverError(w, err)
		return
	}
	for _, d := range wsDeploys {
		if !showDeploys[d.AppName] {
			continue
		}
		view.Deploys = append(view.Deploys, WorkspaceDeployView{
			ID:    deploy.UUIDString(d.ID),
			SHA:   shortSHA(d.Sha),
			State: d.State,
			App:   d.AppName,
			Env:   d.EnvName,
			Actor: orDash(d.Actor),
			When:  timeAgo(d.CreatedAt),
		})
	}
	wsEvents, err := h.q.ListDeployEventsForWorkspace(ctx, store.ListDeployEventsForWorkspaceParams{
		Name: wsName, Limit: 50,
	})
	if err != nil {
		serverError(w, err)
		return
	}
	for _, ev := range wsEvents {
		if !showDeploys[ev.AppName] {
			continue
		}
		view.Events = append(view.Events, WorkspaceEventView{
			Stage:  ev.Stage,
			Detail: orDash(ev.Detail),
			App:    ev.AppName,
			Env:    ev.EnvName,
			SHA:    shortSHA(ev.Sha),
			When:   ev.CreatedAt.Time.UTC().Format("15:04:05"),
		})
	}
	h.renderPage(r, w, "WorkspaceHealthPage", "Health · "+view.Workspace, "workspaces", false, httpx.Props{"view": view})
}

const (
	depNodeW = 160
	depNodeH = 32
	depColW  = 210
	depRowH  = 54
	depPad   = 20
)

// buildDependencyGraph lays nodes out in columns from apps (left) to shared
// services (right) and produces SVG-ready coordinates.
func buildDependencyGraph(nodes []depNode, edges [][2]string) DepGraphView {
	byID := make(map[string]depNode, len(nodes))
	adj := map[string][]string{}
	for _, n := range nodes {
		byID[n.id] = n
	}
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], e[1])
	}
	rank := map[string]int{}
	var compute func(id string, stack map[string]bool) int
	compute = func(id string, stack map[string]bool) int {
		if r, ok := rank[id]; ok {
			return r
		}
		if byID[id].kind == "service" {
			rank[id] = 0
			return 0
		}
		if stack[id] {
			return 1
		}
		stack[id] = true
		r := 1
		for _, dep := range adj[id] {
			if byID[dep].kind == "app" {
				if dr := compute(dep, stack) + 1; dr > r {
					r = dr
				}
			}
		}
		delete(stack, id)
		rank[id] = r
		return r
	}
	maxRank := 0
	for _, n := range nodes {
		if r := compute(n.id, map[string]bool{}); r > maxRank {
			maxRank = r
		}
	}
	cols := make([][]depNode, maxRank+1)
	for _, n := range nodes {
		col := maxRank - rank[n.id]
		cols[col] = append(cols[col], n)
	}
	pos := map[string][2]int{}
	maxRows := 1
	for ci, col := range cols {
		sort.Slice(col, func(i, j int) bool { return col[i].label < col[j].label })
		if len(col) > maxRows {
			maxRows = len(col)
		}
		for ri, n := range col {
			pos[n.id] = [2]int{depPad + ci*depColW, depPad + ri*depRowH}
		}
	}
	g := DepGraphView{
		Width:   strconv.Itoa(depPad*2 + maxRank*depColW + depNodeW),
		Height:  strconv.Itoa(depPad*2 + (maxRows-1)*depRowH + depNodeH),
		HasData: len(nodes) > 0,
	}
	for _, n := range nodes {
		p := pos[n.id]
		fill, stroke := "#eff8ff", "#175cd3"
		if n.kind == "service" {
			fill, stroke = "#fff7ed", "#f6821f"
		}
		g.Nodes = append(g.Nodes, DepNodeView{
			Label:  n.label,
			Kind:   n.kind,
			X:      strconv.Itoa(p[0]),
			Y:      strconv.Itoa(p[1]),
			TX:     strconv.Itoa(p[0] + depNodeW/2),
			TY:     strconv.Itoa(p[1] + 21),
			Fill:   fill,
			Stroke: stroke,
		})
	}
	for _, e := range edges {
		from, ok1 := pos[e[0]]
		to, ok2 := pos[e[1]]
		if !ok1 || !ok2 {
			continue
		}
		g.Edges = append(g.Edges, DepEdgeView{
			X1: strconv.Itoa(from[0] + depNodeW),
			Y1: strconv.Itoa(from[1] + depNodeH/2),
			X2: strconv.Itoa(to[0]),
			Y2: strconv.Itoa(to[1] + depNodeH/2),
		})
	}
	return g
}
