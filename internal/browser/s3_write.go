package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrS3TooLarge is returned by S3ReadObject when the object exceeds the limit.
var ErrS3TooLarge = errors.New("s3 object is larger than the allowed size")

// s3TransferHTTP has no overall timeout: whole-object transfers are bounded by
// the caller's context instead of the short limit used for previews.
var s3TransferHTTP = &http.Client{Transport: http.DefaultTransport}

// S3PutObject uploads body to bucket/key with a single signed PUT.
func S3PutObject(ctx context.Context, endpoint, region, accessKey, secret, bucket, key, contentType string, body []byte) error {
	resp, err := s3Transfer(ctx, http.MethodPut, endpoint, region, accessKey, secret, bucket, key, contentType, body)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// S3DeleteObject removes bucket/key. Deleting a missing object is a success.
func S3DeleteObject(ctx context.Context, endpoint, region, accessKey, secret, bucket, key string) error {
	resp, err := s3Transfer(ctx, http.MethodDelete, endpoint, region, accessKey, secret, bucket, key, "", nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// S3ObjectSize returns the size of bucket/key, failing when it does not exist.
func S3ObjectSize(ctx context.Context, endpoint, region, accessKey, secret, bucket, key string) (int64, error) {
	resp, err := s3Transfer(ctx, http.MethodHead, endpoint, region, accessKey, secret, bucket, key, "", nil)
	if err != nil {
		return 0, err
	}
	return resp.ContentLength, resp.Body.Close()
}

// S3ReadObject downloads the whole object, failing when it exceeds maxBytes.
func S3ReadObject(ctx context.Context, endpoint, region, accessKey, secret, bucket, key string, maxBytes int64) ([]byte, error) {
	resp, err := s3Transfer(ctx, http.MethodGet, endpoint, region, accessKey, secret, bucket, key, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("s3 GET: read: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrS3TooLarge
	}
	return data, nil
}

func s3Transfer(ctx context.Context, method, endpoint, region, accessKey, secret, bucket, key, contentType string, body []byte) (*http.Response, error) {
	u, err := s3URL(endpoint, bucket, key, url.Values{})
	if err != nil {
		return nil, err
	}
	req, err := s3SignedBodyRequestAt(ctx, method, u, region, accessKey, secret, body, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := s3TransferHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		if method == http.MethodDelete && resp.StatusCode == http.StatusNotFound {
			return &http.Response{Body: http.NoBody}, nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("s3 %s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}
