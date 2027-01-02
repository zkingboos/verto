-- +goose Up
-- Central-wide integration settings (Cloudflare Access, GlitchTip,
-- VictoriaMetrics), configurable interactively in the UI. Values here take
-- precedence over the bootstrap environment variables.
CREATE TABLE central_settings (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE central_settings;
