package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	socks5 "github.com/shrwnsan/go-socks5"
	"tailscale.com/tsnet"
)

// version and buildDate are injected at release build time by
// proxy/build.sh via -ldflags -X. The fallback default marks bare
// `go build` output so it can never be mistaken for a release artifact
// (a stale hardcoded beta string once shipped in the released binary's
// shadow — reported 2026-12-30).
var (
	version   = "dev"
	buildDate = "unknown"
	hostname  string
	stateDir  string
	authKey   string
	ephemeral bool
	socksAddr string
	printVers bool
)

func init() {
	flag.StringVar(&hostname, "hostname", "tailroute-proxy", "tsnet hostname")
	flag.StringVar(&stateDir, "state-dir", os.ExpandEnv("$HOME/.tailroute/proxy-state"), "tsnet state directory")
	flag.StringVar(&authKey, "auth-key", os.Getenv("TS_AUTHKEY"), "Tailscale auth key (or TS_AUTHKEY env)")
	flag.BoolVar(&ephemeral, "ephemeral", false, "Use ephemeral node (single-use key, re-auth required each restart)")
	flag.StringVar(&socksAddr, "socks-addr", "127.0.0.1:1055", "SOCKS5 bind address (localhost only)")
	flag.BoolVar(&printVers, "version", false, "Print version and exit")
}

func main() {
	flag.Parse()

	if printVers {
		fmt.Printf("tailroute-proxy %s\n", version)
		os.Exit(0)
	}

	log.Printf("tailroute-proxy %s (built %s)", version, buildDate)

	// Validate socks-addr is localhost only
	if err := validateSocksAddr(socksAddr); err != nil {
		log.Fatalf("Invalid SOCKS5 address: %v", err)
	}

	// Ensure state directory exists
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		log.Fatalf("Failed to create state directory: %v", err)
	}

	// Initialize tsnet server
	server := &tsnet.Server{
		Hostname:  hostname,
		AuthKey:   authKey,
		Ephemeral: ephemeral,
		Dir:       stateDir,
	}

	if err := server.Start(); err != nil {
		log.Fatalf("tsnet server error: %v", err)
	}

	// Wait for tsnet to be authenticated and running
	// Polls for up to 2 minutes, printing the auth URL if browser auth is needed
	authCtx, authCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer authCancel()

	var authURL string
	for {
		cl, err := server.LocalClient()
		if err == nil {
			status, statusErr := cl.Status(authCtx)
			if statusErr != nil {
				log.Printf("Failed to read tsnet status: %v", statusErr)
			} else {
				log.Printf("tsnet connected, state: %v", status.BackendState)

				if status.BackendState == "Running" {
					break
				}

				if status.AuthURL != "" && status.AuthURL != authURL {
					authURL = status.AuthURL
					log.Printf("Authorize this node: %s", status.AuthURL)
				}
			}
		}

		select {
		case <-authCtx.Done():
			log.Fatalf("Timeout waiting for tsnet authentication")
		case <-time.After(2 * time.Second):
		}
	}

	log.Printf("tsnet authenticated and running, hostname: %s, state dir: %s", hostname, stateDir)

	// Create SOCKS5 server with custom dialer that routes through tsnet
	socksServer := socks5.NewServer(
		socks5.WithHandshakeTimeout(0), // disable default 10s deadline that kills long-lived connections (SSH KEX)
		// The socks5 library resolves hostnames itself before dialing; its
		// default resolver uses the OS, which cannot always resolve
		// MagicDNS names (VPN transitions wiping /etc/resolver overrides,
		// tailscale#16558) and then dialing never even happens. Resolution
		// order: the proxy's own tsnet netmap (in-process peer table,
		// immune to /etc/hosts pins and OS-layer breakage), then quad-100
		// with loopback answers filtered (tailscaled merges /etc/hosts
		// into MagicDNS answers, so a tunnel hosts-pin poisons it), then
		// the system resolver.
		socks5.WithResolver(newPeerFirstResolver(server)),
		socks5.WithDial(func(ctx context.Context, network, address string) (net.Conn, error) {
			// Route all traffic through tsnet. Defense in depth: if a
			// hostname still reaches the dialer (resolver bypassed or a
			// library change), pre-resolve it via the OS and dial the IP
			// rather than letting tsnet's built-in resolver fail the dial
			// (SOCKS5 reply 4 while IP dials work).
			return server.Dial(ctx, network, resolveTailnetTarget(ctx, address))
		}),
		socks5.WithAllowNoAuth(true), // localhost only, no auth needed
	)

	// Start SOCKS5 listener
	go func() {
		log.Printf("Starting SOCKS5 proxy on %s", socksAddr)
		if err := socksServer.ListenAndServe("tcp", socksAddr); err != nil {
			log.Printf("SOCKS5 server error: %v", err)
		}
	}()

	log.Printf("SOCKS5 proxy listening on %s", socksAddr)

	// Handle graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGINT)
	<-sigChan

	log.Println("Shutting down gracefully...")

	// Graceful SOCKS5 shutdown (allow in-flight requests to complete)
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := socksServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("SOCKS5 shutdown error: %v", err)
	} else {
		log.Println("SOCKS5 server stopped")
	}

	// Close tsnet server
	if err := server.Close(); err != nil {
		log.Printf("tsnet server close error: %v", err)
	} else {
		log.Println("tsnet server closed")
	}

	log.Println("Shutdown complete")
}

