-- Pre-registered workspace base domains (operator-managed DNS/Cloudflare
-- pointing at a cluster's ingress). Workspace creation only accepts these.

-- name: ListManagedDomains :many
SELECT id, host, cluster, provider, created_at
FROM managed_domains
ORDER BY created_at;

-- name: GetManagedDomainByHost :one
SELECT id, host, cluster, provider, created_at
FROM managed_domains WHERE host = $1;

-- name: CreateManagedDomain :one
INSERT INTO managed_domains (host, cluster, provider)
VALUES ($1, $2, $3)
RETURNING id, host, cluster, provider, created_at;

-- name: DeleteManagedDomain :exec
DELETE FROM managed_domains WHERE id = $1;
