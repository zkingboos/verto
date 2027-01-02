-- +goose Up
ALTER TABLE workspaces
    ADD COLUMN avatar_url text NOT NULL DEFAULT '',
    ADD COLUMN avatar_data bytea,
    ADD COLUMN avatar_content_type text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workspaces
    DROP COLUMN IF EXISTS avatar_content_type,
    DROP COLUMN IF EXISTS avatar_data,
    DROP COLUMN IF EXISTS avatar_url;
