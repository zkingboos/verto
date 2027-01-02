// Package deploy holds the deploy queue logic: token authentication,
// enqueueing, claiming with SKIP LOCKED and events.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/store"
)

// Domain errors (mapped to HTTP in the api layer).
var (
	ErrInvalidToken     = errors.New("invalid or revoked deploy token")
	ErrOIDCUnauthorized = errors.New("no oidc trust policy authorizes this repository or workflow")
	ErrAmbiguousApp     = errors.New("multiple apps match this oidc trust policy; specify app in the request")
	ErrUnknownEnv       = errors.New("unknown environment for this app")
	ErrCannotResolveEnv = errors.New("environment not specified and no environment matches the workflow branch")
	ErrMissingSHA       = errors.New("sha is required")
	ErrInvalidInput     = errors.New("invalid deploy input")
	ErrTokenScope       = errors.New("token does not cover this environment")
	ErrNoJob            = errors.New("no pending job")
	ErrNamespaceOwned   = store.ErrNamespaceOwned
)

// Deploy states (mirror the database CHECK constraint).
const (
	StatePending    = "pending"
	StateClaimed    = "claimed"
	StateRunning    = "running"
	StateDone       = "done"
	StateFailed     = "failed"
	StateSuperseded = "superseded"
)

// Deploy sources: how a deploy was authorized.
const (
	SourceUI    = "ui"
	SourceOIDC  = "oidc"
	SourceToken = "token"
)

// SafeRunURL returns u when it is an absolute http(s) URL, else "". Run links
// are rendered as hrefs, so other schemes (javascript:, data:) must never be
// stored or displayed.
func SafeRunURL(u string) string {
	u = strings.TrimSpace(u)
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
		return ""
	}
	return u
}

// DescribeSource renders a human-readable "who deployed" label.
func DescribeSource(source, repo, actor string, tokenID pgtype.UUID) string {
	switch source {
	case SourceOIDC:
		label := "GitHub Actions"
		if repo != "" {
			label += " · " + repo
		}
		if actor != "" {
			label += " · @" + actor
		}
		return label
	case SourceToken:
		label := "Static deploy token"
		if tokenID.Valid {
			label += " " + UUIDString(tokenID)[:8]
		}
		if actor != "" {
			label += " · " + actor + " (self-reported)"
		}
		return label
	case SourceUI:
		if actor == "" || actor == "ui" {
			return "UI"
		}
		return "UI · " + actor
	}
	if actor != "" {
		return actor
	}
	return "—"
}

type Service struct{ q *store.Queries }

func NewService(q *store.Queries) *Service { return &Service{q: q} }

type CreateInput struct {
	TokenPlain string
	EnvName    string
	Sha        string
	Image      string
	RunURL     string
	Actor      string
}

type CreateResult struct {
	DeployID string
	AppName  string
	EnvName  string
	// BaseDomain is the workspace's default domain; the automatic public
	// hostname is <app>-<env>-<cluster>.<base domain>.
	BaseDomain string
	Cluster    string
	State      string
}

