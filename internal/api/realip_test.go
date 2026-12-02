package api

import (
	"net/http/httptest"
	"testing"
)

// T1.3: without trusted proxies configured, XFF is ignored and RemoteAddr is used.
func TestClientIPIgnoresXFFFromUntrusted(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "203.0.113.5:54321"
	r.Header.Set("X-Forwarded-For", "10.0.0.1")
	got := realClientIP(r, nil)
	if got != "203.0.113.5" {
		t.Fatalf("untrusted XFF leaked: got %s, want 203.0.113.5", got)
	}
}

// T1.3: with a trusted proxy, XFF is read right-to-left skipping trusted hops.
func TestClientIPUsesRightmostUntrustedFromTrustedProxy(t *testing.T) {
	trusted := parseTrustedProxies("10.0.0.0/8")
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	// client 198.51.100.7 → trusted proxy 10.0.0.2 → trusted proxy 10.0.0.1
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 10.0.0.2, 10.0.0.1")
	got := realClientIP(r, trusted)
	if got != "198.51.100.7" {
		t.Fatalf("real client IP = %s, want 198.51.100.7", got)
	}
}

// T1.3: all hops trusted → fall back to RemoteAddr peer.
func TestClientIPAllTrustedFallsBackToRemoteAddr(t *testing.T) {
	trusted := parseTrustedProxies("10.0.0.0/8")
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "10.0.0.3, 10.0.0.2")
	got := realClientIP(r, trusted)
	if got != "10.0.0.1" {
		t.Fatalf("all-trusted fallback = %s, want 10.0.0.1", got)
	}
}

// IPv6 literals arrive bracketed in RemoteAddr ("[::1]:443"); PostgreSQL's
// inet column rejects brackets, so the host must be returned bare.
func TestClientIPStripsIPv6BracketsFromRemoteAddr(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "[::1]:443"
	got := realClientIP(r, nil)
	if got != "::1" {
		t.Fatalf("IPv6 host = %q, want ::1 (brackets stripped)", got)
	}
}

// T1.3: parseTrustedProxies handles bare IPs, CIDRs, and skips invalid entries.
func TestParseTrustedProxies(t *testing.T) {
	got := parseTrustedProxies("10.0.0.0/8, 192.168.1.1, not-a-cidr, 172.16.0.0/12")
	if len(got) != 3 {
		t.Fatalf("trusted count = %d, want 3 (invalid entry skipped)", len(got))
	}
}
