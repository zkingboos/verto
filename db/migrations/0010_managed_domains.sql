-- +goose Up
-- Pre-registered workspace base domains: wildcard (or bare) hosts the operator
-- has pointed at a cluster's ingress (manual DNS record or Cloudflare).
-- Workspace creation only accepts hosts from this registry, so every new
-- workspace is reachable before it exists.
CREATE TABLE managed_domains (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    host       text NOT NULL UNIQUE,
    cluster    text NOT NULL,
    provider   text NOT NULL DEFAULT 'manual',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT managed_domains_provider_check CHECK (provider IN ('manual', 'cloudflare'))
);

-- +goose Down
DROP TABLE managed_domains;
