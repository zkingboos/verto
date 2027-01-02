package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/deploy"
)

// POST /api/agent/commands/claim — long-poll: holds until a RPC command
// (health, logs, cluster snapshot, secrets, provisioning, proxy wiring) is queued for the agent's
// cluster, or PollHold expires.
func (s *Server) agentCommandClaim(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.authenticateAgent(w, r)
	if !ok {
		return
	}
	var req pollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.Cluster != agent.Cluster {
		writeErr(w, http.StatusForbidden, "cluster does not match the agent token")
		return
	}
	if err := s.q.TouchAgent(r.Context(), agent.Cluster); err != nil {
		log.Printf("touch agent error: %v", err)
	}
	deadline := time.Now().Add(s.cfg.PollHold)
	for {
		row, err := s.cmds.Claim(r.Context(), agent.Cluster)
		switch {
		case err == nil:
			payload := json.RawMessage(row.Payload)
			if len(payload) == 0 {
				payload = json.RawMessage(`{}`)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"id":      deploy.UUIDString(row.ID),
				"kind":    row.Kind,
				"payload": payload,
			})
			return
		case errors.Is(err, agentrpc.ErrNoCommand):
			// queue empty: hold until the deadline and return 204.
		default:
			log.Printf("claim command error: %v", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		if time.Now().After(deadline) {
			audit.Skip(r.Context()) // idle long-poll: nothing was claimed
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			audit.Skip(r.Context())
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type commandResultRequest struct {
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

// POST /api/agent/commands/{id}/result — the agent posts a command's result
// (or error). Only the agent of the command's cluster may complete it.
func (s *Server) agentCommandResult(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.authenticateAgent(w, r)
	if !ok {
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid command id")
		return
	}
	cmd, err := s.cmds.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "command not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if cmd.Cluster != agent.Cluster {
		writeErr(w, http.StatusForbidden, "command belongs to another cluster")
		return
	}
	var req commandResultRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	result := []byte(req.Result)
	if len(result) == 0 {
		result = []byte("null")
	}
	row, err := s.cmds.Complete(r.Context(), id, result, req.Error)
	if err != nil {
		log.Printf("complete command %s error: %v", deploy.UUIDString(id), err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.recordProxyAccess(r.Context(), row)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":     deploy.UUIDString(row.ID),
		"status": row.Status,
	})
}
