// Package api expõe a HTTP da central: POST de deploy, poll do agent e eventos.
package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

type Server struct {
	cfg     config.Config
	svc     *deploy.Service
	q       *store.Queries
	recipes deploy.RecipeSource
}

func NewServer(cfg config.Config, svc *deploy.Service, q *store.Queries, recipes deploy.RecipeSource) *Server {
	return &Server{cfg: cfg, svc: svc, q: q, recipes: recipes}
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", s.healthz)
	r.Post("/api/deploy", s.postDeploy)
	r.Get("/api/deploy/{id}", s.getDeploy)
	r.Post("/api/agent/poll", s.agentPoll)
	r.Post("/api/agent/events", s.agentEvents)
	return r
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type deployRequest struct {
	Env    string `json:"env"`
	Sha    string `json:"sha"`
	Image  string `json:"image"`
	RunURL string `json:"run_url"`
	Actor  string `json:"actor"`
}

// POST /api/deploy — o job de CI faz este POST após build+push da imagem.
func (s *Server) postDeploy(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	if token == "" {
		writeErr(w, http.StatusUnauthorized, "Authorization: Bearer <token> ausente")
		return
	}
	var req deployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "json inválido: "+err.Error())
		return
	}
	if req.Env == "" || req.Sha == "" {
		writeErr(w, http.StatusBadRequest, "env e sha são obrigatórios")
		return
	}
	// se o POST não manda imagem, usa a do app (definida na receita/cadastro).
	image := req.Image

	res, err := s.svc.Create(r.Context(), deploy.CreateInput{
		TokenPlain: token,
		EnvName:    req.Env,
		Sha:        req.Sha,
		Image:      image,
		RunURL:     req.RunURL,
		Actor:      req.Actor,
	})
	switch {
	case err == nil:
	case errors.Is(err, deploy.ErrInvalidToken):
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	case errors.Is(err, deploy.ErrTokenScope):
		writeErr(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, deploy.ErrUnknownEnv):
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	default:
		log.Printf("erro ao criar deploy: %v", err)
		writeErr(w, http.StatusInternalServerError, "erro interno")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"deploy_id": res.DeployID,
		"app":       res.AppName,
		"env":       res.EnvName,
		"state":     res.State,
	})
}

// GET /api/deploy/{id} — estado + timeline de um deploy (alimenta a UI e o demo).
func (s *Server) getDeploy(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "id inválido")
		return
	}
	dep, err := s.q.GetDeploy(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "deploy não encontrado")
			return
		}
		writeErr(w, http.StatusInternalServerError, "erro interno")
		return
	}
	events, err := s.q.ListDeployEvents(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "erro interno")
		return
	}

	type eventView struct {
		Stage     string `json:"stage"`
		Detail    string `json:"detail"`
		CreatedAt string `json:"created_at"`
	}
	eventViews := make([]eventView, 0, len(events))
	for _, e := range events {
		detail := ""
		if e.Detail != nil {
			detail = *e.Detail
		}
		eventViews = append(eventViews, eventView{
			Stage:     e.Stage,
			Detail:    detail,
			CreatedAt: e.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deploy_id": deploy.UUIDString(dep.ID),
		"sha":       dep.Sha,
		"image":     dep.Image,
		"state":     dep.State,
		"events":    eventViews,
	})
}

type pollRequest struct {
	Cluster string `json:"cluster"`
}

// POST /api/agent/poll — long-poll: segura a requisição até haver job ou estourar PollHold.
func (s *Server) agentPoll(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.authenticateAgent(w, r)
	if !ok {
		return
	}
	var req pollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "json inválido: "+err.Error())
		return
	}
	if req.Cluster != agent.Cluster {
		writeErr(w, http.StatusForbidden, "cluster não bate com o token do agent")
		return
	}

	deadline := time.Now().Add(s.cfg.PollHold)
	for {
		row, err := s.svc.Claim(r.Context(), agent.Cluster)
		switch {
		case err == nil:
			s.respondJob(w, r, row)
			return
		case errors.Is(err, deploy.ErrNoJob):
			// sem job: segura até o deadline e devolve 204.
		default:
			log.Printf("erro no claim: %v", err)
			writeErr(w, http.StatusInternalServerError, "erro interno")
			return
		}
		if time.Now().After(deadline) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Server) respondJob(w http.ResponseWriter, r *http.Request, row store.ClaimNextDeployForClusterRow) {
	recipe, err := s.recipes.Load(r.Context(), row.Repo, row.RecipePath)
	if err != nil {
		log.Printf("erro ao carregar receita do job %s: %v", deploy.UUIDString(row.ID), err)
		writeErr(w, http.StatusInternalServerError, "falha ao carregar receita")
		return
	}
	job := deploy.Job{
		DeployID:  deploy.UUIDString(row.ID),
		App:       row.AppName,
		Env:       row.EnvName,
		Namespace: row.Namespace,
		Mode:      row.Mode,
		Sha:       row.Sha,
		Image:     row.Image,
		Cluster:   row.Cluster,
		Manifests: recipe.Manifests,
	}
	writeJSON(w, http.StatusOK, job)
}

type eventRequest struct {
	DeployID string `json:"deploy_id"`
	Stage    string `json:"stage"`
	Detail   string `json:"detail"`
}

// POST /api/agent/events — o agent reporta estágios; estados terminais atualizam o deploy.
func (s *Server) agentEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateAgent(w, r); !ok {
		return
	}
	var req eventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "json inválido: "+err.Error())
		return
	}
	deployID, err := deploy.ParseUUID(req.DeployID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "deploy_id inválido")
		return
	}
	if err := s.svc.AddEvent(r.Context(), deployID, req.Stage, req.Detail); err != nil {
		log.Printf("erro ao gravar evento: %v", err)
		writeErr(w, http.StatusInternalServerError, "erro interno")
		return
	}
	switch req.Stage {
	case deploy.StateRunning:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateRunning)
	case deploy.StateDone:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateDone)
	case deploy.StateFailed:
		_ = s.svc.SetState(r.Context(), deployID, deploy.StateFailed)
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"stage": req.Stage})
}

func (s *Server) authenticateAgent(w http.ResponseWriter, r *http.Request) (store.GetAgentByTokenHashRow, bool) {
	token := bearer(r)
	if token == "" {
		writeErr(w, http.StatusUnauthorized, "Authorization: Bearer <agent-token> ausente")
		return store.GetAgentByTokenHashRow{}, false
	}
	agent, err := s.q.GetAgentByTokenHash(r.Context(), deploy.HashToken(token))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "token de agent inválido")
		return store.GetAgentByTokenHashRow{}, false
	}
	return agent, true
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