// ipLookup is the slice of *net.Resolver that resolveTailnetTarget needs.
type ipLookup interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// tailnetResolver performs tailnet-name lookups. The production default is
// net.DefaultResolver, which honors MagicDNS via accept-dns and any
// /etc/resolver overrides. Tests substitute a fake lookup so the suite
// runs hermetically, with no tailnet or network access required.
var tailnetResolver ipLookup = net.DefaultResolver

// peerFirstResolver is the socks5 NameResolver for the proxy. Resolution
// order for a name: the tsnet netmap (the proxy's own in-process peer
// table — immune to /etc/hosts pins and OS-layer breakage), then quad-100
// with loopback answers filtered (tailscaled merges /etc/hosts into
// MagicDNS answers, so a tunnel hosts-pin makes quad-100 answer
// 127.0.0.1 for the pinned name), then the system resolver. Public
// Funnel names are preserved: any non-loopback answer is accepted.
type peerFirstResolver struct {
	peerIPs func(name string) (net.IP, bool) // tsnet netmap lookup; nil-safe
	quad    ipLookup
	system  ipLookup
}

func newPeerFirstResolver(server *tsnet.Server) *peerFirstResolver {
	return &peerFirstResolver{
		peerIPs: netmapPeerIPs(server),
		quad:    newQuad100DNS(),
		system:  net.DefaultResolver,
	}
}

// loopbackSet is the filter applied to DNS-sourced answers: a loopback
// result for a *.ts.net name can only be a hosts-file pin leaking in.
var loopbackSet = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("127.0.0.0/8")
	return n
}()

// acceptable reports whether an answer is usable for a tailnet name.
// Loopback is never acceptable; anything else (CGNAT peers, public
// Funnel names) is.
func acceptable(ip net.IP) bool {
	return ip != nil && !loopbackSet.Contains(ip)
}

