-- +goose Up
-- A registered base domain is no longer bound to a single cluster: the same
-- domain can be used by workspaces in any cluster. The automatic hostname
-- carries the workspace's cluster (<app>-<env>-<cluster>.<domain>) so hosts
-- stay unique across clusters sharing the domain.
ALTER TABLE managed_domains DROP COLUMN cluster;

-- +goose Down
ALTER TABLE managed_domains ADD COLUMN cluster text NOT NULL DEFAULT '';
ALTER TABLE managed_domains ALTER COLUMN cluster DROP DEFAULT;
