-- Users, first-admin bootstrap and account administration.

-- Serializes bootstrap, invitation acceptance and super-admin changes across
-- every central replica until the surrounding transaction ends.
-- name: LockUserAdministration :exec
SELECT pg_advisory_xact_lock(hashtext('verto.user_administration'));

-- name: UpsertUser :one
INSERT INTO users (github_id, login, avatar_url, last_login_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (github_id) DO UPDATE
SET login = EXCLUDED.login,
    avatar_url = EXCLUDED.avatar_url,
    last_login_at = now(),
    updated_at = now()
RETURNING id, github_id, login, created_at, updated_at, avatar_url, is_super_admin, status, last_login_at;

-- name: GetUserByGitHubID :one
SELECT id, github_id, login, created_at, updated_at, avatar_url, is_super_admin, status, last_login_at
FROM users
WHERE github_id = $1;

-- name: GetUserByID :one
SELECT id, github_id, login, created_at, updated_at, avatar_url, is_super_admin, status, last_login_at
FROM users
WHERE id = $1;

-- name: GetUserByLogin :one
SELECT id, github_id, login, created_at, updated_at, avatar_url, is_super_admin, status, last_login_at
FROM users
WHERE lower(login) = lower(sqlc.arg(login)::text)
LIMIT 1;

-- name: ListUsers :many
SELECT id, github_id, login, created_at, updated_at, avatar_url, is_super_admin, status, last_login_at
FROM users
ORDER BY is_super_admin DESC, lower(login);

-- name: HasSuperAdmin :one
SELECT EXISTS (SELECT 1 FROM users WHERE is_super_admin)::boolean AS has_super_admin;

-- name: CountOtherActiveSuperAdmins :one
SELECT count(*) FROM users WHERE is_super_admin AND status = 'active' AND id <> $1;

-- name: SetUserSuperAdmin :exec
UPDATE users SET is_super_admin = $2, updated_at = now() WHERE id = $1;

-- name: SetUserStatus :exec
UPDATE users SET status = $2, updated_at = now() WHERE id = $1;

-- Whether the instance already holds operator data (an installation that
-- predates onboarding rather than a fresh one).
-- name: HasInstanceData :one
SELECT (EXISTS (SELECT 1 FROM workspaces) OR EXISTS (SELECT 1 FROM agents))::boolean AS has_data;
