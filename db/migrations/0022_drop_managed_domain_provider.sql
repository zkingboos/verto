-- +goose Up
-- The provider column was only a label (manual / cloudflare); Verto never
-- acted on it, so it is removed from the domains registry.
ALTER TABLE managed_domains DROP CONSTRAINT managed_domains_provider_check;
ALTER TABLE managed_domains DROP COLUMN provider;

-- +goose Down
ALTER TABLE managed_domains ADD COLUMN provider text NOT NULL DEFAULT 'manual';
ALTER TABLE managed_domains ADD CONSTRAINT managed_domains_provider_check CHECK (provider IN ('manual', 'cloudflare'));