// Create validates the token, supersedes pending jobs for the same environment and enqueues.
func (s *Service) Create(ctx context.Context, in CreateInput) (CreateResult, error) {
	tok, err := s.q.GetDeployTokenByHash(ctx, HashToken(in.TokenPlain))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CreateResult{}, ErrInvalidToken
		}
		return CreateResult{}, fmt.Errorf("lookup token: %w", err)
	}

	env, err := s.q.GetEnvironmentByNameWithDomain(ctx, store.GetEnvironmentByNameWithDomainParams{AppID: tok.AppID, Name: in.EnvName})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CreateResult{}, ErrUnknownEnv
		}
		return CreateResult{}, fmt.Errorf("lookup environment: %w", err)
	}

	// a token scoped to a specific environment is only valid for it.
	if tok.EnvironmentID.Valid && tok.EnvironmentID != env.ID {
		return CreateResult{}, ErrTokenScope
	}

	sha, err := ValidateRef(in.Sha)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	image := strings.TrimSpace(in.Image)
	if image == "" && strings.TrimSpace(env.ImageTemplate) != "" {
		image = ExpandImageTemplate(env.ImageTemplate, sha, env.Branch)
	}
	image, err = ValidateImageRef(image)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	if err := s.q.EnsureNamespaceOwnership(ctx, env.ID); err != nil {
		return CreateResult{}, err
	}
	if err := s.q.SupersedePendingForEnvironment(ctx, env.ID); err != nil {
		return CreateResult{}, fmt.Errorf("supersede pending: %w", err)
	}

	row, err := s.q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID:         tok.AppID,
		EnvironmentID: env.ID,
		Sha:           sha,
		Image:         image,
		RunUrl:        optString(SafeRunURL(in.RunURL)),
		Actor:         optString(in.Actor),
		Source:        SourceToken,
		SourceRepo:    "",
		DeployTokenID: tok.ID,
	})
	if err != nil {
		return CreateResult{}, fmt.Errorf("create deploy: %w", err)
	}

	return CreateResult{
		DeployID:   UUIDString(row.ID),
		AppName:    tok.AppName,
		EnvName:    env.Name,
		BaseDomain: env.BaseDomain,
		Cluster:    env.Cluster,
		State:      row.State,
	}, nil
}

type CreateOIDCInput struct {
	Claims  oidc.Claims
	AppName string
	EnvName string
	Sha     string
	Image   string
	RunURL  string
	Actor   string
}

