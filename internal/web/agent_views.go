package web

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

const agentCommandWait = 1800 * time.Millisecond

func (h *Handler) agentOnline(ctx context.Context, cluster string) bool {
	ag, err := h.q.GetAgentByCluster(ctx, cluster)
	if err != nil {
		return false
	}
	return agentOnline(ag.LastSeen)
}

// enqueueAndWait queues a command for the cluster's agent and waits briefly
// for its result (returns immediately with the pending row when the agent is
// offline or too slow, so the UI can show a snapshot on the next refresh).
func (h *Handler) enqueueAndWait(ctx context.Context, cluster, kind string, payload any) (store.AgentCommand, error) {
	row, err := h.cmds.Enqueue(ctx, cluster, kind, payload)
	if err != nil {
		return store.AgentCommand{}, err
	}
	if !h.agentOnline(ctx, cluster) {
		return row, nil
	}
	return h.cmds.Wait(ctx, row.ID, agentCommandWait)
}

func (h *Handler) clusterSnapshot(ctx context.Context, cluster string) ClusterSnapshotView {
	view := ClusterSnapshotView{}
	row, ok, err := h.cmds.LatestForCluster(ctx, cluster, agentrpc.KindCluster)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	if !ok {
		return view
	}
	view.Updated = timeAgo(row.CompletedAt)
	if row.Status == agentrpc.StatusError {
		view.Error = row.Error
		return view
	}
	var res agentrpc.ClusterResult
	if err := agentrpc.DecodeResult(row, &res); err != nil {
		view.Error = "invalid cluster result: " + err.Error()
		return view
	}
	view.HasData = true
	for _, n := range res.Nodes {
		view.Nodes = append(view.Nodes, NodeView{
			Name: n.Name, Ready: n.Ready, Roles: n.Roles, Version: n.Version,
			CPU: n.CPU, Memory: n.Memory, Age: ageRFC3339(n.CreatedAt),
		})
	}
	// Workspace isolation: only workloads/events in namespaces that belong to
	// environments of workspaces bound to this cluster are shown.
	namespaces, err := h.q.ListEnvironmentNamespacesForCluster(ctx, cluster)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	allowed := make(map[string]bool, len(namespaces))
	for _, ns := range namespaces {
		allowed[ns] = true
	}
	for _, w := range res.Workloads {
		if !allowed[w.Namespace] {
			continue
		}
		view.Workloads = append(view.Workloads, WorkloadView{
			Kind: w.Kind, Namespace: w.Namespace, Name: w.Name, Ready: w.Ready, Age: ageRFC3339(w.CreatedAt),
		})
	}
	for _, e := range res.Events {
		if !allowed[e.Namespace] {
			continue
		}
		view.Events = append(view.Events, EventRow{
			Namespace: e.Namespace, Type: e.Type, Reason: e.Reason, Object: e.Object, Message: e.Message, When: e.When,
		})
	}
	return view
}

func (h *Handler) healthView(ctx context.Context, cluster, namespace string) HealthView {
	view := HealthView{AgentOnline: h.agentOnline(ctx, cluster)}
	row, ok, err := h.cmds.LatestForNamespace(ctx, cluster, agentrpc.KindHealth, namespace)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	if !ok {
		return view
	}
	view.Updated = timeAgo(row.CompletedAt)
	if row.Status == agentrpc.StatusError {
		view.Error = row.Error
		return view
	}
	var res agentrpc.HealthResult
	if err := agentrpc.DecodeResult(row, &res); err != nil {
		view.Error = "invalid health result: " + err.Error()
		return view
	}
	view.HasData = true
	for _, p := range res.Pods {
		view.Pods = append(view.Pods, PodView{
			Name: p.Name, Phase: p.Phase, Ready: p.Ready, Restarts: p.Restarts,
			Node: p.Node, IP: p.IP, Age: ageRFC3339(p.CreatedAt), Containers: p.Containers,
		})
	}
	for _, d := range res.Deployments {
		view.Deployments = append(view.Deployments, DeploymentView{
			Name: d.Name, Ready: d.Ready, Updated: d.Updated, Available: d.Available,
		})
	}
	for _, e := range res.Events {
		view.Events = append(view.Events, EventRow{
			Namespace: e.Namespace, Type: e.Type, Reason: e.Reason, Object: e.Object, Message: e.Message, When: e.When,
		})
	}
	return view
}

