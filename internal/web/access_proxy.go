package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// proxyCommandWait is how long the UI waits for the agent to wire the proxy.
// It is longer than the snapshot commands: the agent runs several kubectl
// calls and the answer decides whether the environment is really protected.
const proxyCommandWait = 25 * time.Second

const (
	proxyAuto   = "auto"
	proxyManual = "manual"
)

// enforceProxy asks the cluster's agent to put Verto Access in front of the
// environment's Ingress (enable) or take it off (disable) and waits for the
// answer. An error means the proxy state is unknown, never "protected".
func (h *Handler) enforceProxy(ctx context.Context, ws store.Workspace, app store.App, env store.Environment, enable bool, publicURL string) (agentrpc.ProxyAccessResult, error) {
	payload := agentrpc.ProxyAccessPayload{
		Namespace: env.Namespace,
		Ingress:   deploy.IngressName(app.Name, env.Name),
		Enabled:   enable,
	}
	if enable {
		addr, err := access.VerifyAddress(publicURL)
		if err != nil {
			return agentrpc.ProxyAccessResult{}, err
		}
		payload.VerifyAddress = addr
	}
	if !h.agentOnline(ctx, ws.Cluster) {
		return agentrpc.ProxyAccessResult{}, fmt.Errorf("the agent of cluster %q is offline, so Verto cannot wire Traefik there", ws.Cluster)
	}
	row, err := h.cmds.Enqueue(ctx, ws.Cluster, agentrpc.KindProxyAccess, payload)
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
		return agentrpc.ProxyAccessResult{}, fmt.Errorf("the agent of cluster %q did not answer in time", ws.Cluster)
	}
	var res agentrpc.ProxyAccessResult
	if err := agentrpc.DecodeResult(done, &res); err != nil {
		return agentrpc.ProxyAccessResult{}, err
	}
	return res, nil
}
