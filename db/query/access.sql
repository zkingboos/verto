-- Verto-native access (ForwardAuth) hostname resolution.

-- Candidate environments for a public hostname: those owning it as a custom
-- domain, plus every environment under a base domain the host belongs to. The
-- automatic hostname is derived in Go (deploy.EnvHostname), which makes the
-- final match.
-- name: ListAccessCandidatesForHost :many
SELECT e.id AS environment_id, e.name AS env_name,
       a.id AS app_id, a.name AS app_name,
       w.id AS workspace_id, w.base_domain, w.cluster,
       COALESCE(p.provider, 'public')::text AS provider,
       COALESCE(p.required_permission, 'project:read')::text AS required_permission,
       EXISTS (
           SELECT 1 FROM environment_domains d
           WHERE d.environment_id = e.id AND lower(d.host) = sqlc.arg(host)::text
       )::boolean AS custom_domain
FROM environments e
JOIN apps a ON a.id = e.app_id
JOIN workspaces w ON w.id = a.workspace_id
LEFT JOIN access_policies p ON p.environment_id = e.id
WHERE right(sqlc.arg(host)::text, length(regexp_replace(lower(w.base_domain), '^\*?\.', '')) + 1)
        = '.' || regexp_replace(lower(w.base_domain), '^\*?\.', '')
   OR EXISTS (
       SELECT 1 FROM environment_domains d
       WHERE d.environment_id = e.id AND lower(d.host) = sqlc.arg(host)::text
   );

-- Returns 0 rows when the ticket was already redeemed.
-- name: RedeemAccessTicket :execrows
INSERT INTO access_tickets_used (id, expires_at) VALUES ($1, $2)
ON CONFLICT (id) DO NOTHING;

-- name: DeleteExpiredAccessTickets :exec
DELETE FROM access_tickets_used WHERE expires_at < now();
