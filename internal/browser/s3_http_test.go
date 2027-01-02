package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestS3ClientDoesNotFollowRedirects(t *testing.T) {
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer other.Close()
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, status)
		}))
		ctx := context.Background()
		_, readErr := S3ReadObject(ctx, s3.URL, "r", "ak", "sk", "b", "k", 10)
		_, sizeErr := S3ObjectSize(ctx, s3.URL, "r", "ak", "sk", "b", "k")
		_, listErr := S3ListObjects(ctx, s3.URL, "r", "ak", "sk", "b", "")
		_, getErr := S3GetObject(ctx, s3.URL, "r", "ak", "sk", "b", "k", 10)
		for name, err := range map[string]error{
			"PUT":    S3PutObject(ctx, s3.URL, "r", "ak", "sk", "b", "k", "text/plain", []byte("secret dump")),
			"DELETE": S3DeleteObject(ctx, s3.URL, "r", "ak", "sk", "b", "k"),
			"GET":    readErr, "HEAD": sizeErr, "list": listErr, "preview": getErr,
		} {
			if err == nil || !strings.Contains(err.Error(), "redirects elsewhere") {
				t.Errorf("%d on %s: %v, want a redirect error", status, name, err)
			}
		}
		s3.Close()
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("%d requests reached the redirect target", n)
	}
}

func TestS3BlockedAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"169.254.169.254": true, "169.254.170.2": true, "fe80::1": true, "fe80::1%eth0": true,
		"::ffff:169.254.169.254": true, "64:ff9b::a9fe:a9fe": true, "fd00:ec2::254": true,
		"100.100.100.200": true, "192.0.0.192": true, "168.63.129.16": true,
		// Self-hosted storage.
		"127.0.0.1": false, "::1": false, "10.0.0.5": false, "172.16.3.4": false, "192.168.1.10": false,
		"100.64.0.7": false, "fd12:3456::1": false, "203.0.113.9": false,
	} {
		if got := blockedS3Addr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("blocked(%s) = %v, want %v", addr, got, want)
		}
	}
	for _, endpoint := range []string{"http://169.254.169.254", "http://[::ffff:169.254.169.254]:80/latest", "http://[fe80::1%25eth0]"} {
		if err := S3PutObject(context.Background(), endpoint, "r", "ak", "sk", "b", "k", "", []byte("x")); !errors.Is(err, ErrS3BlockedAddress) {
			t.Errorf("PUT to %s: %v", endpoint, err)
		}
	}
	// A name resolving to a blocked address is stopped when dialing.
	if _, err := s3Dialer.DialContext(context.Background(), "tcp", "169.254.169.254:80"); !errors.Is(err, ErrS3BlockedAddress) {
		t.Errorf("dial: %v", err)
	}
	for _, c := range []*http.Client{s3HTTP, s3TransferHTTP} {
		if c.Transport != s3Transport {
			t.Error("an S3 client bypasses the guarded transport")
		}
	}
}
