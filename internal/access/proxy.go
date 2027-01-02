package access

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// ProxyCommand builds the agent command that wires (enable) or unwires Verto
// Access for one environment, from database state only. It returns the
// cluster the command must be queued for.
func ProxyCommand(ctx context.Context, q *store.Queries, envID pgtype.UUID, enable, forceHTTPS bool, publicURL string) (cluster string, p agentrpc.ProxyAccessPayload, err error) {
	row, err := q.GetEnvironmentProxyContext(ctx, envID)
	if err != nil {
		return "", p, fmt.Errorf("load environment: %w", err)
	}
	p = agentrpc.ProxyAccessPayload{
		EnvironmentID: deploy.UUIDString(envID),
		Namespace:     row.Namespace,
		Ingress:       deploy.IngressName(row.AppName, row.EnvName),
		Enabled:       enable,
		ForceHTTPS:    forceHTTPS,
	}
	if !enable {
		return row.Cluster, p, nil
	}
	if p.VerifyAddress, err = VerifyAddress(publicURL); err != nil {
		return "", p, err
	}
	p.Hosts = []string{strings.ToLower(deploy.EnvHostname(row.BaseDomain, row.AppName, row.EnvName, row.Cluster))}
	domains, err := q.ListEnvironmentDomainsForEnvironment(ctx, envID)
	if err != nil {
		return "", p, fmt.Errorf("list domains: %w", err)
	}
	for _, d := range domains {
		p.Hosts = append(p.Hosts, strings.ToLower(d.Host))
	}
	return row.Cluster, p, nil
}
