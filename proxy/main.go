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
	"syscall"
	"time"

	socks5 "github.com/shrwnsan/go-socks5"
	"tailscale.com/tsnet"
)

var (
	version   = "0.5.0-beta.2"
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

	log.Printf("tailroute-proxy %s", version)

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
		// tailscale#16558) and then dialing never even happens. Resolve
		// tailnet names via quad-100 directly.
		socks5.WithResolver(newQuad100NameResolver()),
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

// quad100NameResolver is the socks5 NameResolver for the proxy. MagicDNS
// names (*.ts.net) resolve by querying tailscaled's local DNS (quad-100,
// 100.100.100.100) directly, so hostname dials work even when the OS
// resolver layer is broken (VPN transitions wiping /etc/resolver
// overrides, tailscale#16558). Every other name resolves via the system.
type quad100NameResolver struct {
	system ipLookup
	quad   ipLookup
}

func newQuad100NameResolver() *quad100NameResolver {
	return &quad100NameResolver{
		system: net.DefaultResolver,
		quad:   newQuad100DNS(),
	}
}

func newQuad100DNS() ipLookup {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "100.100.100.100:53")
		},
	}
}

// Resolve implements the socks5 NameResolver contract. It prefers IPv4
// answers because tsnet's dialer handles them most reliably.
func (r *quad100NameResolver) Resolve(ctx context.Context, name string) (context.Context, net.IP, error) {
	lookup := r.system
	if strings.HasSuffix(name, ".ts.net") {
		lookup = r.quad
	}
	ips, err := lookup.LookupIPAddr(ctx, name)
	if err != nil || len(ips) == 0 {
		return ctx, nil, err
	}
	ip := ips[0].IP
	for _, candidate := range ips {
		if candidate.IP.To4() != nil {
			ip = candidate.IP
			break
		}
	}
	log.Printf("socks5: resolved %s -> %s", name, ip)
	return ctx, ip, nil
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
