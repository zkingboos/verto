package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/auth"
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
	ra := auth.RequestAuthFromContext(r.Context())
	if !ra.Enabled {
		return Chrome{}
	}
	return Chrome{AuthEnabled: true, User: ra.User.Login}
}

// authStartURL builds the GitHub OAuth start URL preserving a safe next path.
func authStartURL(next string) string {
	if next == "" {
		return "/auth/github"
	}
	return "/auth/github?next=" + url.QueryEscape(next)
}

type WorkspaceView struct {
	Name     string
	Cluster  string
	AppCount int
}

type AppView struct {
	Name     string
	Repo     string
	EnvCount int
}

type EnvView struct {
	ID          string
	Name        string
	Namespace   string
	Mode        string
	LatestSHA   string
	LatestState string
	LatestWhen  string
}

type TokenView struct {
	ID         string
	HashPrefix string
	Scope      string
	Created    string
	Revoked    bool
}

// Chrome is the per-request layout chrome (auth state shown in the sidebar).
type Chrome struct {
	AuthEnabled bool
	User        string
}

type ResourceView struct {
	Kind string
	Name string
	Ref  string
}

type AccessView struct {
	Provider          string
	AllowedEmails     string
	Hostname          string
	AppID             string
	CloudflareEnabled bool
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

type SecretsView struct {
	Items        []SecretView
	InjectedKeys []string
	Repo         string
	CommitURL    string
	Error        string
}

type VariableView struct {
	Key      string
	Value    string
	Resolved string
	Updated  string
}

type MetricView struct {
	Title   string
	Unit    string
	Latest  string
	Points  string
	Error   string
	HasData bool
}

type DeployRow struct {
	ID    string
	SHA   string
	State string
	Actor string
	When  string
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
