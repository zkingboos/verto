-- +goose Up
ALTER TABLE environments
    ADD COLUMN branch text NOT NULL DEFAULT '',
    ADD COLUMN image_template text NOT NULL DEFAULT '';

-- Enforce uniqueness of non-empty branch bindings per app so (app, branch)
-- resolves deterministically during branch-based OIDC deploys.
CREATE UNIQUE INDEX environments_app_branch_unique_idx
    ON environments (app_id, lower(branch))
    WHERE branch <> '';

-- +goose Down
DROP INDEX IF EXISTS environments_app_branch_unique_idx;
ALTER TABLE environments
    DROP COLUMN IF EXISTS image_template,
    DROP COLUMN IF EXISTS branch;
