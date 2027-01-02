package provision

import (
	"context"
	"fmt"
)

// S3Creds holds provisioned S3 bucket credentials.
type S3Creds struct {
	AccessKeyID string
	Secret      string
}

// ensureS3 idempotently creates the environment's bucket and scoped key in
// Garage and grants the key read/write on that bucket only.
func (m *Manager) ensureS3(ctx context.Context, bucket, accessKey, secret string) (S3Creds, error) {
	return ensureS3WithClient(ctx, m.garage, bucket, accessKey, secret)
}

// EnsureGarageS3Direct idempotently provisions a Garage bucket and scoped key.
// Used by both the central (external/legacy) and the in-cluster agent.
func EnsureGarageS3Direct(ctx context.Context, adminURL, adminToken, bucket, accessKey, secret string) (S3Creds, error) {
	return ensureS3WithClient(ctx, newGarageClient(adminURL, adminToken), bucket, accessKey, secret)
}

func ensureS3WithClient(ctx context.Context, g *garageClient, bucket, accessKey, secret string) (S3Creds, error) {
	bucketID, err := g.ensureBucket(ctx, bucket)
	if err != nil {
		return S3Creds{}, fmt.Errorf("s3 bucket %q: %w", bucket, err)
	}
	keyID, keySecret, err := g.ensureKey(ctx, keyName(bucket), accessKey, secret)
	if err != nil {
		return S3Creds{}, fmt.Errorf("s3 key for %q: %w", bucket, err)
	}
	if err := g.allowBucketKey(ctx, bucketID, keyID); err != nil {
		return S3Creds{}, fmt.Errorf("s3 grant key on %q: %w", bucket, err)
	}
	return S3Creds{AccessKeyID: keyID, Secret: keySecret}, nil
}
