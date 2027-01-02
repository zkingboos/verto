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
RETURNING id, environment_id, workspace_id, provider, allowed_emails, app_id, aud, policy_id, created_at, updated_at, required_permission;

-- name: GetAccessPolicyForEnvironment :one
SELECT id, environment_id, workspace_id, provider, allowed_emails, app_id, aud, policy_id, created_at, updated_at, required_permission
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
