package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/rbac"
)

// View models handed to the templ templates. Handlers build these from the
// store rows so templates stay presentational.

type AgentCensus struct {
	Online int
	Total  int
}

type AgentView struct {
	Cluster  string
	Version  string
	Status   string
	Online   bool
	LastSeen string
	Snapshot ClusterSnapshotView
	Services []ClusterServiceView
}

type NodeView struct {
	Name    string
	Ready   bool
	Roles   string
	Version string
	CPU     string
	Memory  string
	Age     string
}

type WorkloadView struct {
	Kind      string
	Namespace string
	Name      string
	Ready     string
	Age       string
}

type EventRow struct {
	Namespace string
	Type      string
	Reason    string
	Object    string
	Message   string
	When      string
}

type ClusterSnapshotView struct {
	HasData   bool
	Updated   string
	Error     string
	Nodes     []NodeView
	Workloads []WorkloadView
	Events    []EventRow
}

type PodView struct {
	Name       string
	Phase      string
	Ready      string
	ReadyCount string
	Restarts   int32
	Node       string
	IP         string
	Age        string
	Containers []string
}

type DeploymentView struct {
	Name      string
	Ready     string
	Updated   int32
	Available int32
}

type HealthView struct {
	HasData     bool
	Updated     string
	Error       string
	Pods        []PodView
	Deployments []DeploymentView
	Events      []EventRow
	AgentOnline bool
}

// wsDot picks the workspace card dot: green when it has apps, faint otherwise.
func wsDot(ws WorkspaceView) string {
	if ws.AppCount > 0 {
		return "ok"
	}
	return ""
}

// chrome builds the layout chrome for a request from the auth middleware.
func (h *Handler) chrome(r *http.Request) Chrome {
	subject := rbac.SubjectFrom(r.Context())
	c := Chrome{
		CreateWorkspace: subject.Can(rbac.Workspace, rbac.Resource{}),
		ManageUsers:     canOpenUsers(subject),
		SuperAdmin:      subject.SuperAdmin,
	}
	if ra := auth.RequestAuthFromContext(r.Context()); ra.Enabled {
		c.AuthEnabled, c.User, c.AvatarURL = true, ra.User.Login, ra.User.AvatarURL
	}
	return c
}

// authStartURL builds the GitHub OAuth start URL preserving a safe next path.
func authStartURL(next string) string {
	if next == "" {
		return "/auth/github"
	}
	return "/auth/github?next=" + url.QueryEscape(next)
}

type WorkspaceView struct {
	Name       string
	Cluster    string
	BaseDomain string
	AppCount   int
	AvatarURL  string
}

type SidebarWorkspace struct {
	Name      string
	Cluster   string
	AvatarURL string
}

type AppView struct {
	Name     string
	Repo     string
	EnvCount int
}

type EnvView struct {
	ID            string
	Name          string
	Namespace     string
	Mode          string
	Branch        string
	ImageTemplate string
	LatestSHA     string
	LatestState   string
	LatestWhen    string
}

type TokenView struct {
	ID         string
	HashPrefix string
	Scope      string
	Created    string
	Revoked    bool
}

type OIDCPolicyView struct {
	ID                string
	Repository        string
	Scope             string
	RefPattern        string
	GitHubEnvironment string
	Actor             string
	Created           string
	Revoked           bool
}

// Chrome is the per-request layout chrome (auth state shown in the sidebar).
type Chrome struct {
	AuthEnabled bool
	User        string
	AvatarURL   string
	// CreateWorkspace and ManageUsers depend on more than one permission on
	// the current page's resource, so the server decides them.
	CreateWorkspace bool
	ManageUsers     bool
	SuperAdmin      bool
}

// ManagedDomainView is one pre-registered base domain in the registry page.
type ManagedDomainView struct {
	ID       string
	Host     string
	Provider string
	Added    string
}

type ResourceView struct {
	Kind      string
	Name      string
	Ref       string
	BrowseURL string
}

