package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain keeps the whole test run away from the host's system files and
// off the real network: state, credentials, the init script and the secrets
// file all live in a temporary directory, even when the tests run as root on
// a router or in a container, every outbound connection of the test binary
// must target a loopback address (see installNetworkGuard), and router
// administration code cannot start host programs (see systemCommandLog).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tiiny-bridge-test-")
	if err != nil {
		panic(err)
	}
	bridgePrivateStateDir = filepath.Join(dir, "state")
	openWebUICredDir = filepath.Join(dir, "state")
	agentJobsDir = filepath.Join(dir, "state", "jobs")
	initScriptPath = filepath.Join(dir, "init.d", "tiiny-bridge")
	secretsEnvPath = filepath.Join(dir, "etc", "secrets.env")
	localEnvPath = ""
	// The PC CLI reads ~/.config/tiiny-bridge and ~/.claude*: never the real ones.
	_ = os.Setenv("HOME", filepath.Join(dir, "home"))
	_ = os.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "home", ".config"))
	discoveryCandidates = configuredDiscoveryCandidates
	installSystemCommandLog(testSystemCommands)
	installNetworkGuard(testNetworkGuard)
	code := m.Run()
	_ = os.RemoveAll(dir)
	if blocked := testNetworkGuard.Blocked(); len(blocked) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: tests tried to reach non-loopback targets (use httptest servers or injected transports):\n")
		for _, target := range blocked {
			fmt.Fprintf(os.Stderr, "  %s\n", target)
		}
		code = 1
	}
	os.Exit(code)
}

// configuredDiscoveryCandidates replaces device discovery for the test run:
// only the addresses a test configured are probed, never the host's USB
// interfaces, the UDP broadcast or the well-known device addresses.
func configuredDiscoveryCandidates(cfgDev, cfgWifi string) []candidateIP {
	var out []candidateIP
	for _, candidate := range buildDiscoveryCandidates(cfgDev, cfgWifi, nil, nil) {
		if candidate.ip == strings.TrimSpace(cfgDev) || candidate.ip == strings.TrimSpace(cfgWifi) {
			out = append(out, candidate)
		}
	}
	return out
}

// networkGuard refuses and records every attempt of the test binary to
// resolve a host name or to connect to an address that is not loopback.
type networkGuard struct {
	mu      sync.Mutex
	blocked map[string]int
}

var testNetworkGuard = &networkGuard{blocked: map[string]int{}}

// loopbackTarget reports whether a dial address ("host:port" or a bare host)
// stays on this machine.
func loopbackTarget(address string) bool {
	host := address
	if h, _, err := net.SplitHostPort(address); err == nil {
		host = h
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Check allows loopback targets and refuses everything else.
func (g *networkGuard) Check(kind, address string) error {
	if loopbackTarget(address) {
		return nil
	}
	return g.refuse(kind, address)
}

func (g *networkGuard) refuse(kind, address string) error {
	g.mu.Lock()
	g.blocked[kind+" "+address]++
	g.mu.Unlock()
	fmt.Fprintf(os.Stderr, "network guard: blocked %s %s\n", kind, address)
	return fmt.Errorf("network guard: %s %s is not loopback; tests must not contact the network", kind, address)
}

// Blocked lists the refused targets in a stable order.
func (g *networkGuard) Blocked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, 0, len(g.blocked))
	for target, count := range g.blocked {
		out = append(out, fmt.Sprintf("%s (%dx)", target, count))
	}
	sort.Strings(out)
	return out
}

func (g *networkGuard) lookup(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	if err := g.Check("lookup", host); err != nil {
		return nil, err
	}
	return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
}

// installNetworkGuard routes every way the package opens connections through
// the guard: the bridge's own transports (dialOutbound, lookupOutbound),
// clients built on http.DefaultTransport, and, as a last line of defence, the
// default resolver, which every other dialer needs for a host name. A DNS
// query is refused even when the resolver itself listens on loopback: it
// would forward the question to the network.
func installNetworkGuard(g *networkGuard) {
	dialOutbound = func(ctx context.Context, dialer *net.Dialer, network, address string) (net.Conn, error) {
		if err := g.Check("dial", address); err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, address)
	}
	lookupOutbound = g.lookup
	plain := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	http.DefaultTransport.(*http.Transport).DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialOutbound(ctx, plain, network, address)
	}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return nil, g.refuse("dns query via", address)
		},
	}
}
