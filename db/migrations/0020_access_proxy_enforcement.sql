-- +goose Up
-- Verto Access can wire the cluster's Traefik by itself: the agent creates the
-- forwardAuth Middleware and attaches it to the Ingress Verto generates.
-- proxy_mode 'manual' opts an environment out (nginx, or an Ingress Verto does
-- not manage); enforced_at is when the agent last confirmed the wiring and
-- enforce_error why it could not (the environment is then NOT protected);
-- force_https is for TLS that ends before Traefik, so the return URL and the
-- access cookie stay https/Secure.
ALTER TABLE access_policies
    ADD COLUMN proxy_mode  text NOT NULL DEFAULT 'auto',
    ADD COLUMN enforced_at timestamptz,
    ADD COLUMN enforce_error text NOT NULL DEFAULT '',
    ADD COLUMN force_https boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT access_policies_proxy_mode_check CHECK (proxy_mode IN ('auto', 'manual'));

-- The agent gets a command to wire Traefik for an environment.
ALTER TABLE agent_commands DROP CONSTRAINT agent_commands_kind_check;
ALTER TABLE agent_commands ADD CONSTRAINT agent_commands_kind_check
    CHECK (kind IN ('health', 'logs', 'cluster', 'secrets', 'provision', 'deprovision', 'sync_registry_secret', 'proxy_access'));

-- +goose Down
DELETE FROM agent_commands WHERE kind = 'proxy_access';
ALTER TABLE agent_commands DROP CONSTRAINT agent_commands_kind_check;
ALTER TABLE agent_commands ADD CONSTRAINT agent_commands_kind_check
    CHECK (kind IN ('health', 'logs', 'cluster', 'secrets', 'provision', 'deprovision', 'sync_registry_secret'));
ALTER TABLE access_policies
    DROP CONSTRAINT access_policies_proxy_mode_check,
    DROP COLUMN force_https,
    DROP COLUMN enforce_error,
    DROP COLUMN enforced_at,
    DROP COLUMN proxy_mode;
