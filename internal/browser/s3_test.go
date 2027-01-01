package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestS3ListObjectsAndGetObject(t *testing.T) {
	var listAuth, getAuth, listQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Date") == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK123/") {
			http.Error(w, "missing sigv4 headers", http.StatusBadRequest)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/my-bucket" && r.URL.Query().Get("list-type") == "2":
			listAuth = r.Header.Get("Authorization")
			listQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListBucketResult>
  <Contents><Key>docs/a.txt</Key><Size>12</Size><LastModified>2027-01-01T00:00:00Z</LastModified></Contents>
  <Contents><Key>docs/b.bin</Key><Size>4096</Size><LastModified>2027-01-01T01:00:00Z</LastModified></Contents>
</ListBucketResult>`))
		case r.Method == http.MethodGet && r.URL.Path == "/my-bucket/docs/a.txt":
			getAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello from garage"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	objs, err := S3ListObjects(ctx, srv.URL, "garage", "AK123", "secret", "my-bucket", "docs/")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objs) != 2 || objs[0].Key != "docs/a.txt" || objs[0].Size != 12 || objs[1].Key != "docs/b.bin" {
		t.Errorf("objects = %+v", objs)
	}
	if !strings.Contains(listQuery, "list-type=2") || !strings.Contains(listQuery, "prefix=docs%2F") {
		t.Errorf("list query = %q", listQuery)
	}
	if !strings.Contains(listAuth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") ||
		!strings.Contains(listAuth, "/garage/s3/aws4_request") {
		t.Errorf("list auth = %q", listAuth)
	}

	obj, err := S3GetObject(ctx, srv.URL, "garage", "AK123", "secret", "my-bucket", "docs/a.txt", 0)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if obj.Binary || obj.Text != "hello from garage" || obj.ContentType != "text/plain" || obj.Truncated {
		t.Errorf("object = %+v", obj)
	}
	if getAuth == "" {
		t.Error("GET was not signed")
	}
}

func TestS3GetObjectBinaryAndTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/bin.dat":
			_, _ = w.Write([]byte{0x00, 0x01, 0xfe, 0xff})
		case "/b/long.txt":
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	bin, err := S3GetObject(ctx, srv.URL, "garage", "ak", "sk", "b", "bin.dat", 0)
	if err != nil {
		t.Fatalf("binary get: %v", err)
	}
	if !bin.Binary || bin.Text != "0001feff" {
		t.Errorf("binary preview = %+v", bin)
	}

	trunc, err := S3GetObject(ctx, srv.URL, "garage", "ak", "sk", "b", "long.txt", 10)
	if err != nil {
		t.Fatalf("truncated get: %v", err)
	}
	if !trunc.Truncated || trunc.Text != "xxxxxxxxxx" {
		t.Errorf("truncated = %+v", trunc)
	}
}

func TestS3SignedRequestAtDeterministic(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	u, err := s3URL("http://garage.example:3900", "bucket", "folder/a b.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if u != "http://garage.example:3900/bucket/folder/a%20b.txt" {
		t.Errorf("url = %q", u)
	}
	req1, err := s3SignedRequestAt(context.Background(), http.MethodGet, u, "garage", "AKIA", "secret", now)
	if err != nil {
		t.Fatal(err)
	}
	req2, _ := s3SignedRequestAt(context.Background(), http.MethodGet, u, "garage", "AKIA", "secret", now)
	if req1.Header.Get("X-Amz-Date") != "20270101T120000Z" {
		t.Errorf("x-amz-date = %q", req1.Header.Get("X-Amz-Date"))
	}
	if req1.Header.Get("Authorization") != req2.Header.Get("Authorization") {
		t.Error("signature is not deterministic for the same timestamp")
	}
	if !strings.Contains(req1.Header.Get("Authorization"), "Credential=AKIA/20270101/garage/s3/aws4_request") {
		t.Errorf("authorization = %q", req1.Header.Get("Authorization"))
	}
	req3, _ := s3SignedRequestAt(context.Background(), http.MethodGet, u, "garage", "AKIA", "secret", now.Add(time.Second))
	if req3.Header.Get("Authorization") == req1.Header.Get("Authorization") {
		t.Error("signature did not change with timestamp")
	}
}

func TestS3URLRejectsInvalidEndpoint(t *testing.T) {
	if _, err := s3URL("not a url", "b", "", nil); err == nil {
		t.Error("expected error for invalid endpoint")
	}
}
