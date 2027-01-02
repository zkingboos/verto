package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
)

// proxyCommandWait is how long the UI waits for the agent to wire the proxy.
// It is longer than the snapshot commands: the agent runs several kubectl
// calls and the answer decides whether the environment is really protected.
const proxyCommandWait = 25 * time.Second

const (
	proxyAuto   = "auto"
	proxyManual = "manual"
)

// errProxyTimeout means the agent did not answer in time. The command stays
// queued and may still run later, so the state of the proxy is unknown.
var errProxyTimeout = errors.New("the agent did not answer in time; the request stays queued and may still be applied, check the environment page")

// enforceProxy asks the environment's cluster agent to put Verto Access in
// front of the environment's Ingress (enable) or take it off (disable) and
// waits for the answer. An error means the proxy state is unknown, never
// "protected".
func (h *Handler) enforceProxy(ctx context.Context, envID pgtype.UUID, enable, forceHTTPS bool, publicURL string) (agentrpc.ProxyAccessResult, error) {
	cluster, payload, err := access.ProxyCommand(ctx, h.q, envID, enable, forceHTTPS, publicURL)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	if !h.agentOnline(ctx, cluster) {
		return agentrpc.ProxyAccessResult{}, fmt.Errorf("the agent of cluster %q is offline, so Verto cannot wire Traefik there", cluster)
	}
	row, err := h.cmds.Enqueue(ctx, cluster, agentrpc.KindProxyAccess, payload)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	done, err := h.cmds.Wait(ctx, row.ID, proxyCommandWait)
	if err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	switch done.Status {
	case agentrpc.StatusDone:
	case agentrpc.StatusError:
		return agentrpc.ProxyAccessResult{}, errors.New(done.Error)
	default:
		return agentrpc.ProxyAccessResult{}, errProxyTimeout
	}
	var res agentrpc.ProxyAccessResult
	if err := agentrpc.DecodeResult(done, &res); err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	return res, nil
}
