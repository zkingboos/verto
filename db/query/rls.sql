-- Transaction-local RLS scope helpers (infrastructure GUC, not domain SQL).
-- verto_current_workspace() in migration 0009 reads this setting; policies
-- fail closed while it is empty.

-- name: SetWorkspaceScope :one
SELECT set_config('verto.workspace_id', sqlc.arg(workspace_id)::uuid::text, true) AS scope;

-- name: CurrentWorkspaceScope :one
SELECT COALESCE(NULLIF(current_setting('verto.workspace_id', true), ''), '')::text AS scope;
