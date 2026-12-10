package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// freeLoopbackAddr returns a loopback address with a port nothing listens on.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// startCompatRelay starts the real compat listeners with only the vhost
// relay enabled, in front of a stand-in device, and waits until it accepts.
func startCompatRelay(t *testing.T) string {
	t.Helper()
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(device.Close)
	target, _ := url.Parse(device.URL)
	addr := freeLoopbackAddr(t)
	b := newRouteTestBridge(t, Config{DeviceIP: target.Host, Timeout: 2 * time.Second, TiinyOSHTTPAddr: addr})
	ctx, cancel := context.WithCancel(context.Background())
	srvs := b.startTiinyOSCompat(ctx)
	t.Cleanup(func() {
		cancel()
		for _, s := range srvs {
			_ = s.Close()
		}
	})
	waitFor(t, "the compat relay to listen", func() bool {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return addr
}

// keepAliveRequest sends one request on conn and reads the whole reply, so
// the connection is idle afterwards and stays open.
func keepAliveRequest(conn net.Conn, host string) error {
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(conn, "GET /kb/status HTTP/1.1\r\nHost: %s\r\n\r\n", host); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// The desktop keeps a pooled keep-alive connection per virtual host (18 of
// them on :80). Idle connections must not hold the connection cap: when it
// is full, the oldest idle one is closed so a new client is served at once.
func TestTiinyOSCompatIdleConnectionsDoNotBlockNewClients(t *testing.T) {
	addr := startCompatRelay(t)
	for i := 0; i < tiinyOSCompatConnLimit; i++ {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := keepAliveRequest(conn, fmt.Sprintf("p%d.api.tiiny", i)); err != nil {
			t.Fatalf("keep-alive request %d: %v", i, err)
		}
	}

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial over the cap: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := keepAliveRequest(conn, "kb.api.tiiny"); err != nil {
		t.Fatalf("a new client waited behind idle keep-alive connections: %v", err)
	}
}
