-- name: UpsertUser :one
INSERT INTO users (github_id, login)
VALUES ($1, $2)
ON CONFLICT (github_id) DO UPDATE
SET login = EXCLUDED.login,
    updated_at = now()
RETURNING id, github_id, login, created_at, updated_at;

-- name: GetUserByGitHubID :one
SELECT id, github_id, login, created_at, updated_at
FROM users
WHERE github_id = $1;