// CreateFromOIDC authorizes a deploy from verified GitHub Actions OIDC claims
// against active oidc_trust_policies, supersedes pending jobs, enqueues the
// deploy, and records an audit event with the verified GitHub identity.
func (s *Service) CreateFromOIDC(ctx context.Context, in CreateOIDCInput) (CreateResult, error) {
	policies, err := s.q.ListActiveOIDCTrustPoliciesByRepository(ctx, in.Claims.Repository)
	if err != nil {
		return CreateResult{}, fmt.Errorf("lookup oidc trust policies: %w", err)
	}

	appFilter := strings.TrimSpace(in.AppName)
	matched := make([]store.ListActiveOIDCTrustPoliciesByRepositoryRow, 0, len(policies))
	for _, p := range policies {
		if appFilter != "" && p.AppName != appFilter && p.WorkspaceName+"/"+p.AppName != appFilter {
			continue
		}
		if p.RefPattern != "" && !oidc.MatchPattern(p.RefPattern, in.Claims.Ref) {
			continue
		}
		if p.GithubEnvironment != "" && !strings.EqualFold(p.GithubEnvironment, in.Claims.Environment) {
			continue
		}
		if p.Actor != "" && !strings.EqualFold(p.Actor, in.Claims.Actor) {
			continue
		}
		matched = append(matched, p)
	}
	if len(matched) == 0 {
		return CreateResult{}, ErrOIDCUnauthorized
	}

	type deployTarget struct {
		appID         pgtype.UUID
		appName       string
		envID         pgtype.UUID
		envName       string
		branch        string
		imageTemplate string
		baseDomain    string
		cluster       string
	}
	targets := make([]deployTarget, 0, 1)
	seenEnv := make(map[string]bool)
	var sawScopeMismatch bool

	envName := strings.TrimSpace(in.EnvName)
	var refBranch string
	if envName == "" {
		var ok bool
		refBranch, ok = BranchFromRef(in.Claims.Ref)
		if !ok {
			return CreateResult{}, ErrCannotResolveEnv
		}
	}

	for _, p := range matched {
		var target deployTarget
		if envName != "" {
			env, err := s.q.GetEnvironmentByNameWithDomain(ctx, store.GetEnvironmentByNameWithDomainParams{
				AppID: p.AppID,
				Name:  envName,
			})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				return CreateResult{}, fmt.Errorf("lookup environment: %w", err)
			}
			target = deployTarget{
				appID:         p.AppID,
				appName:       p.AppName,
				envID:         env.ID,
				envName:       env.Name,
				branch:        env.Branch,
				imageTemplate: env.ImageTemplate,
				baseDomain:    env.BaseDomain,
				cluster:       env.Cluster,
			}
		} else {
			env, err := s.q.GetEnvironmentByBranchWithDomain(ctx, store.GetEnvironmentByBranchWithDomainParams{
				AppID:  p.AppID,
				Branch: refBranch,
			})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				return CreateResult{}, fmt.Errorf("lookup environment by branch: %w", err)
			}
			target = deployTarget{
				appID:         p.AppID,
				appName:       p.AppName,
				envID:         env.ID,
				envName:       env.Name,
				branch:        env.Branch,
				imageTemplate: env.ImageTemplate,
				baseDomain:    env.BaseDomain,
				cluster:       env.Cluster,
			}
		}
		if p.EnvironmentID.Valid && p.EnvironmentID != target.envID {
			sawScopeMismatch = true
			continue
		}
		key := UUIDString(target.envID)
		if !seenEnv[key] {
			seenEnv[key] = true
			targets = append(targets, target)
		}
	}

	if len(targets) == 0 {
		if sawScopeMismatch {
			return CreateResult{}, ErrTokenScope
		}
		if envName == "" {
			return CreateResult{}, ErrCannotResolveEnv
		}
		return CreateResult{}, ErrUnknownEnv
	}
	if len(targets) > 1 {
		return CreateResult{}, ErrAmbiguousApp
	}

	sha := strings.TrimSpace(in.Sha)
	if sha == "" {
		sha = strings.TrimSpace(in.Claims.SHA)
	}
	if sha == "" {
		return CreateResult{}, ErrMissingSHA
	}
	sha, err = ValidateRef(sha)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	target := targets[0]
	image := strings.TrimSpace(in.Image)
	if image == "" && strings.TrimSpace(target.imageTemplate) != "" {
		refForTemplate := in.Claims.Ref
		if refForTemplate == "" {
			refForTemplate = target.branch
		}
		image = ExpandImageTemplate(target.imageTemplate, sha, refForTemplate)
	}
	image, err = ValidateImageRef(image)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	if err := s.q.EnsureNamespaceOwnership(ctx, target.envID); err != nil {
		return CreateResult{}, err
	}
	if err := s.q.SupersedePendingForEnvironment(ctx, target.envID); err != nil {
		return CreateResult{}, fmt.Errorf("supersede pending: %w", err)
	}

	actor := in.Claims.Actor
	if actor == "" {
		actor = in.Actor
	}
	// The run link comes only from verified claims, never from the request body.
	runURL := ""
	if in.Claims.RunID != "" {
		runURL = "https://github.com/" + in.Claims.Repository + "/actions/runs/" + in.Claims.RunID
	}

	row, err := s.q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID:         target.appID,
		EnvironmentID: target.envID,
		Sha:           sha,
		Image:         image,
		RunUrl:        optString(SafeRunURL(runURL)),
		Actor:         optString(actor),
		Source:        SourceOIDC,
		SourceRepo:    in.Claims.Repository,
	})
	if err != nil {
		return CreateResult{}, fmt.Errorf("create deploy: %w", err)
	}

	auditParts := []string{"repo=" + in.Claims.Repository}
	if in.Claims.Ref != "" {
		auditParts = append(auditParts, "ref="+in.Claims.Ref)
	}
	if in.Claims.Actor != "" {
		auditParts = append(auditParts, "actor="+in.Claims.Actor)
	}
	if in.Claims.Environment != "" {
		auditParts = append(auditParts, "gh_env="+in.Claims.Environment)
	}
	if err := s.AddEvent(ctx, row.ID, "oidc", strings.Join(auditParts, " ")); err != nil {
		return CreateResult{}, fmt.Errorf("record oidc audit event: %w", err)
	}

	return CreateResult{
		DeployID:   UUIDString(row.ID),
		AppName:    target.appName,
		EnvName:    target.envName,
		BaseDomain: target.baseDomain,
		Cluster:    target.cluster,
		State:      row.State,
	}, nil
}

