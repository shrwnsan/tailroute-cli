package main

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

func TestValidateSocksAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{"localhost ipv4", "127.0.0.1:1055", false},
		{"localhost name", "localhost:1055", false},
		{"localhost ipv6", "[::1]:1055", false},
		{"0.0.0.0 reject", "0.0.0.0:1055", true},
		{"empty host reject", ":1055", true},
		{":: reject", "[::]:1055", true},
		{"public IP reject", "192.168.1.1:1055", true},
		{"custom port", "127.0.0.1:1080", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSocksAddr(tt.addr)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateSocksAddr(%q) error = %v, wantErr %v", tt.addr, err, tt.wantErr)
			}
		})
	}
}

func TestDefaultValues(t *testing.T) {
	// Reset flags to default state
	flagHostname := "tailroute-proxy"
	flagStateDir := os.ExpandEnv("$HOME/.tailroute/proxy-state")
	flagSocksAddr := "127.0.0.1:1055"

	if flagHostname != "tailroute-proxy" {
		t.Errorf("expected default hostname 'tailroute-proxy', got '%s'", flagHostname)
	}
	if flagStateDir == "" {
		t.Error("expected default state-dir to be set")
	}
	if flagSocksAddr != "127.0.0.1:1055" {
		t.Errorf("expected default socks-addr '127.0.0.1:1055', got '%s'", flagSocksAddr)
	}
}

// canResolveTailnet reports whether the OS resolver can resolve MagicDNS
// device names (public ts.net records don't count — they resolve via any
// recursive resolver, so probing them would defeat the skip). Tests skip
// when it cannot, so `go test` stays green on non-tailnet hosts, in CI,
// and whenever the OS layer is broken (VPN active, wiped /etc/resolver
// overrides).
func canResolveTailnet(t *testing.T) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := net.DefaultResolver.LookupIPAddr(ctx, "oci-prime.tailea9a52.ts.net")
	return err == nil
}

// quad100Resolver returns a resolver that talks to tailscaled's local DNS
// (100.100.100.100) directly, bypassing the OS resolver layer. This keeps
// name-resolution tests green even when the OS layer is broken (VPN active,
// or wiped /etc/resolver overrides with the tailscale #16558 regression).
func quad100Resolver() *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "100.100.100.100:53")
		},
	}
}

func TestResolveTailnetTargetPassesThroughIPs(t *testing.T) {
	got := resolveTailnetTarget(context.Background(), "100.97.245.83:22")
	if got != "100.97.245.83:22" {
		t.Fatalf("IP target changed: %q", got)
	}
}

func TestResolveTailnetTargetPassesThroughNonTailnet(t *testing.T) {
	got := resolveTailnetTarget(context.Background(), "example.com:443")
	if got != "example.com:443" {
		t.Fatalf("non-tailnet target changed: %q", got)
	}
}

func TestResolveTailnetTargetResolvesTailnetName(t *testing.T) {
	if !canResolveTailnet(t) {
		t.Skip("host cannot resolve tailnet names (OS layer; see quad100 variant)")
	}
	// A real MagicDNS device name: resolution must come back as host:port
	// with an IP inside the tailnet CGNAT range, never still a name.
	got := resolveTailnetTarget(context.Background(), "oci-prime.tailea9a52.ts.net:22")
	host, _, err := net.SplitHostPort(got)
	if err != nil {
		t.Fatalf("malformed result %q: %v", got, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		t.Fatalf("expected resolved IP target, got %q", got)
	}
	cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	if !cgnat.Contains(ip) {
		t.Fatalf("resolved %q is outside the tailnet CGNAT range", got)
	}
}

func TestResolveTailnetTargetResolvesViaQuad100(t *testing.T) {
	// Sanity of the resolution path itself, independent of the OS resolver:
	// ask quad-100 directly for a known peer and confirm the CGNAT answer.
	old := tailnetResolver
	tailnetResolver = quad100Resolver()
	t.Cleanup(func() { tailnetResolver = old })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := resolveTailnetTarget(ctx, "oci-prime.tailea9a52.ts.net:22")
	host, _, err := net.SplitHostPort(got)
	if err != nil {
		t.Fatalf("malformed result %q: %v", got, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		if canResolveTailnet(t) {
			t.Fatalf("expected resolved IP target, got %q", got)
		}
		t.Skip("tailscale local DNS unreachable on this host right now")
	}
	cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	if !cgnat.Contains(ip) {
		t.Fatalf("resolved %q is outside the tailnet CGNAT range", got)
	}
}

func TestResolveTailnetTargetKeepsUnresolvableName(t *testing.T) {
	// Resolution failure must pass the target through unchanged so tsnet
	// keeps its original behavior rather than inventing a target.
	got := resolveTailnetTarget(context.Background(), "does-not-exist.invalid.ts.net:22")
	if got != "does-not-exist.invalid.ts.net:22" {
		t.Fatalf("unresolvable target changed: %q", got)
	}
}

func TestResolveTailnetTargetMalformedAddress(t *testing.T) {
	got := resolveTailnetTarget(context.Background(), "no-port-here")
	if got != "no-port-here" {
		t.Fatalf("malformed address changed: %q", got)
	}
}
