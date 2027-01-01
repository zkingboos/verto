package provision

import (
	"context"
	"fmt"
)

type s3Creds struct {
	accessKeyID string
	secret      string
}

// ensureS3 idempotently creates the environment's bucket and scoped key in
// Garage and grants the key read/write on that bucket only.
func (m *Manager) ensureS3(ctx context.Context, bucket, accessKey, secret string) (s3Creds, error) {
	bucketID, err := m.garage.ensureBucket(ctx, bucket)
	if err != nil {
		return s3Creds{}, fmt.Errorf("s3 bucket %q: %w", bucket, err)
	}
	keyID, keySecret, err := m.garage.ensureKey(ctx, keyName(bucket), accessKey, secret)
	if err != nil {
		return s3Creds{}, fmt.Errorf("s3 key for %q: %w", bucket, err)
	}
	if err := m.garage.allowBucketKey(ctx, bucketID, keyID); err != nil {
		return s3Creds{}, fmt.Errorf("s3 grant key on %q: %w", bucket, err)
	}
	return s3Creds{accessKeyID: keyID, secret: keySecret}, nil
}
