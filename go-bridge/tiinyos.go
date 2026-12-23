package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// proxyTransparent relays a request to the device without rewriting its body,
// for --lan-passthrough and /webapp/<port>/. Both are reached through the
// bridge's own authentication, so the request is re-authenticated for the
// device (see setPassthroughAuth).
func (b *Bridge) proxyTransparent(w http.ResponseWriter, r *http.Request, targetHostPort string, overrideHost string) {
	b.serveTransparentProxy(w, r, targetHostPort, overrideHost, b.setPassthroughAuth)
}

// proxyTiinyOSCompat relays a request of the TiinyOS desktop client. Its
// listeners take no bridge credential: what the client sends is its own
// device session and goes to the device as it is. The bridge's device token
// is added to a request without a credential only when
// tiinyOSMayAddDeviceToken allows it.
func (b *Bridge) proxyTiinyOSCompat(w http.ResponseWriter, r *http.Request, targetHostPort string) {
	b.serveTransparentProxy(w, r, targetHostPort, "", func(pr *httputil.ProxyRequest) {
		if tiinyOSMayAddDeviceToken(pr.In) {
			b.injectDeviceTokenIfAbsent(pr)
		}
	})
}

// tiinyOSVirtualHostSuffixes are the host names the TiinyOS desktop sends to
// the box (api.tiiny, kb.api.tiiny, upgrade.api.tiiny, auth.api.tiiny.local,
// kb.tiiny.local, ...). Neither is a public domain, so a web page cannot make
// a browser send one of them through DNS rebinding.
var tiinyOSVirtualHostSuffixes = []string{"api.tiiny", "tiiny.local"}

// tiinyOSMayAddDeviceToken reports whether the vhost and upgrade relays may
// add the bridge's device token: only for a TiinyOS desktop request, never
// for a browser's cross-site or DNS-rebinding request, and never on a
// device system path, which the main listener keeps behind the admin token.
func tiinyOSMayAddDeviceToken(r *http.Request) bool {
	return !isBrowserCrossSiteRequest(r) && isTiinyOSCompatHost(r) && !isTiinyOSSystemPath(r.URL.Path)
}

// isBrowserCrossSiteRequest reports a request a web page made: browsers
// send Origin on cross-origin and on non-GET requests, and Sec-Fetch-Site on
// every request. The desktop client sends neither.
func isBrowserCrossSiteRequest(r *http.Request) bool {
	if len(r.Header.Values("Origin")) > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "", "none", "same-origin":
		return false
	}
	return true
}

// isTiinyOSCompatHost accepts a TiinyOS virtual host name or the IP literal
// of the address the listener accepted the connection on.
func isTiinyOSCompatHost(r *http.Request) bool {
	host := extractHostname(r.Host)
	for _, suffix := range tiinyOSVirtualHostSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	ip := net.ParseIP(host)
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ip != nil && ok && ip.Equal(local.IP)
}

// isTiinyOSSystemPath reports the paths the main listener treats as admin
// routes. The relay passes the path on verbatim and an upstream such as
// nginx merges slashes and resolves dot segments, so a path that is not
// canonical counts too, wherever its odd segment is, as do case variants.
func isTiinyOSSystemPath(p string) bool {
	lower := strings.ToLower(p)
	return hasNonCanonicalSegment(lower) || isAdminRoute(path.Clean("/"+lower))
}

// hasNonCanonicalSegment reports an empty, "." or ".." segment anywhere in
// the path (a single trailing slash is fine) or a backslash, which some
// servers read as a separator.
func hasNonCanonicalSegment(p string) bool {
	if strings.Contains(p, "\\") {
		return true
	}
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, segment := range segments {
		if segment == "." || segment == ".." || (segment == "" && i < len(segments)-1) {
			return true
		}
	}
	return false
}

func (b *Bridge) serveTransparentProxy(w http.ResponseWriter, r *http.Request, targetHostPort, overrideHost string, authenticate func(*httputil.ProxyRequest)) {
	b.serveReverseProxy(w, r, func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = "http"
		pr.Out.URL.Host = targetHostPort
		pr.Out.URL.Path = pr.In.URL.Path
		pr.Out.URL.RawQuery = pr.In.URL.RawQuery
		if overrideHost != "" {
			pr.Out.Host = overrideHost
		} else {
			pr.Out.Host = pr.In.Host
		}
		authenticate(pr)
	})
}

// setPassthroughAuth authenticates a passthrough request to the device. Once
// the bridge has a credential of its own, what the caller sent is a bridge
// credential: it is removed and the bridge's device token is attached, as on
// every other route. In open mode the caller's own device key is kept.
func (b *Bridge) setPassthroughAuth(pr *httputil.ProxyRequest) {
	if !b.bridgeAuthConfigured() {
		b.injectDeviceTokenIfAbsent(pr)
		return
	}
	pr.Out.Header.Del("Authorization")
	pr.Out.Header.Del("x-api-key")
	b.applyUpstreamAuth(pr.Out, pr.In)
}

