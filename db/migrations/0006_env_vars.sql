-- +goose Up
-- Per-environment plain variables. Injected at deploy time into the
-- verto-managed Secret alongside the provisioned credentials; values may
-- reference %VERTO_*% placeholders (resolved on deploy).
CREATE TABLE environment_variables (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    key            text NOT NULL,
    value          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, key)
);

-- +goose Down
DROP TABLE environment_variables;