// CreateDirectInput enqueues a deploy directly for an already-authorized
// workspace/app/environment (used by the authenticated web UI "Deploy now" action).
type CreateDirectInput struct {
	AppID         pgtype.UUID
	AppName       string
	EnvironmentID pgtype.UUID
	EnvName       string
	Branch        string
	ImageTemplate string
	BaseDomain    string
	Cluster       string
	Ref           string
	Image         string
	Actor         string
}

// CreateDirect supersedes pending deploys for the environment, expands
// image_template when no explicit image override is provided, enqueues the
// deploy job, and records a "ui" trigger event on the deploy timeline.
func (s *Service) CreateDirect(ctx context.Context, in CreateDirectInput) (CreateResult, error) {
	ref := strings.TrimSpace(in.Ref)
	if ref == "" {
		ref = strings.TrimSpace(in.Branch)
	}
	if ref == "" {
		return CreateResult{}, ErrMissingSHA
	}
	ref, err := ValidateRef(ref)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	image := strings.TrimSpace(in.Image)
	if image == "" && strings.TrimSpace(in.ImageTemplate) != "" {
		branchOrRef := in.Branch
		if branchOrRef == "" {
			branchOrRef = ref
		}
		image = ExpandImageTemplate(in.ImageTemplate, ref, branchOrRef)
	}
	image, err = ValidateImageRef(image)
	if err != nil {
		return CreateResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "ui"
	}

	if err := s.q.EnsureNamespaceOwnership(ctx, in.EnvironmentID); err != nil {
		return CreateResult{}, err
	}
	if err := s.q.SupersedePendingForEnvironment(ctx, in.EnvironmentID); err != nil {
		return CreateResult{}, fmt.Errorf("supersede pending: %w", err)
	}
	row, err := s.q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID:         in.AppID,
		EnvironmentID: in.EnvironmentID,
		Sha:           ref,
		Image:         image,
		RunUrl:        nil,
		Actor:         optString(actor),
		Source:        SourceUI,
	})
	if err != nil {
		return CreateResult{}, fmt.Errorf("create deploy: %w", err)
	}

	detail := "triggered from UI (ref=" + ref + ", actor=" + actor + ")"
	if err := s.AddEvent(ctx, row.ID, "ui", detail); err != nil {
		return CreateResult{}, fmt.Errorf("record ui deploy event: %w", err)
	}

	return CreateResult{
		DeployID:   UUIDString(row.ID),
		AppName:    in.AppName,
		EnvName:    in.EnvName,
		BaseDomain: in.BaseDomain,
		Cluster:    in.Cluster,
		State:      row.State,
	}, nil
}

// Claim claims the next pending job for the agent's cluster (SKIP LOCKED).
func (s *Service) Claim(ctx context.Context, cluster string) (store.ClaimNextDeployForClusterRow, error) {
	row, err := s.q.ClaimNextDeployForCluster(ctx, cluster)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ClaimNextDeployForClusterRow{}, ErrNoJob
		}
		return store.ClaimNextDeployForClusterRow{}, fmt.Errorf("claim: %w", err)
	}
	return row, nil
}

// AddEvent records a stage on the deploy timeline.
func (s *Service) AddEvent(ctx context.Context, deployID pgtype.UUID, stage, detail string) error {
	if err := s.q.AddDeployEvent(ctx, store.AddDeployEventParams{
		DeployID: deployID,
		Stage:    stage,
		Detail:   optString(detail),
	}); err != nil {
		return fmt.Errorf("record event: %w", err)
	}
	return nil
}

// SetState updates the deploy state (running/done/failed).
func (s *Service) SetState(ctx context.Context, deployID pgtype.UUID, state string) error {
	if err := s.q.UpdateDeployState(ctx, store.UpdateDeployStateParams{
		ID:    deployID,
		State: state,
	}); err != nil {
		return fmt.Errorf("update state: %w", err)
	}
	return nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// CheckNamespaceOwnership is the claim-time re-check: a deploy enqueued before
// ownership was enforced (or by a forged/stale request) must not reach an
// agent when its namespace belongs to another workspace.
func (s *Service) CheckNamespaceOwnership(ctx context.Context, envID pgtype.UUID) error {
	return s.q.EnsureNamespaceOwnership(ctx, envID)
}
