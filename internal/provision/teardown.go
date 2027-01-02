package provision

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/zkingboos/verto/internal/store"
)

// Teardown removes the provisioned data for an environment: Postgres database
// and role (after a prior pg_dump backup), Redis ACL user, and Garage/S3
// bucket + scoped key. It is idempotent (missing resources are ignored) and
// keeps going across kinds, joining all failures.
func (m *Manager) Teardown(ctx context.Context, resources []store.ManagedResource) error {
	byKind := map[string]store.ManagedResource{}
	for _, r := range resources {
		byKind[r.Kind] = r
	}
	var errs []error
	if r, ok := byKind["postgres"]; ok {
		if err := m.backupPostgres(ctx, r.Name); err != nil {
			errs = append(errs, err)
		} else if err := m.dropPostgres(ctx, r.Name); err != nil {
			errs = append(errs, err)
		}
	}
	if r, ok := byKind["redis"]; ok {
		if err := m.dropRedis(ctx, r.Name, redisDBOf(r)); err != nil {
			errs = append(errs, err)
		}
	}
	if r, ok := byKind["s3"]; ok {
		if err := m.deleteS3(ctx, r.Name, r.AccessKeyID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// BackupPath returns the path a backup of the environment database is written
// to (deterministic directory + UTC timestamp).
func (m *Manager) backupPath(name string) string {
	ts := time.Now().UTC().Format("20060102T150405Z")
	return filepath.Join(m.cfg.BackupDir, name+"-"+ts+".dump")
}

// backupPostgres writes a pg_dump custom-format backup of the environment's
// database before it is dropped. Any failure aborts the Postgres teardown so
// the data is never destroyed without its backup.
func (m *Manager) backupPostgres(ctx context.Context, name string) error {
	if m.pgAdmin == "" {
		return nil
	}
	u, err := url.Parse(m.pgAdmin)
	if err != nil || u.Scheme == "" {
		return fmt.Errorf("postgres backup %q: invalid admin DSN", name)
	}
	u.Path = "/" + name
	if err := os.MkdirAll(m.cfg.BackupDir, 0o750); err != nil {
		return fmt.Errorf("postgres backup %q: create dir: %w", name, err)
	}
	path := m.backupPath(name)
	cmd := exec.CommandContext(ctx, "pg_dump", "--format=custom", "--no-owner", "--file", path, "--dbname", u.String())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("postgres backup %q failed (pg_dump required): %w: %s", name, err, truncateOutput(out))
	}
	return nil
}

func truncateOutput(b []byte) string {
	s := string(b)
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

// dropPostgres terminates remaining connections and drops the environment's
// database then role (IF EXISTS, idempotent).
func (m *Manager) dropPostgres(ctx context.Context, name string) error {
	return DropPostgresDirect(ctx, m.pgAdmin, name)
}

// DropPostgresDirect terminates connections and drops the database and role.
func DropPostgresDirect(ctx context.Context, adminDSN, name string) error {
	if err := ValidatePostgresIdentifier(name); err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect postgres admin: %w", err)
	}
	defer conn.Close(ctx)
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(ctx,
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name); err != nil {
		return fmt.Errorf("terminate connections to %q: %w", name, err)
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", ident)); err != nil {
		return fmt.Errorf("drop database %q: %w", name, err)
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf("DROP ROLE IF EXISTS %s", ident)); err != nil {
		return fmt.Errorf("drop role %q: %w", name, err)
	}
	return nil
}

// dropRedis deletes the environment's Redis ACL user (idempotent). A
// database-mode environment's logical database is flushed too so the index can
// be handed to another environment.
func (m *Manager) dropRedis(ctx context.Context, name string, db int) error {
	return DropRedisUser(ctx, m.redisAdmin, name, db)
}

// DropRedisDirect deletes a prefix-mode Redis ACL user on adminAddr.
func DropRedisDirect(ctx context.Context, adminAddr, name string) error {
	return DropRedisUser(ctx, adminAddr, name, 0)
}

// DropRedisUser deletes the ACL user on adminAddr. When db >= 1 (database
// mode) it deletes the user first, so nothing can write any more, then
// flushes that logical database. The flush is what frees the index: without
// it the next environment given this index would inherit the data.
func DropRedisUser(ctx context.Context, adminAddr, name string, db int) error {
	if err := ValidateRedisACLName(name); err != nil {
		return err
	}
	opts, err := redisOptionsFromAddr(adminAddr)
	if err != nil {
		return fmt.Errorf("parse redis admin url: %w", err)
	}
	if err := checkRedisUserReserved(name, opts.Username); err != nil {
		return err
	}
	opts.DB = 0
	client := redis.NewClient(opts)
	defer client.Close()
	if err := client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("connect redis admin: %w", err)
	}
	spec := RedisSpec{Isolation: RedisIsolationPrefix, Prefix: name + ":"}
	if db >= 1 {
		spec.Isolation = RedisIsolationDatabase
		spec.DB = db
	}
	if err := redisUserOwnedByVerto(ctx, client, name, spec); err != nil {
		return err
	}
	if err := client.ACLDelUser(ctx, name).Err(); err != nil {
		return fmt.Errorf("acl deluser %q: %w", name, err)
	}
	if db >= 1 {
		return FlushRedisDatabase(ctx, adminAddr, db)
	}
	return nil
}

// FlushRedisDatabase empties one logical database (never database 0).
func FlushRedisDatabase(ctx context.Context, adminAddr string, db int) error {
	if db < 1 {
		return errors.New("refusing to flush database 0")
	}
	opts, err := redisOptionsFromAddr(adminAddr)
	if err != nil {
		return fmt.Errorf("parse redis admin url: %w", err)
	}
	opts.DB = db
	client := redis.NewClient(opts)
	defer client.Close()
	if err := client.FlushDB(ctx).Err(); err != nil {
		return fmt.Errorf("flush redis database %d: %w", db, err)
	}
	return nil
}

// deleteS3 removes the environment's Garage bucket and its scoped key
// (idempotent: missing bucket/key are ignored).
func (m *Manager) deleteS3(ctx context.Context, bucket, accessKey string) error {
	return deleteS3WithClient(ctx, m.garage, bucket, accessKey)
}

// DeleteGarageS3Direct removes a Garage bucket and its scoped key.
func DeleteGarageS3Direct(ctx context.Context, adminURL, adminToken, bucket, accessKey string) error {
	return deleteS3WithClient(ctx, newGarageClient(adminURL, adminToken), bucket, accessKey)
}

func deleteS3WithClient(ctx context.Context, g *garageClient, bucket, accessKey string) error {
	var errs []error
	if err := g.deleteBucket(ctx, bucket); err != nil {
		errs = append(errs, fmt.Errorf("s3 delete bucket %q: %w", bucket, err))
	}
	if err := g.deleteKey(ctx, accessKey); err != nil {
		errs = append(errs, fmt.Errorf("s3 delete key %q: %w", accessKey, err))
	}
	return errors.Join(errs...)
}
