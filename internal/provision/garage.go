package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// garageClient is a minimal Garage Admin API v2 client (the endpoints needed
// to provision environment buckets and scoped keys).
type garageClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newGarageClient(rawURL, token string) *garageClient {
	return &garageClient{
		baseURL: strings.TrimRight(withScheme(rawURL), "/"),
		token:   token,
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

type garageAPIError struct {
	Status int
	Method string
	Path   string
	Body   string
}

func (e *garageAPIError) Error() string {
	return fmt.Sprintf("garage %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (c *garageClient) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("garage %s %s: encode request: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("garage %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("garage %s %s: read response: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &garageAPIError{Status: resp.StatusCode, Method: method, Path: path, Body: strings.TrimSpace(string(data))}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("garage %s %s: decode response: %w", method, path, err)
		}
	}
	return nil
}

func isGarageNotFound(err error) bool {
	var apiErr *garageAPIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

type garageBucketInfo struct {
	ID            string   `json:"id"`
	GlobalAliases []string `json:"globalAliases"`
}

type garageKeyInfo struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	Name            string `json:"name"`
}

type garageKeyListItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ensureBucket returns the id of the bucket with the given global alias,
// creating it when missing.
func (c *garageClient) ensureBucket(ctx context.Context, alias string) (string, error) {
	var buckets []garageBucketInfo
	if err := c.do(ctx, http.MethodGet, "/v2/ListBuckets", nil, nil, &buckets); err != nil {
		return "", err
	}
	for _, b := range buckets {
		for _, a := range b.GlobalAliases {
			if a == alias {
				return b.ID, nil
			}
		}
	}

	var created garageBucketInfo
	err := c.do(ctx, http.MethodPost, "/v2/CreateBucket", nil, map[string]string{"globalAlias": alias}, &created)
	if err != nil {
		// another call may have created it concurrently: re-list before failing.
		var again []garageBucketInfo
		if lerr := c.do(ctx, http.MethodGet, "/v2/ListBuckets", nil, nil, &again); lerr == nil {
			for _, b := range again {
				for _, a := range b.GlobalAliases {
					if a == alias {
						return b.ID, nil
					}
				}
			}
		}
		return "", fmt.Errorf("create bucket %q: %w", alias, err)
	}
	if created.ID == "" {
		return "", fmt.Errorf("create bucket %q: empty id in response", alias)
	}
	return created.ID, nil
}

func (c *garageClient) getKeyInfo(ctx context.Context, id string) (*garageKeyInfo, error) {
	var out garageKeyInfo
	q := url.Values{"id": {id}, "showSecretKey": {"true"}}
	if err := c.do(ctx, http.MethodGet, "/v2/GetKeyInfo", q, nil, &out); err != nil {
		if isGarageNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if out.AccessKeyID == "" || out.SecretAccessKey == "" {
		return nil, nil
	}
	return &out, nil
}

// ensureKey returns the credentials for the environment's access key. It
// reuses the stored key when it still exists, then a key with the same
// deterministic name, and creates one otherwise.
func (c *garageClient) ensureKey(ctx context.Context, name, preferredID, preferredSecret string) (string, string, error) {
	var keys []garageKeyListItem
	if err := c.do(ctx, http.MethodGet, "/v2/ListKeys", nil, nil, &keys); err != nil {
		return "", "", err
	}
	hasID := func(id string) bool {
		for _, k := range keys {
			if k.ID == id {
				return true
			}
		}
		return false
	}
	if preferredID != "" && hasID(preferredID) {
		if preferredSecret != "" {
			return preferredID, preferredSecret, nil
		}
		info, err := c.getKeyInfo(ctx, preferredID)
		if err != nil {
			return "", "", err
		}
		if info != nil {
			return info.AccessKeyID, info.SecretAccessKey, nil
		}
	}
	for _, k := range keys {
		if k.Name == name {
			info, err := c.getKeyInfo(ctx, k.ID)
			if err != nil {
				return "", "", err
			}
			if info != nil {
				return info.AccessKeyID, info.SecretAccessKey, nil
			}
		}
	}

	var created garageKeyInfo
	if err := c.do(ctx, http.MethodPost, "/v2/CreateKey", nil, map[string]string{"name": name}, &created); err != nil {
		return "", "", fmt.Errorf("create key %q: %w", name, err)
	}
	if created.AccessKeyID == "" || created.SecretAccessKey == "" {
		return "", "", fmt.Errorf("create key %q: empty credentials in response", name)
	}
	return created.AccessKeyID, created.SecretAccessKey, nil
}

// allowBucketKey grants read/write (not owner) on the bucket to the key.
// AllowBucketKey is idempotent: re-granting yields the same permissions.
func (c *garageClient) allowBucketKey(ctx context.Context, bucketID, accessKeyID string) error {
	body := map[string]any{
		"bucketId":    bucketID,
		"accessKeyId": accessKeyID,
		"permissions": map[string]bool{
			"read":  true,
			"write": true,
			"owner": false,
		},
	}
	return c.do(ctx, http.MethodPost, "/v2/AllowBucketKey", nil, body, nil)
}

// deleteBucket removes the bucket with global alias, if it exists (idempotent).
func (c *garageClient) deleteBucket(ctx context.Context, alias string) error {
	var buckets []garageBucketInfo
	if err := c.do(ctx, http.MethodGet, "/v2/ListBuckets", nil, nil, &buckets); err != nil {
		return err
	}
	id := ""
	for _, b := range buckets {
		for _, a := range b.GlobalAliases {
			if a == alias {
				id = b.ID
				break
			}
		}
	}
	if id == "" {
		return nil
	}
	q := url.Values{"id": {id}}
	if err := c.do(ctx, http.MethodPost, "/v2/DeleteBucket", q, nil, nil); err != nil && !isGarageNotFound(err) {
		return err
	}
	return nil
}

// deleteKey removes the access key with the given id, if it exists
// (idempotent). An empty id is a no-op.
func (c *garageClient) deleteKey(ctx context.Context, accessKeyID string) error {
	if accessKeyID == "" {
		return nil
	}
	q := url.Values{"id": {accessKeyID}}
	if err := c.do(ctx, http.MethodPost, "/v2/DeleteKey", q, nil, nil); err != nil && !isGarageNotFound(err) {
		return err
	}
	return nil
}
