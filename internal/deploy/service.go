// Package deploy holds the deploy queue logic: token authentication,
// enqueueing, claiming with SKIP LOCKED and events.
package deploy

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Domain errors (mapped to HTTP in the api layer).
var (
	ErrInvalidToken = errors.New("invalid or revoked deploy token")
	ErrUnknownEnv   = errors.New("unknown environment for this app")
	ErrTokenScope   = errors.New("token does not cover this environment")
	ErrNoJob        = errors.New("no pending job")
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

	if err := s.q.SupersedePendingForEnvironment(ctx, env.ID); err != nil {
		return CreateResult{}, fmt.Errorf("supersede pending: %w", err)
	}

	row, err := s.q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID:         tok.AppID,
		EnvironmentID: env.ID,
		Sha:           in.Sha,
		Image:         in.Image,
		RunUrl:        optString(in.RunURL),
		Actor:         optString(in.Actor),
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
