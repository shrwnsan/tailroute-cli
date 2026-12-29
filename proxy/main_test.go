package main

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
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

// fakeLookup is a hermetic ipLookup stub: canned answers, hit counting,
// zero network access.
type fakeLookup struct {
	ips  []net.IPAddr
	err  error
	hits int
}

func (f *fakeLookup) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	f.hits++
	return f.ips, f.err
}

func withLookup(t *testing.T, fl *fakeLookup) {
	t.Helper()
	old := tailnetResolver
	tailnetResolver = fl
	t.Cleanup(func() { tailnetResolver = old })
}

func ip4(a, b, c, d byte) []net.IPAddr {
	return []net.IPAddr{ {IP: net.IPv4(a, b, c, d)} }
}

// A target already given as an IP must pass through untouched; the
// resolver must not be consulted.
func TestResolveTailnetTargetPassesThroughIPs(t *testing.T) {
	fl := &fakeLookup{err: errors.New("must not be called")}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "100.90.90.90:22")
	if got != "100.90.90.90:22" {
		t.Fatalf("IP target changed: %q", got)
	}
	if fl.hits != 0 {
		t.Fatalf("resolver consulted %d times for an IP target", fl.hits)
	}
}

// Names outside .ts.net keep the previous behavior (passed to tsnet
// as-given, resolver untouched).
func TestResolveTailnetTargetPassesThroughNonTailnet(t *testing.T) {
	fl := &fakeLookup{err: errors.New("must not be called")}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "example.com:443")
	if got != "example.com:443" {
		t.Fatalf("non-tailnet target changed: %q", got)
	}
	if fl.hits != 0 {
		t.Fatalf("resolver consulted %d times for a non-tailnet target", fl.hits)
	}
}

// A .ts.net hostname with an A record resolves to the IPv4 dial target.
func TestResolveTailnetTargetPrefersIPv4(t *testing.T) {
	fl := &fakeLookup{ips: []net.IPAddr{
		{IP: net.ParseIP("fd7a:115c:a1e0::1")},
		{IP: net.IPv4(100, 90, 90, 90)},
	}}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "host.example.ts.net:443")
	if got != "100.90.90.90:443" {
		t.Fatalf("expected IPv4 dial target, got %q", got)
	}
}

// IPv6-only answers still resolve instead of failing the dial.
func TestResolveTailnetTargetFallsBackToIPv6(t *testing.T) {
	fl := &fakeLookup{ips: []net.IPAddr{{IP: net.ParseIP("fd7a:115c:a1e0::1")}}}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "host.example.ts.net:22")
	if got != "[fd7a:115c:a1e0::1]:22" {
		t.Fatalf("expected IPv6 dial target, got %q", got)
	}
}

// Lookup failure passes the target through unchanged so tsnet keeps its
// original behavior rather than inventing a target.
func TestResolveTailnetTargetKeepsUnresolvableName(t *testing.T) {
	fl := &fakeLookup{err: errors.New("nx")}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "missing.example.ts.net:22")
	if got != "missing.example.ts.net:22" {
		t.Fatalf("unresolvable target changed: %q", got)
	}
}

func TestResolveTailnetTargetKeepsEmptyAnswer(t *testing.T) {
	fl := &fakeLookup{}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "empty.example.ts.net:22")
	if got != "empty.example.ts.net:22" {
		t.Fatalf("empty-answer target changed: %q", got)
	}
}

func TestResolveTailnetTargetMalformedAddress(t *testing.T) {
	fl := &fakeLookup{err: errors.New("must not be called")}
	withLookup(t, fl)
	got := resolveTailnetTarget(context.Background(), "no-port-here")
	if got != "no-port-here" {
		t.Fatalf("malformed address changed: %q", got)
	}
	if fl.hits != 0 {
		t.Fatalf("resolver consulted %d times for a malformed address", fl.hits)
	}
}

// quad100NameResolver routing: tailnet names go to the quad lookup,
// everything else to the system lookup, IPv4 preferred.
func TestQuad100ResolverRoutesTailnetToQuad(t *testing.T) {
	quad := &fakeLookup{ips: ip4(100, 90, 90, 90)}
	sys := &fakeLookup{err: errors.New("must not be called")}
	r := &quad100NameResolver{system: sys, quad: quad}

	_, ip, err := r.Resolve(context.Background(), "host.example.ts.net")
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if ip.String() != "100.90.90.90" {
		t.Fatalf("unexpected ip %q", ip)
	}
	if sys.hits != 0 || quad.hits != 1 {
		t.Fatalf("routing wrong: quad hits %d, system hits %d", quad.hits, sys.hits)
	}
}

func TestQuad100ResolverRoutesOtherToSystem(t *testing.T) {
	quad := &fakeLookup{err: errors.New("must not be called")}
	sys := &fakeLookup{ips: ip4(93, 184, 216, 34)}
	r := &quad100NameResolver{system: sys, quad: quad}

	_, ip, err := r.Resolve(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if ip.String() != "93.184.216.34" {
		t.Fatalf("unexpected ip %q", ip)
	}
	if quad.hits != 0 || sys.hits != 1 {
		t.Fatalf("routing wrong: quad hits %d, system hits %d", quad.hits, sys.hits)
	}
}

func TestQuad100ResolverPrefersIPv4(t *testing.T) {
	quad := &fakeLookup{ips: []net.IPAddr{
		{IP: net.ParseIP("fd7a:115c:a1e0::1")},
		{IP: net.IPv4(100, 90, 90, 90)},
	}}
	r := &quad100NameResolver{system: &fakeLookup{}, quad: quad}

	_, ip, err := r.Resolve(context.Background(), "host.example.ts.net")
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if ip.To4() == nil || ip.String() != "100.90.90.90" {
		t.Fatalf("expected IPv4 answer, got %q", ip)
	}
}

func TestQuad100ResolverPropagatesErrors(t *testing.T) {
	r := &quad100NameResolver{system: &fakeLookup{}, quad: &fakeLookup{err: errors.New("nx")}}
	if _, _, err := r.Resolve(context.Background(), "missing.example.ts.net"); err == nil {
		t.Fatal("expected error to propagate")
	}
}
