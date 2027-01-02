-- +goose Up
-- Opt-in "one logical database per environment" Redis/Valkey isolation.
-- redis_isolation is per environment: existing rows stay 'prefix' (key prefix
-- ACL in database 0) until explicitly switched. In 'database' mode the user is
-- bound to logical database redis_db with the Valkey 9.1 ACL rule db=<id>.
-- redis_server identifies the server the index belongs to ('central' for the
-- central admin Redis, otherwise the service provider id) so an index is
-- unique per server; it is kept even if the provider row is deleted.
ALTER TABLE managed_resources
    ADD COLUMN redis_isolation text NOT NULL DEFAULT 'prefix',
    ADD COLUMN redis_db integer,
    ADD COLUMN redis_server text NOT NULL DEFAULT '';

ALTER TABLE managed_resources
    ADD CONSTRAINT managed_resources_redis_isolation_check
        CHECK (redis_isolation IN ('prefix', 'database')),
    ADD CONSTRAINT managed_resources_redis_db_check
        CHECK (redis_db IS NULL OR (redis_isolation = 'database' AND redis_db >= 1));

CREATE UNIQUE INDEX managed_resources_redis_db_unique
    ON managed_resources (redis_server, redis_db)
    WHERE redis_db IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS managed_resources_redis_db_unique;
ALTER TABLE managed_resources
    DROP CONSTRAINT IF EXISTS managed_resources_redis_db_check,
    DROP CONSTRAINT IF EXISTS managed_resources_redis_isolation_check,
    DROP COLUMN IF EXISTS redis_server,
    DROP COLUMN IF EXISTS redis_db,
    DROP COLUMN IF EXISTS redis_isolation;
