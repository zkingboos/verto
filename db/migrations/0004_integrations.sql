-- +goose Up
-- Per-environment access policies (Cloudflare Access) and integration values
-- provisioned automatically (GlitchTip DSN).
CREATE TABLE access_policies (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL UNIQUE REFERENCES environments(id) ON DELETE CASCADE,
    provider       text NOT NULL,
    allowed_emails text NOT NULL DEFAULT '',
    app_id         text NOT NULL DEFAULT '',
    aud            text NOT NULL DEFAULT '',
    policy_id      text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT access_policies_provider_check
        CHECK (provider IN ('public', 'otp', 'github', 'google'))
);

CREATE TABLE environment_integrations (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    kind           text NOT NULL,
    external_id    text NOT NULL DEFAULT '',
    value          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, kind),
    CONSTRAINT environment_integrations_kind_check CHECK (kind IN ('glitchtip'))
);

-- +goose Down
DROP TABLE environment_integrations;
DROP TABLE access_policies;
