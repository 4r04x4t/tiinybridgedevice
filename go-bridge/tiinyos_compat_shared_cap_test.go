package main

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
)

// startCompatVHostAndUpgrade starts the real compat listeners with the
// vhost (:80) and upgrade (:5555) relays on free loopback ports.
func startCompatVHostAndUpgrade(t *testing.T) (vhostAddr, upgradeAddr string) {
	t.Helper()
	vhostAddr, upgradeAddr = freeLoopbackAddr(t), freeLoopbackAddr(t)
	b := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", Timeout: 2 * time.Second,
		TiinyOSHTTPAddr: vhostAddr, TiinyOSUpgradeAddr: upgradeAddr})
	ctx, cancel := context.WithCancel(context.Background())
	srvs := b.startTiinyOSCompat(ctx)
	t.Cleanup(func() {
		cancel()
		for _, s := range srvs {
			_ = s.Close()
		}
	})
	return vhostAddr, upgradeAddr
}

// dialWhenListening dials addr until the listener is up.
func dialWhenListening(t *testing.T, addr string) net.Conn {
	t.Helper()
	var conn net.Conn
	waitFor(t, "the compat listener on "+addr, func() bool {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		conn = c
		return err == nil
	})
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// firstClosed reports, within wait, whether the bridge closed one of conns.
func firstClosed(conns []net.Conn, wait time.Duration) bool {
	closed := make(chan struct{}, len(conns))
	for _, c := range conns {
		_ = c.SetReadDeadline(time.Now().Add(wait))
		go func(c net.Conn) {
			if _, err := c.Read(make([]byte, 1)); err != nil && !isTimeout(err) {
				closed <- struct{}{}
			}
		}(c)
	}
	select {
	case <-closed:
		return true
	case <-time.After(wait + 500*time.Millisecond):
		return false
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// The compat listeners share one connection budget, so their worst-case
// memory is bounded once and not once per listener: a new client of the
// upgrade relay takes the slot of an idle connection of the vhost relay
// when the shared cap is full.
func TestTiinyOSCompatListenersShareOneConnectionCap(t *testing.T) {
	vhostAddr, upgradeAddr := startCompatVHostAndUpgrade(t)
	var idle []net.Conn
	for i := 0; i < tiinyOSCompatConnLimit; i++ {
		conn := dialWhenListening(t, vhostAddr)
		if err := keepAliveRequest(conn, fmt.Sprintf("p%d.api.tiiny", i)); err != nil {
			t.Fatalf("keep-alive request %d: %v", i, err)
		}
		idle = append(idle, conn)
	}

	conn := dialWhenListening(t, upgradeAddr)
	if err := keepAliveRequest(conn, "upgrade.api.tiiny:5555"); err != nil {
		t.Fatalf("upgrade relay request: %v", err)
	}
	if !firstClosed(idle, 2*time.Second) {
		t.Fatal("no idle vhost connection was closed for the upgrade client: the listeners do not share one cap")
	}
}