// injectDeviceTokenIfAbsent adds the bridge's device token only when the
// client (e.g. TiinyOS) sent no credential of its own.
func (b *Bridge) injectDeviceTokenIfAbsent(pr *httputil.ProxyRequest) {
	if tok := b.auth.Get(); tok != "" &&
		pr.In.Header.Get("Authorization") == "" &&
		pr.In.Header.Get("x-api-key") == "" &&
		pr.In.Header.Get("Sec-WebSocket-Protocol") == "" {
		pr.Out.Header.Set("Authorization", "Bearer "+tok)
	}
}

// proxyUpgradeToTarget tunnels a protocol upgrade to the already rewritten
// upstream URL. Unlike proxyTransparent it serves the bridge's API routes, so
// what the caller sent to authenticate to the bridge never leaves it: the
// request is re-authenticated the same way the normal pipeline does it.
func (b *Bridge) proxyUpgradeToTarget(w http.ResponseWriter, r *http.Request, target *url.URL, hostHeader string) {
	b.serveReverseProxy(w, r, func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = target.Path
		pr.Out.URL.RawPath = target.RawPath
		pr.Out.URL.RawQuery = target.RawQuery
		pr.Out.Host = hostHeader
		if hostHeader == "" {
			pr.Out.Host = target.Host
		}
		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("x-api-key")
		b.applyUpstreamAuth(pr.Out, pr.In)
	})
}

func (b *Bridge) serveReverseProxy(w http.ResponseWriter, r *http.Request, rewrite func(*httputil.ProxyRequest)) {
	rp := &httputil.ReverseProxy{
		Transport:     b.httpClient.Transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			rewrite(pr)
			// The access checks read the path. An opaque request target has
			// none, and would be sent on in place of it, unchecked.
			pr.Out.URL.Opaque = ""
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = rw.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
		},
	}
	rp.ServeHTTP(w, r)
}

func (b *Bridge) resolveUpstreamTarget(upstreamPort string) (string, bool) {
	active := b.activeDeviceURL()
	if active == nil {
		return "", false
	}
	if upstreamPort != "" && upstreamPort != "80" {
		return net.JoinHostPort(active.Hostname(), upstreamPort), true
	}
	if upstreamPort == "" && active.Port() != "" {
		return active.Host, true
	}
	return net.JoinHostPort(active.Hostname(), "80"), true
}

// newTiinyOSVHostHandler relays the desktop's virtual-host requests (:80).
func (b *Bridge) newTiinyOSVHostHandler(upstreamPort string) http.Handler {
	return b.newTiinyOSRelayHandler(upstreamPort)
}

// newTiinyOSUpgradeHandler relays the firmware upgrade service (:5555) with
// the same token rule as the vhost relay.
func (b *Bridge) newTiinyOSUpgradeHandler(upstreamPort string) http.Handler {
	return b.newTiinyOSRelayHandler(upstreamPort)
}

// tiinyOSTunnelLimit caps the WebSocket tunnels each relay keeps open. A
// tunnel holds two goroutines, two sockets and two copy buffers; the
// desktop opens only a few (NPU load, running models).
const tiinyOSTunnelLimit = 8

