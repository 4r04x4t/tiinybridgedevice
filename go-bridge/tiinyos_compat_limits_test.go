package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The compat servers take unauthenticated connections, so they get the
// same idle and header limits as the main server, with a smaller header cap.
func TestTiinyOSCompatServerHasIdleAndHeaderLimits(t *testing.T) {
	s := newTiinyOSCompatServer("127.0.0.1:0", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v, want 10s", s.ReadHeaderTimeout)
	}
	if s.IdleTimeout != 120*time.Second {
		t.Fatalf("IdleTimeout = %v, want 120s", s.IdleTimeout)
	}
	if s.MaxHeaderBytes != 16<<10 {
		t.Fatalf("MaxHeaderBytes = %d, want %d", s.MaxHeaderBytes, 16<<10)
	}
	// A read timeout would cut WebSocket tunnels and firmware uploads.
	if s.ReadTimeout != 0 || s.WriteTimeout != 0 {
		t.Fatalf("ReadTimeout = %v, WriteTimeout = %v, want none", s.ReadTimeout, s.WriteTimeout)
	}
}

// The connection limit holds a further connection back until an accepted
// one is closed.
func TestTiinyOSCompatListenerLimitsOpenConnections(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln := newConnPool(1).listener(raw)
	t.Cleanup(func() { _ = ln.Close() })

	for i := 0; i < 2; i++ {
		c, err := net.DialTimeout("tcp", raw.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		t.Cleanup(func() { _ = c.Close() })
	}
	first, err := ln.Accept()
	if err != nil {
		t.Fatalf("first accept: %v", err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	select {
	case c := <-accepted:
		_ = c.Close()
		t.Fatal("a second connection was accepted while the limit of 1 was in use")
	case <-time.After(300 * time.Millisecond):
	}

	_ = first.Close()
	_ = first.Close() // a second Close must not free a second slot
	select {
	case c := <-accepted:
		_ = c.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("the held-back connection was not accepted after the first one closed")
	}
}

// heldTunnelBox is a stand-in device that accepts WebSocket upgrades and
// keeps each tunnel open until the client closes it.
func heldTunnelBox(t *testing.T) *httptest.Server {
	t.Helper()
	box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isWebSocketUpgrade(r) {
			_, _ = w.Write([]byte("ok"))
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(io.Discard, rw)
	}))
	t.Cleanup(box.Close)
	return box
}

func openTunnel(t *testing.T, relayAddr string) (net.Conn, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: p8800.api.tiiny\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read tunnel status: %v", err)
	}
	return conn, status
}

// Each WebSocket tunnel holds two goroutines, two sockets and two copy
// buffers, so the relay keeps a fixed number of them open and refuses
// further upgrades with a 503 while ordinary requests still pass.
func TestTiinyOSRelayCapsWebSocketTunnels(t *testing.T) {
	box := heldTunnelBox(t)
	u, _ := url.Parse(box.URL)
	b := newRouteTestBridge(t, Config{DeviceIP: u.Hostname(), Timeout: 2 * time.Second})
	relay := httptest.NewServer(b.newTiinyOSVHostHandler(u.Port()))
	t.Cleanup(relay.Close)
	relayAddr := strings.TrimPrefix(relay.URL, "http://")

	var tunnels []net.Conn
	for i := 0; i < tiinyOSTunnelLimit; i++ {
		conn, status := openTunnel(t, relayAddr)
		if !strings.Contains(status, "101") {
			t.Fatalf("tunnel %d: status %q, want 101", i, status)
		}
		tunnels = append(tunnels, conn)
	}
	if _, status := openTunnel(t, relayAddr); !strings.Contains(status, "503") {
		t.Fatalf("tunnel over the limit: status %q, want 503", status)
	}
	resp, err := http.Get(relay.URL + "/kb/status")
	if err != nil {
		t.Fatalf("plain request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plain request while tunnels are full: status %d, want 200", resp.StatusCode)
	}

	_ = tunnels[0].Close()
	waitFor(t, "a tunnel slot to be freed", func() bool {
		conn, status := openTunnel(t, relayAddr)
		_ = conn.Close()
		return strings.Contains(status, "101")
	})
}
