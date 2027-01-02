package browser

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxS3ObjectBytes = 64 << 10
	s3EmptyPayload   = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// S3Object is one object in a bucket listing.
type S3Object struct {
	Key          string
	Size         int64
	LastModified string
}

// S3ObjectResult is a bounded preview of one object.
type S3ObjectResult struct {
	ContentType string
	Size        int64
	Text        string
	Binary      bool
	Truncated   bool
}

// S3ListObjects lists up to 200 objects in bucket with the given prefix.
func S3ListObjects(ctx context.Context, endpoint, region, accessKey, secret, bucket, prefix string) ([]S3Object, error) {
	u, err := s3URL(endpoint, bucket, "", url.Values{"list-type": {"2"}, "prefix": {prefix}})
	if err != nil {
		return nil, err
	}
	body, _, err := s3Do(ctx, http.MethodGet, u, region, accessKey, secret)
	if err != nil {
		return nil, err
	}
	var out struct {
		Contents []struct {
			Key          string `xml:"Key"`
			Size         int64  `xml:"Size"`
			LastModified string `xml:"LastModified"`
		} `xml:"Contents"`
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode bucket listing: %w", err)
	}
	objs := make([]S3Object, 0, len(out.Contents))
	for _, c := range out.Contents {
		objs = append(objs, S3Object{Key: c.Key, Size: c.Size, LastModified: c.LastModified})
	}
	return objs, nil
}

// S3GetObject downloads bucket/key up to 64 KiB and classifies it as text or
// binary for display.
func S3GetObject(ctx context.Context, endpoint, region, accessKey, secret, bucket, key string, maxBytes int64) (S3ObjectResult, error) {
	u, err := s3URL(endpoint, bucket, key, nil)
	if err != nil {
		return S3ObjectResult{}, err
	}
	if maxBytes <= 0 || maxBytes > maxS3ObjectBytes {
		maxBytes = maxS3ObjectBytes
	}
	req, err := s3SignedRequest(ctx, http.MethodGet, u, region, accessKey, secret)
	if err != nil {
		return S3ObjectResult{}, err
	}
	resp, err := s3HTTP.Do(req)
	if err != nil {
		return S3ObjectResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return S3ObjectResult{}, fmt.Errorf("s3 GET: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return S3ObjectResult{}, err
	}
	result := S3ObjectResult{ContentType: resp.Header.Get("Content-Type"), Size: resp.ContentLength}
	if result.Size < 0 {
		result.Size = int64(len(data))
	}
	if int64(len(data)) > maxBytes {
		result.Truncated = true
		data = data[:maxBytes]
	}
	if utf8.Valid(data) && !strings.ContainsRune(string(data), 0) {
		result.Text = string(data)
	} else {
		result.Binary = true
		preview := data
		if len(preview) > 256 {
			preview = preview[:256]
		}
		result.Text = hex.EncodeToString(preview)
	}
	return result, nil
}

var s3HTTP = &http.Client{Timeout: 20 * time.Second}

func s3URL(endpoint, bucket, key string, query url.Values) (string, error) {
	u, err := url.Parse(strings.TrimRight(endpoint, "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid s3 endpoint %q", endpoint)
	}
	base := strings.TrimRight(u.Path, "/")
	decoded := base + "/" + bucket
	encoded := base + "/" + uriEncode(bucket, true)
	if key != "" {
		k := strings.TrimPrefix(key, "/")
		decoded += "/" + k
		encoded += "/" + uriEncode(k, false)
	}
	u.Path = decoded
	u.RawPath = encoded
	if query != nil {
		u.RawQuery = canonicalQuery(query)
	}
	return u.String(), nil
}

// uriEncode implements RFC 3986 percent-encoding as required by SigV4.
func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		if len(vals) == 0 {
			vals = []string{""}
		}
		for _, v := range vals {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// s3SignedRequest builds a body-less request signed with AWS Signature V4
// (path-style). It uses only the standard library.
func s3SignedRequest(ctx context.Context, method, rawURL, region, accessKey, secret string) (*http.Request, error) {
	return s3SignedRequestAt(ctx, method, rawURL, region, accessKey, secret, time.Now().UTC())
}

func s3SignedRequestAt(ctx context.Context, method, rawURL, region, accessKey, secret string, now time.Time) (*http.Request, error) {
	return s3SignedBodyRequestAt(ctx, method, rawURL, region, accessKey, secret, nil, now)
}

// s3SignedBodyRequestAt signs the request together with the SHA-256 of body.
func s3SignedBodyRequestAt(ctx context.Context, method, rawURL, region, accessKey, secret string, body []byte, now time.Time) (*http.Request, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	payloadHash := s3EmptyPayload
	if len(body) > 0 {
		reader = bytes.NewReader(body)
		sum := sha256.Sum256(body)
		payloadHash = hex.EncodeToString(sum[:])
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, err
	}
	ts := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	if region == "" {
		region = "garage"
	}
	host := u.Host
	canonicalURI := u.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + ts + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := method + "\n" + canonicalURI + "\n" + u.RawQuery + "\n" +
		canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + ts + "\n" + scope + "\n" + hex.EncodeToString(crHash[:])
	kDate := hmacSHA256([]byte("AWS4"+secret), date)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("X-Amz-Date", ts)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	return req, nil
}

func s3Do(ctx context.Context, method, rawURL, region, accessKey, secret string) ([]byte, *http.Response, error) {
	req, err := s3SignedRequest(ctx, method, rawURL, region, accessKey, secret)
	if err != nil {
		return nil, nil, err
	}
	resp, err := s3HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("s3 %s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, resp, nil
}
