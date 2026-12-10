package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// connCounter counts the connections a fake server accepted and how many of
// them are still open.
type connCounter struct {
	mu     sync.Mutex
	opened int
	open   map[net.Conn]bool
}

func (c *connCounter) track(conn net.Conn, state http.ConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch state {
	case http.StateNew:
		c.opened++
		c.open[conn] = true
	case http.StateClosed, http.StateHijacked:
		delete(c.open, conn)
	}
}

func (c *connCounter) counts() (opened, open int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened, len(c.open)
}

// Every web_fetch, web_search, agent http_request, webhook and HF lookup
// builds a fresh SSRF-checked client. Those clients must share a bounded
// connection pool: a private Transport per call left one keep-alive
// connection (two goroutines, buffers, TLS state) open for 90 s per call.
func TestSafePublicClientsDoNotGrowOpenConnections(t *testing.T) {
	counter := &connCounter{open: map[net.Conn]bool{}}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	server.Config.ConnState = counter.track
	server.Start()
	t.Cleanup(server.Close)

	const calls = 20
	for i := 0; i < calls; i++ {
		client := newSafePublicHTTPClient(2*time.Second, true)
		if i%2 == 1 {
			client = newPinnedHostHTTPClient(2*time.Second, "127.0.0.1", true)
		}
		resp, err := client.Get(server.URL + "/")
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	opened, open := counter.counts()
	if opened > 2 || open > 2 {
		t.Fatalf("%d sequential calls opened %d connections and left %d open; want at most 2", calls, opened, open)
	}
}

// The shared pool itself stays small and short-lived on the router.
func TestSharedSafeTransportIdlePoolIsBounded(t *testing.T) {
	for _, allowPrivate := range []bool{false, true} {
		transport := sharedSafeTransport(allowPrivate)
		if transport != sharedSafeTransport(allowPrivate) {
			t.Fatalf("allowPrivate=%v: each call built a new Transport", allowPrivate)
		}
		if transport.MaxIdleConns <= 0 || transport.MaxIdleConns > 8 ||
			transport.MaxIdleConnsPerHost <= 0 || transport.MaxIdleConnsPerHost > transport.MaxIdleConns {
			t.Fatalf("allowPrivate=%v: idle pool limits %d/%d are not bounded", allowPrivate, transport.MaxIdleConns, transport.MaxIdleConnsPerHost)
		}
		if transport.IdleConnTimeout <= 0 || transport.IdleConnTimeout > 30*time.Second {
			t.Fatalf("allowPrivate=%v: IdleConnTimeout = %v", allowPrivate, transport.IdleConnTimeout)
		}
	}
	if sharedSafeTransport(false) == sharedSafeTransport(true) {
		t.Fatal("public-only and private-allowed clients share one Transport")
	}
}
