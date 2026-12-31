// Package deploy concentra a lógica da fila de deploys: autenticação do
// token, enfileiramento, claim com SKIP LOCKED e eventos.
package deploy

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Erros de domínio (mapeados pra HTTP na camada api).
var (
	ErrInvalidToken = errors.New("token de deploy inválido ou revogado")
	ErrUnknownEnv   = errors.New("ambiente desconhecido para este app")
	ErrTokenScope   = errors.New("token não cobre este ambiente")
	ErrNoJob        = errors.New("nenhum job pendente")
)

// Estados do deploy (espelham o CHECK do banco).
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
	State    string
}

// Create valida o token, supersede os pendentes do mesmo ambiente e enfileira.
func (s *Service) Create(ctx context.Context, in CreateInput) (CreateResult, error) {
	tok, err := s.q.GetDeployTokenByHash(ctx, HashToken(in.TokenPlain))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CreateResult{}, ErrInvalidToken
		}
		return CreateResult{}, fmt.Errorf("lookup token: %w", err)
	}

	env, err := s.q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: tok.AppID, Name: in.EnvName})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CreateResult{}, ErrUnknownEnv
		}
		return CreateResult{}, fmt.Errorf("lookup ambiente: %w", err)
	}

	// token escopado a um ambiente específico só vale pra ele.
	if tok.EnvironmentID.Valid && tok.EnvironmentID != env.ID {
		return CreateResult{}, ErrTokenScope
	}

	if err := s.q.SupersedePendingForEnvironment(ctx, env.ID); err != nil {
		return CreateResult{}, fmt.Errorf("superseder pendentes: %w", err)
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
		return CreateResult{}, fmt.Errorf("criar deploy: %w", err)
	}

	return CreateResult{
		DeployID: UUIDString(row.ID),
		AppName:  tok.AppName,
		EnvName:  env.Name,
		State:    row.State,
	}, nil
}

// Claim reclama o próximo job pendente do cluster do agent (SKIP LOCKED).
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

// AddEvent grava um estágio da timeline do deploy.
func (s *Service) AddEvent(ctx context.Context, deployID pgtype.UUID, stage, detail string) error {
	if err := s.q.AddDeployEvent(ctx, store.AddDeployEventParams{
		DeployID: deployID,
		Stage:    stage,
		Detail:   optString(detail),
	}); err != nil {
		return fmt.Errorf("gravar evento: %w", err)
	}
	return nil
}

// SetState atualiza o estado do deploy (running/done/failed).
func (s *Service) SetState(ctx context.Context, deployID pgtype.UUID, state string) error {
	if err := s.q.UpdateDeployState(ctx, store.UpdateDeployStateParams{
		ID:    deployID,
		State: state,
	}); err != nil {
		return fmt.Errorf("atualizar estado: %w", err)
	}
	return nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