type AccessView struct {
	Provider          string
	AllowedEmails     string
	Hostname          string
	AppID             string
	CloudflareEnabled bool
	// VertoEnabled reports whether Verto Access can be selected.
	VertoEnabled       bool
	RequiredPermission string
	// ProxyMode is "auto" (Verto wires Traefik) or "manual" (the owner wires
	// it with the snippets). EnforcedAt is when the agent last confirmed it.
	ProxyMode  string
	EnforcedAt string
	// EnforceError is why Traefik is NOT wired (empty when confirmed or pending).
	EnforceError string
	ForceHTTPS   bool
	// PublicHTTPS: the central is served over https, so environments most
	// likely are too (default for ForceHTTPS).
	PublicHTTPS bool
	Snippets    []access.Snippet
}

type IntegrationView struct {
	Kind       string
	ExternalID string
	Value      string
}

type DomainView struct {
	ID   string
	Host string
	Path string
}

type RemoveEnvironmentView struct {
	Environment  string
	Resources    []ResourceView
	Variables    int
	Domains      int
	AccessAppID  string
	Integrations []IntegrationView
}

type SecretView struct {
	Kind string
	Name string
	Keys string
}

type SecretLiveView struct {
	Name string
	Type string
	Keys string
	Age  string
}

type SecretsView struct {
	Items        []SecretView
	InjectedKeys []string
	Repo         string
	CommitURL    string
	Error        string
	LiveItems    []SecretLiveView
	LiveUpdated  string
	LiveError    string
}

type VariableView struct {
	Key      string
	Value    string
	Resolved string
	Updated  string
	// Runtime marks NEXT_PUBLIC_* variables, served to the browser at
	// runtime from the generated env.js (no rebuild required).
	Runtime bool
}

type MetricView struct {
	Key     string
	Title   string
	Unit    string
	Latest  string
	Points  string
	Error   string
	HasData bool
	URL     string
}

type MetricRangeView struct {
	Key    string
	Label  string
	URL    string
	Active bool
}

type MetricDetailView struct {
	Workspace  string
	App        string
	Env        string
	Key        string
	Title      string
	Unit       string
	PromQL     string
	RangeKey   string
	RangeLabel string
	Ranges     []MetricRangeView
	Points     string
	Min        string
	Max        string
	MinY       string
	MaxY       string
	Latest     string
	Avg        string
	Count      int
	HasData    bool
	NoData     bool
	Error      string
	BackURL    string
}

type PodPageView struct {
	PodName     string
	Namespace   string
	Container   string
	Containers  []string
	Previous    bool
	Follow      bool
	Logs        string
	Error       string
	Pending     bool
	AgentOnline bool
	Pod         PodView
	HasPod      bool
}

type DeployRow struct {
	ID    string
	SHA   string
	State string
	Actor string
	// Source is the human-readable "who deployed" label (UI user, GitHub
	// Actions repo/actor, or static deploy token).
	Source string
	RunURL string
	When   string
}

type EventView struct {
	Stage   string
	Detail  string
	When    string
	Running bool
}

type DeployDetailView struct {
	ID            string
	WorkspaceName string
	AppName       string
	EnvName       string
	Namespace     string
	SHA           string
	Image         string
	State         string
	Actor         string
	Source        string
	RunURL        string
	Created       string
	Refresh       bool
	Events        []EventView
}

