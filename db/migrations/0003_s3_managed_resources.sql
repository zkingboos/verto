-- +goose Up
-- Third managed resource kind (Garage/S3 bucket + scoped key); rename the
-- credential column to a generic name and store the access key id alongside.
ALTER TABLE managed_resources RENAME COLUMN password TO secret;
ALTER TABLE managed_resources ADD COLUMN access_key_id text NOT NULL DEFAULT '';
ALTER TABLE managed_resources DROP CONSTRAINT managed_resources_kind_check;
ALTER TABLE managed_resources ADD CONSTRAINT managed_resources_kind_check
    CHECK (kind IN ('postgres', 'redis', 's3'));

-- +goose Down
ALTER TABLE managed_resources DROP CONSTRAINT managed_resources_kind_check;
ALTER TABLE managed_resources ADD CONSTRAINT managed_resources_kind_check
    CHECK (kind IN ('postgres', 'redis'));
ALTER TABLE managed_resources DROP COLUMN access_key_id;
ALTER TABLE managed_resources RENAME COLUMN secret TO password;