// healthViewFor trims the snapshot to the subject's permissions: log readers
// without pods_read only get the pod and container names they need to open
// the logs.
func (h *Handler) healthViewFor(r *http.Request, cluster, namespace string) HealthView {
	if can(r, rbac.ProjectPodsRead) {
		return h.healthView(r.Context(), cluster, namespace)
	}
	if !can(r, rbac.ProjectPodLogsRead) {
		return HealthView{}
	}
	full := h.healthView(r.Context(), cluster, namespace)
	view := HealthView{HasData: full.HasData, Updated: full.Updated, AgentOnline: full.AgentOnline}
	for _, p := range full.Pods {
		view.Pods = append(view.Pods, PodView{Name: p.Name, Containers: p.Containers})
	}
	return view
}

// ---- HTTP handlers ----

func (h *Handler) syncCluster(w http.ResponseWriter, r *http.Request) {
	cluster := chi.URLParam(r, "cluster")
	ctx := r.Context()
	if _, err := h.q.GetAgentByCluster(ctx, cluster); err != nil {
		notFound(w, r, err)
		return
	}
	if _, err := h.enqueueAndWait(ctx, cluster, agentrpc.KindCluster, struct{}{}); err != nil {
		log.Printf("sync cluster %s: %v", cluster, err)
	}
	redirect(w, r, "/clusters")
}

// requireNamespaceOwnership blocks live cluster reads for environments whose
// namespace belongs to another workspace on the cluster.
func (h *Handler) requireNamespaceOwnership(w http.ResponseWriter, r *http.Request, env store.Environment) bool {
	owns, err := h.q.EnvironmentOwnsNamespace(r.Context(), env.ID)
	if err != nil {
		serverError(w, err)
		return false
	}
	if !owns {
		http.Error(w, store.ErrNamespaceOwned.Error(), http.StatusConflict)
		return false
	}
	return true
}

func (h *Handler) refreshHealth(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !h.requireNamespaceOwnership(w, r, env) {
		return
	}
	if _, err := h.enqueueAndWait(r.Context(), ws.Cluster, agentrpc.KindHealth,
		agentrpc.HealthPayload{Namespace: env.Namespace}); err != nil {
		log.Printf("refresh health %s/%s/%s: %v", wsName, appName, envName, err)
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

func (h *Handler) refreshSecrets(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !h.requireNamespaceOwnership(w, r, env) {
		return
	}
	if _, err := h.enqueueAndWait(r.Context(), ws.Cluster, agentrpc.KindSecrets,
		agentrpc.SecretsPayload{Namespace: env.Namespace}); err != nil {
		log.Printf("refresh secrets %s/%s/%s: %v", wsName, appName, envName, err)
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

var (
	podNamePattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	containerNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

func (h *Handler) podPage(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	podName := chi.URLParam(r, "pod")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !h.requireNamespaceOwnership(w, r, env) {
		return
	}
	if len(podName) > 253 || !podNamePattern.MatchString(podName) {
		badRequest(w, "invalid pod name")
		return
	}
	q := r.URL.Query()
	container := q.Get("container")
	if container != "" && !containerNamePattern.MatchString(container) {
		badRequest(w, "invalid container name")
		return
	}
	previous := q.Get("previous") == "1"
	follow := q.Get("follow") == "1"
	tail := 200
	if raw := q.Get("tail"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 2000 {
			tail = n
		}
	}

	view := PodPageView{
		PodName: podName, Namespace: env.Namespace, Container: container,
		Previous: previous, Follow: follow,
		AgentOnline: h.agentOnline(r.Context(), ws.Cluster),
	}
	// Pod metadata from the latest health snapshot, when available.
	health := h.healthViewFor(r, ws.Cluster, env.Namespace)
	for _, p := range health.Pods {
		if p.Name == podName {
			view.Pod = p
			view.HasPod = can(r, rbac.ProjectPodsRead)
			view.Containers = p.Containers
			break
		}
	}
	if view.AgentOnline {
		row, err := h.enqueueAndWait(r.Context(), ws.Cluster, agentrpc.KindLogs, agentrpc.LogsPayload{
			Namespace: env.Namespace, Pod: podName, Container: container,
			Previous: previous, TailLines: tail,
		})
		switch {
		case err != nil:
			view.Error = err.Error()
		case row.Status == agentrpc.StatusDone:
			var res agentrpc.LogsResult
			if err := agentrpc.DecodeResult(row, &res); err != nil {
				view.Error = "invalid logs result: " + err.Error()
			} else {
				view.Logs = res.Text
			}
		case row.Status == agentrpc.StatusError:
			view.Error = row.Error
		default:
			view.Pending = true
		}
	}
	h.renderPage(r, w, "PodPage", "Pod "+view.PodName, "workspaces", view.Follow, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "p": view})
}