func timeAgo(ts pgtype.Timestamptz) string {
	if !ts.Valid {
		return "—"
	}
	d := time.Since(ts.Time.UTC())
	switch {
	case d < 0:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// agentOnline mirrors the connectivity threshold used by the clusters page:
// an agent that checked in within the last 90s counts as connected.
const agentOnlineWindow = 90 * time.Second

func agentOnline(lastSeen pgtype.Timestamptz) bool {
	return lastSeen.Valid && time.Since(lastSeen.Time.UTC()) < agentOnlineWindow
}

func orDash(s *string) string {
	if s == nil || *s == "" {
		return "—"
	}
	return *s
}

func ageRFC3339(ts string) string {
	if ts == "" {
		return "—"
	}
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	d := time.Since(t)
	switch {
	case d < 0:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func phaseDot(phase string) string {
	switch phase {
	case "Running":
		return "dot ok"
	case "Pending":
		return "dot warn"
	case "Failed":
		return "dot err"
	default:
		return "dot"
	}
}

// podLogURL builds the pod log page URL with the selected container/options.
func podLogURL(ws, app, env, pod, container string, previous, follow bool) string {
	v := url.Values{}
	if container != "" {
		v.Set("container", container)
	}
	if previous {
		v.Set("previous", "1")
	}
	if follow {
		v.Set("follow", "1")
	}
	base := "/workspaces/" + ws + "/apps/" + app + "/environments/" + env + "/pods/" + pod
	if enc := v.Encode(); enc != "" {
		return base + "?" + enc
	}
	return base
}

func joinStrings(items []string) string {
	return strings.Join(items, ", ")
}

// navClass highlights the active sidebar entry.
func navClass(active, section string) string {
	if active == section {
		return "on"
	}
	return ""
}

// stateDot maps a deploy state to the status dot class used across the UI.
func stateDot(state string) string {
	switch state {
	case "done":
		return "dot ok"
	case "failed":
		return "dot err"
	case "running", "claimed":
		return "dot roll"
	default:
		return "dot"
	}
}

// stageClass maps a timeline stage to its row class.
func stageClass(stage string, isLast bool) string {
	switch stage {
	case "done":
		return "stage done"
	case "failed":
		return "stage err"
	case "running":
		if isLast {
			return "stage run"
		}
		return "stage done"
	default:
		return "stage"
	}
}

type SharedServiceView struct {
	App           string
	Env           string
	Kind          string
	Name          string
	Ref           string
	ProviderScope string
	ProviderName  string
	EnvURL        string
	BrowseURL     string
}

type SharedServicesView struct {
	Workspace       string
	Cluster         string
	Services        []SharedServiceView
	ClusterServices []ClusterServiceView
}

type SQLBrowseView struct {
	Workspace  string
	App        string
	Env        string
	Resource   string
	Query      string
	Columns    []string
	Rows       [][]string
	CommandTag string
	Truncated  bool
	Error      string
	Executed   bool
	BrowseBase string
}

type RedisKeyView struct {
	Key  string
	Type string
	TTL  string
	URL  string
}

type RedisEntryView struct {
	Field string
	Value string
}

type RedisBrowseView struct {
	Workspace  string
	App        string
	Env        string
	Resource   string
	Pattern    string
	Cursor     string
	NextCursor string
	NextURL    string
	HasNext    bool
	Keys       []RedisKeyView
	Selected   string
	ValueType  string
	ValueTTL   string
	Entries    []RedisEntryView
	ValueError string
	Error      string
	BrowseBase string
}

type S3ObjectView struct {
	Key          string
	Size         string
	LastModified string
	URL          string
}

type S3BrowseView struct {
	Workspace    string
	App          string
	Env          string
	Bucket       string
	Prefix       string
	Objects      []S3ObjectView
	Key          string
	ContentType  string
	Size         string
	Preview      string
	Binary       bool
	Truncated    bool
	HasPreview   bool
	PreviewError string
	Error        string
	BrowseBase   string
}

type DepNodeView struct {
	Label  string
	Kind   string
	X      string
	Y      string
	TX     string
	TY     string
	Fill   string
	Stroke string
}

type DepEdgeView struct {
	X1 string
	Y1 string
	X2 string
	Y2 string
}

type DepGraphView struct {
	Width   string
	Height  string
	Nodes   []DepNodeView
	Edges   []DepEdgeView
	HasData bool
}

type DepEdgeLabelView struct {
	From string
	To   string
	Text string
}

type WorkspaceDeployView struct {
	ID    string
	SHA   string
	State string
	App   string
	Env   string
	Actor string
	When  string
}

type WorkspaceEventView struct {
	Stage  string
	Detail string
	App    string
	Env    string
	SHA    string
	When   string
}

type WorkspaceHealthView struct {
	Workspace    string
	Cluster      string
	Graph        DepGraphView
	EdgeLabels   []DepEdgeLabelView
	RecipeErrors []string
	Deploys      []WorkspaceDeployView
	Events       []WorkspaceEventView
}