func (b *Bridge) newTiinyOSRelayHandler(upstreamPort string) http.Handler {
	tunnels := make(chan struct{}, tiinyOSTunnelLimit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHostPort, ok := b.resolveUpstreamTarget(upstreamPort)
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"device_unconfigured","message":"TiinyOS compat requires --device-ip or --wifi-ip"}`)))
			return
		}
		if r.Header.Get("Upgrade") != "" {
			select {
			case tunnels <- struct{}{}:
				defer func() { <-tunnels }()
			default:
				writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "tiinyos_tunnels_busy", "too many open TiinyOS WebSocket tunnels")
				return
			}
		}
		b.proxyTiinyOSCompat(w, r, targetHostPort)
	})
}

func (b *Bridge) newTiinyOSDiscoveryHandler(upstreamDiscoveryPort string) http.Handler {
	if upstreamDiscoveryPort == "" {
		upstreamDiscoveryPort = "39218"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active := b.activeDeviceURL()
		if active == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable, []byte(`{"error":"device_unconfigured","message":"Discovery requires --device-ip or --wifi-ip"}`)))
			return
		}
		// Only the path and the query come from the caller: the text of its
		// request target could also change the host.
		box := &url.URL{Scheme: "http", Host: net.JoinHostPort(active.Hostname(), upstreamDiscoveryPort)}
		targetURL := joinUpstreamURL(box, r.URL.Path, r.URL.RawQuery)

		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		resp, err := b.httpClient.Do(upReq)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		defer resp.Body.Close()

		raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(normalizeErrorBytes(http.StatusBadGateway, []byte(err.Error())))
			return
		}
		if resp.StatusCode < 400 {
			routerHost := extractHostname(r.Host)
			boxIP := active.Hostname()
			if routerHost != "" && routerHost != boxIP {
				raw = replaceWholeAddress(raw, boxIP, routerHost)
			}
		}
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
	})
}

func relayUDPDiscoveryPacket(upstreamUDPAddr string, payload []byte, timeout time.Duration) ([]byte, error) {
	conn, err := net.DialTimeout("udp4", upstreamUDPAddr, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// tiinyOSUDPRelayLimit caps how many discovery packets are relayed at the
// same time. Each relay holds a goroutine and a UDP socket for up to its
// timeout, and discovery packets arrive unauthenticated from the LAN, so an
// unbounded relay could exhaust the router's memory and file descriptors.
const tiinyOSUDPRelayLimit = 8

type udpRelaySlots chan struct{}

func newUDPRelaySlots() udpRelaySlots {
	return make(udpRelaySlots, tiinyOSUDPRelayLimit)
}

// relayUDPDiscoveryInBackground runs relay in its own goroutine when a slot
// is free. When all slots are busy the packet is dropped (it returns false):
// discovery clients repeat their broadcast anyway.
func (b *Bridge) relayUDPDiscoveryInBackground(slots udpRelaySlots, relay func()) bool {
	select {
	case slots <- struct{}{}:
	default:
		return false
	}
	b.goSafe("tiinyos-udp-packet", func() {
		defer func() { <-slots }()
		relay()
	})
	return true
}

func (b *Bridge) startTiinyOSUDPRelay(ctx context.Context) {
	if b.cfg.TiinyOSUDPAddr == "" {
		return
	}
	pc, err := net.ListenPacket("udp4", b.cfg.TiinyOSUDPAddr)
	if err != nil {
		log.Printf("[tiinyos] UDP discovery relay listen failed on %s: %v", b.cfg.TiinyOSUDPAddr, err)
		return
	}
	b.goSafe("tiinyos-udp-close", func() {
		<-ctx.Done()
		_ = pc.Close()
	})
	log.Printf("[tiinyos] UDP discovery relay listening on %s", b.cfg.TiinyOSUDPAddr)

	slots := newUDPRelaySlots()
	buf := make([]byte, 2048)
	for {
		n, clientAddr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if n == 0 {
			continue
		}
		active := b.activeDeviceURL()
		if active == nil {
			continue
		}
		if udpAddr, ok := clientAddr.(*net.UDPAddr); ok && udpAddr.IP.String() == active.Hostname() {
			continue
		}
		addr := clientAddr
		reqData := append([]byte(nil), buf[:n]...)
		dst := net.JoinHostPort(active.Hostname(), "39217")
		b.relayUDPDiscoveryInBackground(slots, func() {
			reply, err := relayUDPDiscoveryPacket(dst, reqData, 1500*time.Millisecond)
			if err == nil && len(reply) > 0 {
				_, _ = pc.WriteTo(reply, addr)
			}
		})
	}
}

func (b *Bridge) startTiinyOSCompat(ctx context.Context) []*http.Server {
	b.goSafe("tiinyos-udp-loop", func() {
		b.startTiinyOSUDPRelay(ctx)
	}, GoSafeOptions{Restart: true})

	listeners := []struct {
		name    string
		addr    string
		handler http.Handler
	}{
		{"discovery", b.cfg.TiinyOSDiscoveryAddr, b.newTiinyOSDiscoveryHandler("39218")},
		{"vhost-http", b.cfg.TiinyOSHTTPAddr, b.newTiinyOSVHostHandler("80")},
		{"upgrade", b.cfg.TiinyOSUpgradeAddr, b.newTiinyOSUpgradeHandler("5555")},
	}

	pool := newConnPool(tiinyOSCompatConnLimit)
	var srvs []*http.Server
	for _, l := range listeners {
		if l.addr == "" {
			continue
		}
		s := newTiinyOSCompatServer(l.addr, l.handler)
		s.ConnState = pool.trackState
		srvs = append(srvs, s)
		name, addr, server := l.name, l.addr, s
		b.goSafe("tiinyos-"+name+"-listener", func() {
			log.Printf("[tiinyos] %s listener starting on %s", name, addr)
			if err := serveWithConnPool(server, pool); err != nil && err != http.ErrServerClosed {
				log.Printf("[tiinyos] %s listener failed on %s: %v", name, addr, err)
			}
		}, GoSafeOptions{Restart: true})
	}
	return srvs
}

// tiinyOSCompatConnLimit caps the open connections of all compat TCP
// listeners together (one shared pool). The listeners take no bridge
// credential, so without a cap any client that reaches them could hold
// connections until the router runs out of memory. A busy proxied
// connection or WebSocket tunnel costs about 100 KB (goroutines, bufio
// buffers, up to 20 KB of headers, 32 KB copy buffers and the upstream
// connection), so the worst case is about 3.2 MB for all of them. The
// desktop needs far fewer busy ones: its pooled per-host connections are
// idle most of the time. When the cap is full, the oldest idle keep-alive
// connection is closed for a new one; only busy connections make a new
// client wait.
const tiinyOSCompatConnLimit = 32

// newTiinyOSCompatServer mirrors the main server's limits. It sets no
// ReadTimeout or WriteTimeout: the deadline would stay on a hijacked
// connection and cut WebSocket tunnels, and firmware uploads are long.
func newTiinyOSCompatServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// serveWithConnPool serves server on its address with at most the pool's
// number of open connections. server.ConnState must be pool.trackState.
func serveWithConnPool(server *http.Server, pool *connPool) error {
	ln, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	return server.Serve(pool.listener(ln))
}

// connPool holds the connection slots of compat listeners and knows which
// of their connections are idle, so it can close one to make room.
type connPool struct {
	slots   chan struct{}
	idleNow chan struct{}
	mu      sync.Mutex
	idle    map[net.Conn]time.Time
}

func newConnPool(limit int) *connPool {
	return &connPool{
		slots:   make(chan struct{}, limit),
		idleNow: make(chan struct{}, 1),
		idle:    make(map[net.Conn]time.Time, limit),
	}
}

func (p *connPool) listener(ln net.Listener) net.Listener {
	return &connLimitListener{Listener: ln, pool: p, done: make(chan struct{})}
}

// trackState is the http.Server ConnState hook: it records which accepted
// connections wait idle for their next request.
func (p *connPool) trackState(c net.Conn, state http.ConnState) {
	p.mu.Lock()
	if state == http.StateIdle {
		p.idle[c] = time.Now()
	} else {
		delete(p.idle, c)
	}
	p.mu.Unlock()
	if state == http.StateIdle {
		select {
		case p.idleNow <- struct{}{}:
		default:
		}
	}
}

// acquire takes a slot. When none is free it closes the oldest idle
// connection, or waits until a connection closes or turns idle.
func (p *connPool) acquire(done <-chan struct{}) bool {
	for {
		select {
		case p.slots <- struct{}{}:
			return true
		default:
		}
		if p.closeOldestIdle() {
			continue
		}
		select {
		case p.slots <- struct{}{}:
			return true
		case <-p.idleNow:
		case <-done:
			return false
		}
	}
}

func (p *connPool) closeOldestIdle() bool {
	p.mu.Lock()
	var oldest net.Conn
	var since time.Time
	for c, t := range p.idle {
		if oldest == nil || t.Before(since) {
			oldest, since = c, t
		}
	}
	delete(p.idle, oldest)
	p.mu.Unlock()
	if oldest == nil {
		return false
	}
	_ = oldest.Close()
	return true
}

// connLimitListener hands out an accepted connection only once it holds a
// slot of its pool.
type connLimitListener struct {
	net.Listener
	pool *connPool
	done chan struct{}
	once sync.Once
}

func (l *connLimitListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if !l.pool.acquire(l.done) {
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	return &limitedConn{Conn: conn, release: func() { <-l.pool.slots }}, nil
}

func (l *connLimitListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// limitedConn frees its pool slot once, on the first Close.
type limitedConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// replaceWholeAddress replaces old in raw only where it stands as a whole
// address: the bytes on either side must not continue it, so the box IP
// 172.29.41.12 is not rewritten inside 172.29.41.121.
func replaceWholeAddress(raw []byte, old, repl string) []byte {
	needle := []byte(old)
	if len(needle) == 0 {
		return raw
	}
	colonContinues := strings.Contains(old, ":")
	var out []byte
	copied := 0
	for search := 0; search <= len(raw); {
		i := bytes.Index(raw[search:], needle)
		if i < 0 {
			break
		}
		start, end := search+i, search+i+len(needle)
		search = start + 1
		if isAddressBoundary(raw, start-1, colonContinues) && isAddressBoundary(raw, end, colonContinues) {
			out = append(append(out, raw[copied:start]...), repl...)
			copied, search = end, end
		}
	}
	if out == nil {
		return raw
	}
	return append(out, raw[copied:]...)
}

// isAddressBoundary reports whether raw[i] ends an address or host name
// (positions outside raw do). For an IPv6 address a colon continues it.
func isAddressBoundary(raw []byte, i int, colonContinues bool) bool {
	if i < 0 || i >= len(raw) {
		return true
	}
	c := raw[i]
	switch {
	case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return false
	case c == '.' || c == '-' || c == '_':
		return false
	case c == ':':
		return !colonContinues
	}
	return true
}
