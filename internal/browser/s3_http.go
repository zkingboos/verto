package browser

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrS3BlockedAddress is returned for S3 endpoints on link-local or cloud
// metadata addresses. Loopback and private ranges stay allowed on purpose:
// self-hosted Garage and MinIO live there.
var ErrS3BlockedAddress = errors.New("S3 endpoint is a link-local or cloud metadata address, which is not allowed")

// Metadata services outside the link-local ranges.
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),   // AWS over IPv6
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
	netip.MustParseAddr("192.0.0.192"),     // Oracle Cloud
	netip.MustParseAddr("168.63.129.16"),   // Azure platform endpoint
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

func blockedS3Addr(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if nat64.Contains(a) { // the IPv4 address is in the last four bytes
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	if a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		return true
	}
	for _, m := range metadataAddrs {
		if a == m {
			return true
		}
	}
	return false
}

// CheckS3Endpoint rejects endpoints written as a blocked IP address. Names are
// checked when connecting, against the address they resolve to.
func CheckS3Endpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("invalid s3 endpoint %q", endpoint)
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil && blockedS3Addr(a) {
		return ErrS3BlockedAddress
	}
	return nil
}

// s3Dialer checks the address actually dialed, so DNS cannot bypass it.
var s3Dialer = &net.Dialer{
	Timeout:   30 * time.Second,
	KeepAlive: 30 * time.Second,
	Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("dial s3: %w", err)
		}
		if blockedS3Addr(ap.Addr()) {
			return ErrS3BlockedAddress
		}
		return nil
	},
}

var s3Transport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = s3Dialer.DialContext
	return t
}()

// newS3Client returns a client for signed S3 requests. It never follows a
// redirect: that would send the request, and an upload's whole body, to a host
// nobody configured.
func newS3Client(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     s3Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var (
	s3HTTP = newS3Client(20 * time.Second)
	// s3TransferHTTP has no overall timeout: whole-object transfers are bounded
	// by the caller's context instead of the short limit used for previews.
	s3TransferHTTP = newS3Client(0)
)

// s3StatusError describes a non-2xx answer.
func s3StatusError(method string, resp *http.Response) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("s3 %s: HTTP %d: the endpoint redirects elsewhere, which is not followed; check the endpoint and region", method, resp.StatusCode)
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("s3 %s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(msg)))
}
