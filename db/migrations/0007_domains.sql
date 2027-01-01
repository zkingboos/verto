-- +goose Up
-- Custom per-environment domains (host + path) routed by the Ingress the
-- central generates at deploy time. The automatic wildcard hostname
-- (<app>-<env>.<workspace base domain>) is derived, not stored.
CREATE TABLE environment_domains (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    host           text NOT NULL,
    path           text NOT NULL DEFAULT '/',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, host, path)
);

-- +goose Down
DROP TABLE environment_domains;
