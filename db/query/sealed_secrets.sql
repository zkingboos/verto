-- name: ListSealedSecretRepos :many
SELECT environment_id, workspace_id, repo, added_by, created_at
FROM sealed_secret_repos
WHERE environment_id = $1
ORDER BY repo;

-- name: AddSealedSecretRepo :exec
INSERT INTO sealed_secret_repos (environment_id, repo, added_by)
VALUES ($1, $2, $3)
ON CONFLICT (environment_id, repo) DO NOTHING;

-- name: DeleteSealedSecretRepo :exec
DELETE FROM sealed_secret_repos
WHERE environment_id = $1 AND repo = $2;

-- name: CreateSealedSecretChange :one
INSERT INTO sealed_secret_changes (
    environment_id, secret_name, key_name, operation, repo, base_branch, branch,
    pr_number, pr_url, files, ciphertext_sha256, actor
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: ListSealedSecretChangesForEnvironment :many
SELECT * FROM sealed_secret_changes
WHERE environment_id = $1
ORDER BY created_at DESC
LIMIT $2;

-- name: GetSealedSecretChange :one
SELECT * FROM sealed_secret_changes
WHERE id = $1 AND environment_id = $2;

-- name: UpdateSealedSecretChangeState :one
UPDATE sealed_secret_changes
SET state = $3,
    merged_at = $4,
    checked_at = now()
WHERE id = $1 AND environment_id = $2
RETURNING *;

-- name: MarkSealedSecretChangeApplied :exec
UPDATE sealed_secret_changes
SET applied_at = COALESCE(applied_at, now())
WHERE id = $1 AND environment_id = $2;
