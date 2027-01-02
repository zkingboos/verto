package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/instance"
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
	mw, err := access.BuildMiddleware(namespace, addr)
	if err != nil {
		return protection{Err: err}
	}
	return protection{Annotations: access.IngressAnnotations(namespace), Middleware: mw}
}
