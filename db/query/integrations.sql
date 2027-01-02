-- name: UpsertAccessPolicy :one
INSERT INTO access_policies (environment_id, provider, allowed_emails, app_id, aud, policy_id, required_permission)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (environment_id) DO UPDATE
SET provider = EXCLUDED.provider,
    allowed_emails = EXCLUDED.allowed_emails,
    app_id = EXCLUDED.app_id,
    aud = EXCLUDED.aud,
    policy_id = EXCLUDED.policy_id,
    required_permission = EXCLUDED.required_permission,
    updated_at = now()
RETURNING id, environment_id, workspace_id, provider, allowed_emails, app_id, aud, policy_id, created_at, updated_at, required_permission, proxy_mode, enforced_at, enforce_error, force_https;

-- name: SetAccessPolicyProxy :one
-- Records how the proxy is wired for an environment (agent-managed or manual),
-- whether TLS ends before Traefik, and when the agent last confirmed it.
UPDATE access_policies
SET proxy_mode = $2, force_https = $3, enforced_at = $4, enforce_error = $5, updated_at = now()
WHERE environment_id = $1
RETURNING id, environment_id, workspace_id, provider, allowed_emails, app_id, aud, policy_id, created_at, updated_at, required_permission, proxy_mode, enforced_at, enforce_error, force_https;

-- name: SetAccessPolicyEnforcement :exec
-- What the agent reported for an enable command: confirmed (error empty) or
-- why the environment is not protected.
UPDATE access_policies
SET enforced_at = $2, enforce_error = $3, updated_at = now()
WHERE environment_id = $1 AND provider = 'verto_access' AND proxy_mode = 'auto';

-- name: GetAccessPolicyForEnvironment :one
SELECT id, environment_id, workspace_id, provider, allowed_emails, app_id, aud, policy_id, created_at, updated_at, required_permission, proxy_mode, enforced_at, enforce_error, force_https
FROM access_policies WHERE environment_id = $1;

-- name: UpsertEnvironmentIntegration :one
INSERT INTO environment_integrations (environment_id, kind, external_id, value)
VALUES ($1, $2, $3, $4)
ON CONFLICT (environment_id, kind) DO UPDATE
SET external_id = EXCLUDED.external_id,
    value = EXCLUDED.value
RETURNING id, environment_id, workspace_id, kind, external_id, value, created_at;

-- name: GetEnvironmentIntegration :one
SELECT id, environment_id, workspace_id, kind, external_id, value, created_at
FROM environment_integrations WHERE environment_id = $1 AND kind = $2;

-- name: ListEnvironmentIntegrationsForEnvironment :many
SELECT id, environment_id, workspace_id, kind, external_id, value, created_at
FROM environment_integrations WHERE environment_id = $1 ORDER BY kind;
