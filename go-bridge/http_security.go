package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errSSRFPrivateTarget names no address: see safeDialContextFunc.
var errSSRFPrivateTarget = errors.New("private/local target is blocked by SSRF policy")

type safeIPLookup func(context.Context, string) ([]net.IPAddr, error)
type safeDialContext func(context.Context, string, string) (net.Conn, error)

// dialOutbound and lookupOutbound are the only doors through which the
// bridge's own transports reach the network. They are variables so that the
// test binary can refuse every non-loopback target (see testmain_test.go).
var (
	dialOutbound = func(ctx context.Context, dialer *net.Dialer, network, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, address)
	}
	lookupOutbound safeIPLookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return net.DefaultResolver.LookupIPAddr(ctx, host)
	}
)

// outboundDialContext adapts a dialer to a DialContext that goes through
// dialOutbound.
func outboundDialContext(dialer *net.Dialer) safeDialContext {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialOutbound(ctx, dialer, network, address)
	}
}

// The SSRF-checked clients are built once per call (web_fetch, web_search,
// agent http_request, webhooks, HF lookups), so they share one Transport per
// policy. A private Transport per call kept its keep-alive connection, two
// goroutines and their buffers alive for 90 s after the client was dropped.
// The shared idle pool is small and short-lived to fit the router's RAM.
const (
	safeTransportMaxIdle        = 4
	safeTransportMaxIdlePerHost = 2
	safeTransportIdleTimeout    = 30 * time.Second
)

var (
	safeTransportOnce [2]sync.Once
	safeTransports    [2]*http.Transport
)

// sharedSafeTransport returns the process-wide Transport for one policy. Its
// dial and lookup go through dialOutbound and lookupOutbound at call time.
func sharedSafeTransport(allowPrivate bool) *http.Transport {
	index := 0
	if allowPrivate {
		index = 1
	}
	safeTransportOnce[index].Do(func() {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		lookup := func(ctx context.Context, host string) ([]net.IPAddr, error) { return lookupOutbound(ctx, host) }
		transport := newSafeTransport(allowPrivate, lookup, outboundDialContext(dialer))
		transport.MaxIdleConns = safeTransportMaxIdle
		transport.MaxIdleConnsPerHost = safeTransportMaxIdlePerHost
		transport.IdleConnTimeout = safeTransportIdleTimeout
		safeTransports[index] = transport
	})
	return safeTransports[index]
}

func newSafePublicHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	return newSafeHTTPClient(timeout, allowPrivate, sharedSafeTransport(allowPrivate))
}

// newSafePublicHTTPClientWithDial builds a client with its own Transport
// around the given lookup and dial; tests use it to fake the network.
func newSafePublicHTTPClientWithDial(timeout time.Duration, allowPrivate bool, lookup safeIPLookup, dial safeDialContext) *http.Client {
	return newSafeHTTPClient(timeout, allowPrivate, newSafeTransport(allowPrivate, lookup, dial))
}

func newSafeTransport(allowPrivate bool, lookup safeIPLookup, dial safeDialContext) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = safeDialContextFunc(allowPrivate, lookup, dial)
	return transport
}

func newSafeHTTPClient(timeout time.Duration, allowPrivate bool, transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			_, err := validatePublicFetchURL(req.URL.String(), allowPrivate)
			return err
		},
	}
}

func newFixedHostHTTPClient(timeout time.Duration, allowedHost string) *http.Client {
	return newPinnedHostHTTPClient(timeout, allowedHost, false)
}

func newPinnedHostHTTPClient(timeout time.Duration, allowedHost string, allowPrivate bool) *http.Client {
	client := newSafePublicHTTPClient(timeout, allowPrivate)
	checkRedirect := client.CheckRedirect
	allowedHost = strings.ToLower(strings.TrimSpace(allowedHost))
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return err
		}
		if !strings.EqualFold(req.URL.Hostname(), allowedHost) {
			return fmt.Errorf("redirect outside %s is blocked", allowedHost)
		}
		return nil
	}
	return client
}