// Resolve implements the socks5 NameResolver contract. IPv4 is preferred
// because tsnet's dialer handles it most reliably.
func (r *peerFirstResolver) Resolve(ctx context.Context, name string) (context.Context, net.IP, error) {
	pick := func(ips []net.IPAddr) net.IP {
		for _, candidate := range ips {
			if candidate.IP.To4() != nil && acceptable(candidate.IP) {
				return candidate.IP
			}
		}
		for _, candidate := range ips {
			if acceptable(candidate.IP) {
				return candidate.IP
			}
		}
		return nil
	}

	if r.peerIPs != nil {
		if ip, ok := r.peerIPs(name); ok && acceptable(ip) {
			log.Printf("socks5: resolved %s -> %s (netmap)", name, ip)
			return ctx, ip, nil
		}
	}

	ips, err := r.quad.LookupIPAddr(ctx, name)
	if err == nil {
		if ip := pick(ips); ip != nil {
			log.Printf("socks5: resolved %s -> %s (quad-100)", name, ip)
			return ctx, ip, nil
		}
	}

	ips, err = r.system.LookupIPAddr(ctx, name)
	if err == nil {
		if ip := pick(ips); ip != nil {
			log.Printf("socks5: resolved %s -> %s (system)", name, ip)
			return ctx, ip, nil
		}
	}

	log.Printf("socks5: no acceptable answer for %s", name)
	return ctx, nil, fmt.Errorf("no acceptable address for %s", name)
}

// netmapPeerIPs returns a lookup that maps a MagicDNS FQDN to the peer's
// primary tailnet IP using the proxy's own tsnet session, with a short
// cache. The proxy node's netmap contains every tailnet peer, so this
// needs no DNS, no OS resolver, and cannot be poisoned by hosts files.
func netmapPeerIPs(server *tsnet.Server) func(name string) (net.IP, bool) {
	var (
		mu      sync.Mutex
		cache   map[string]net.IP
		fetched time.Time
	)

	fetch := func(ctx context.Context) map[string]net.IP {
		out := map[string]net.IP{}
		cl, err := server.LocalClient()
		if err != nil {
			return out
		}
		st, err := cl.Status(ctx)
		if err != nil {
			return out
		}
		for _, p := range st.Peer {
			dnsName := strings.TrimSuffix(strings.ToLower(p.DNSName), ".")
			if dnsName == "" || len(p.TailscaleIPs) == 0 {
				continue
			}
			na := p.TailscaleIPs[0]
			if na.Is4() {
				a4 := na.As4()
				out[dnsName] = net.IP(a4[:])
			} else {
				as16 := na.As16()
				out[dnsName] = net.IP(as16[:])
			}
		}
		return out
	}

	return func(name string) (net.IP, bool) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if cache == nil || now.Sub(fetched) > 30*time.Second {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			cache = fetch(ctx)
			cancel()
			fetched = now
		}
		ip, ok := cache[strings.TrimSuffix(strings.ToLower(name), ".")]
		return ip, ok
	}
}

// quad100NameResolver was replaced by peerFirstResolver.

func newQuad100DNS() ipLookup {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "100.100.100.100:53")
		},
	}
}

// resolveTailnetTarget resolves a *.ts.net hostname via tailnetResolver
// and returns an IP-based target for tsnet to dial, preferring IPv4.
// Hostnames outside .ts.net, bare IPs, and resolution failures are
// returned unchanged so behavior for non-tailnet targets stays exactly
// as before.
func resolveTailnetTarget(ctx context.Context, address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) != nil || !strings.HasSuffix(host, ".ts.net") {
		return address
	}

	ips, err := tailnetResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		log.Printf("socks5: os-resolve failed for %s: %v; dialing as-given", host, err)
		return address
	}

	chosen := ""
	for _, ip := range ips {
		if ip.IP.To4() != nil {
			chosen = net.JoinHostPort(ip.IP.String(), port)
			break
		}
	}
	if chosen == "" {
		chosen = net.JoinHostPort(ips[0].IP.String(), port)
	}
	log.Printf("socks5: resolved %s -> %s", host, chosen)
	return chosen
}

// validateSocksAddr ensures the SOCKS5 bind address is localhost only
func validateSocksAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address format: %w", err)
	}

	// Allow 127.0.0.1, ::1, localhost
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return nil
	}

	// Check for unspecified address (0.0.0.0 or ::)
	if host == "0.0.0.0" || host == "::" || host == "" {
		return fmt.Errorf("refusing to bind to %s (not localhost)", host)
	}

	return fmt.Errorf("refusing to bind to %s (not localhost)", host)
}
