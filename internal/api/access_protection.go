package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/store"
)

// protection is what a deploy must add so Traefik enforces Verto Access in
// front of the environment's Ingress.
type protection struct {
	Annotations map[string]string // for the Ingress
	Middleware  string            // Middleware manifest, "" when not needed
	Err         error             // Verto Access is on but cannot be enforced
}

// accessProtection decides, at deploy time, whether the generated Ingress
// must reference Verto's forwardAuth Middleware. It fails closed: an
// environment in Verto Access mode whose policy cannot be read, or whose
// verify address cannot be built, yields an error and the caller publishes no
// Ingress. Environments the owner opted out of ("manual" proxy mode) are left
// to their own proxy configuration.
func (s *Server) accessProtection(ctx context.Context, envID pgtype.UUID, namespace string) protection {
	pol, err := s.q.GetAccessPolicyForEnvironment(ctx, envID)
	if errors.Is(err, pgx.ErrNoRows) {
		return protection{}
	}
	if err != nil {
		return protection{Err: fmt.Errorf("read access policy: %w", err)}
	}
	if pol.Provider != access.ProviderVerto || pol.ProxyMode == "manual" {
		return protection{}
	}
	st, err := s.inst.Load(ctx)
	if err != nil {
		return protection{Err: fmt.Errorf("instance state: %w", err)}
	}
	if st.Gate != instance.GateLogin {
		return protection{Err: errors.New("Verto sign-in is not configured")}
	}
	addr, err := access.VerifyAddress(st.PublicURL)
	if err != nil {
		return protection{Err: err}
	}
	envHex := deploy.UUIDString(envID)
	mw, err := access.BuildMiddleware(namespace, envHex, addr, pol.ForceHttps)
	if err != nil {
		return protection{Err: err}
	}
	return protection{Annotations: access.IngressAnnotations(namespace, envHex), Middleware: mw}
}

// reconcileAccess runs when a deploy finishes, successfully or not. A deploy
// whose manifests were built before Verto Access was switched on (or whose
// repository manifests add another router) can leave an Ingress that is not
// protected even though the policy says it is. Re-asking the agent to wire the
// environment closes that gap and records the outcome, so the environment page
// shows "not protected" with the reason instead of staying silent.
func (s *Server) reconcileAccess(ctx context.Context, deployID pgtype.UUID) {
	d, err := s.q.GetDeploy(ctx, deployID)
	if err != nil {
		return
	}
	pol, err := s.q.GetAccessPolicyForEnvironment(ctx, d.EnvironmentID)
	if err != nil || pol.Provider != access.ProviderVerto || pol.ProxyMode == "manual" {
		return
	}
	fail := func(err error) {
		log.Printf("access reconcile for environment %s: %v", deploy.UUIDString(d.EnvironmentID), err)
		_ = s.q.SetAccessPolicyEnforcement(ctx, store.SetAccessPolicyEnforcementParams{
			EnvironmentID: d.EnvironmentID, EnforceError: trimError("could not verify protection after the deploy: " + err.Error()),
		})
	}
	st, err := s.inst.Load(ctx)
	if err != nil || st.Gate != instance.GateLogin {
		fail(errors.New("Verto sign-in is not configured"))
		return
	}
	cluster, payload, err := access.ProxyCommand(ctx, s.q, d.EnvironmentID, true, pol.ForceHttps, st.PublicURL)
	if err != nil {
		fail(err)
		return
	}
	if _, err := s.cmds.Enqueue(ctx, cluster, agentrpc.KindProxyAccess, payload); err != nil {
		fail(err)
	}
}

// recordProxyAccess stores what the agent reported for an enable command, so
// the environment page always says whether Traefik is really wired.
func (s *Server) recordProxyAccess(ctx context.Context, cmd store.AgentCommand) {
	if cmd.Kind != agentrpc.KindProxyAccess {
		return
	}
	var p agentrpc.ProxyAccessPayload
	if json.Unmarshal(cmd.Payload, &p) != nil || !p.Enabled {
		return
	}
	envID, err := deploy.ParseUUID(p.EnvironmentID)
	if err != nil {
		return
	}
	arg := store.SetAccessPolicyEnforcementParams{EnvironmentID: envID}
	var res agentrpc.ProxyAccessResult
	switch {
	case cmd.Status == agentrpc.StatusError:
		arg.EnforceError = trimError(cmd.Error)
	case agentrpc.DecodeResult(cmd, &res) == nil && res.Applied:
		arg.EnforcedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	if err := s.q.SetAccessPolicyEnforcement(ctx, arg); err != nil {
		log.Printf("record proxy access result: %v", err)
	}
}

func trimError(s string) string {
	if len(s) > 500 {
		return s[:500]
	}
	return s
}