func safeDialContextFunc(allowPrivate bool, lookup safeIPLookup, dial safeDialContext) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if isOpenWebUIBackendPort(port) {
			return nil, fmt.Errorf("port 9891 is forbidden by SSRF policy")
		}
		addresses, err := lookupHostAddresses(ctx, host, lookup)
		if err != nil {
			return nil, err
		}
		for _, address := range addresses {
			if !allowPrivate && isBlockedSSRFIP(address.IP) {
				// The caller (often a model through web_fetch) sees only a
				// generic refusal, so the router's resolver is no LAN DNS
				// oracle; the address goes to the local debug log.
				logEvent("debug", "ssrf_blocked", "private/local target refused", map[string]any{"host": host, "ip": address.IP.String()})
				return nil, errSSRFPrivateTarget
			}
		}
		var lastErr error
		for _, address := range addresses {
			connection, dialErr := dial(ctx, network, net.JoinHostPort(address.IP.String(), port))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("no addresses for %s", host)
		}
		return nil, lastErr
	}
}

// isOpenWebUIBackendPort compares numerically: the dialer accepts "09891" and
// "+9891" as port 9891, so a string comparison can be bypassed.
func isOpenWebUIBackendPort(port string) bool {
	number, err := strconv.Atoi(strings.TrimSpace(port))
	return err == nil && strconv.Itoa(number) == openWebUIPort
}

func lookupHostAddresses(ctx context.Context, host string, lookup safeIPLookup) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	addresses, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	return addresses, nil
}

// localInterfaceAddrs lists this host's interface addresses; tests replace it.
var localInterfaceAddrs = net.InterfaceAddrs

// The router's own addresses are refreshed at most this often, and at most
// this many are kept.
const (
	localAddrCacheTTL = 30 * time.Second
	maxLocalAddrs     = 64
)

var localAddrCache struct {
	mu      sync.Mutex
	fetched time.Time
	nets    []*net.IPNet
}

// isLocalInterfaceIP reports whether ip belongs to this host: an address of
// one of its interfaces, or a host on the on-link prefix of a global IPv6
// interface address. The router's WAN address and the global IPv6 addresses
// on br-lan are public by every other test, but a connection to them reaches
// the router itself (through lo) or a LAN device, never the internet.
func isLocalInterfaceIP(ip net.IP) bool {
	for _, network := range cachedLocalAddrs() {
		if network.IP.Equal(ip) {
			return true
		}
		if isOnLinkGlobalIPv6(network) && network.Contains(ip) {
			return true
		}
	}
	return false
}

// isOnLinkGlobalIPv6 accepts a global IPv6 interface prefix of /48 or longer;
// a shorter one would block a large part of the internet.
func isOnLinkGlobalIPv6(network *net.IPNet) bool {
	ones, bits := network.Mask.Size()
	return network.IP.To4() == nil && network.IP.IsGlobalUnicast() && bits == 128 && ones >= 48
}

// cachedLocalAddrs returns the interface addresses, read again once the cache
// is older than localAddrCacheTTL. A failed read keeps the last list, so an
// error never empties the deny-list.
func cachedLocalAddrs() []*net.IPNet {
	localAddrCache.mu.Lock()
	defer localAddrCache.mu.Unlock()
	if !localAddrCache.fetched.IsZero() && time.Since(localAddrCache.fetched) < localAddrCacheTTL {
		return localAddrCache.nets
	}
	localAddrCache.fetched = time.Now()
	addrs, err := localInterfaceAddrs()
	if err != nil {
		return localAddrCache.nets
	}
	nets := make([]*net.IPNet, 0, len(addrs))
	for _, addr := range addrs {
		if network, ok := addr.(*net.IPNet); ok && len(nets) < maxLocalAddrs {
			nets = append(nets, network)
		}
	}
	localAddrCache.nets = nets
	return nets
}

// resetLocalAddrCache forgets the cached list; expireLocalAddrCache keeps it
// but makes the next check read the interfaces again.
func resetLocalAddrCache() {
	localAddrCache.mu.Lock()
	localAddrCache.fetched, localAddrCache.nets = time.Time{}, nil
	localAddrCache.mu.Unlock()
}

func expireLocalAddrCache() {
	localAddrCache.mu.Lock()
	localAddrCache.fetched = time.Time{}
	localAddrCache.mu.Unlock()
}
