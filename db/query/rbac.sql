-- Scoped permission grants and GitHub-username invitations.

-- workspace_ref is the workspace a grant lives in, also for project grants.
-- name: ListGrantsForUser :many
SELECT g.id, g.permission, g.scope, g.workspace_id, g.app_id,
       COALESCE(g.workspace_id, a.workspace_id)::uuid AS workspace_ref
FROM permission_grants g
LEFT JOIN apps a ON a.id = g.app_id
WHERE g.user_id = $1;

-- name: ListAllGrants :many
SELECT g.id, g.user_id, g.invitation_id, g.permission, g.scope, g.workspace_id, g.app_id,
       a.workspace_id AS app_workspace_id
FROM permission_grants g
LEFT JOIN apps a ON a.id = g.app_id
ORDER BY g.scope, g.permission;

-- name: CreateGrant :exec
INSERT INTO permission_grants (user_id, invitation_id, permission, scope, workspace_id, app_id, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: DeleteGrant :exec
DELETE FROM permission_grants WHERE id = $1;

-- name: TransferInvitationGrants :exec
UPDATE permission_grants
SET user_id = sqlc.arg(user_id)::uuid, invitation_id = NULL
WHERE invitation_id = sqlc.arg(invitation_id)::uuid;

-- name: CreateInvitation :one
INSERT INTO user_invitations (login, github_id, avatar_url, invited_by)
VALUES ($1, $2, $3, $4)
RETURNING id, login, github_id, avatar_url, status, invited_by, accepted_by, created_at, accepted_at;

-- An invitation pinned to a GitHub account id only matches that account, so a
-- recycled username cannot claim it.
-- name: FindPendingInvitation :one
SELECT id, login, github_id, avatar_url, status, invited_by, accepted_by, created_at, accepted_at
FROM user_invitations
WHERE status = 'pending'
  AND ((github_id IS NOT NULL AND github_id = sqlc.arg(github_id)::bigint)
       OR (github_id IS NULL AND lower(login) = lower(sqlc.arg(login)::text)))
ORDER BY created_at
LIMIT 1;

-- name: GetInvitation :one
SELECT id, login, github_id, avatar_url, status, invited_by, accepted_by, created_at, accepted_at
FROM user_invitations WHERE id = $1;

-- name: ListPendingInvitations :many
SELECT id, login, github_id, avatar_url, status, invited_by, accepted_by, created_at, accepted_at
FROM user_invitations
WHERE status = 'pending'
ORDER BY created_at DESC;

-- name: AcceptInvitation :exec
UPDATE user_invitations
SET status = 'accepted', accepted_by = $2, accepted_at = now()
WHERE id = $1 AND status = 'pending';

-- name: RevokeInvitation :exec
UPDATE user_invitations SET status = 'revoked' WHERE id = $1 AND status = 'pending';

-- Every workspace and project, for the permission editor's scope picker.
-- name: ListScopeTargets :many
SELECT w.id AS workspace_id, w.name AS workspace_name, a.id AS app_id, a.name AS app_name
FROM workspaces w
LEFT JOIN apps a ON a.workspace_id = w.id
ORDER BY w.name, a.name;

-- name: GetDeployScope :one
SELECT app_id, workspace_id FROM deploys WHERE id = $1;
