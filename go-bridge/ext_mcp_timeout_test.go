package main

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// pinnedEchoRegistry registers the fake as server "srv" with every tool
// pinned, so later calls hit tools/call without a fetch.
func pinnedEchoRegistry(t *testing.T, fake http.Handler) *extRegistry {
	t.Helper()
	reg, _ := newTestExtRegistry(t, extMCPLAN, fake)
	in := extLANInput("srv")
	in.PinAll = true
	if _, err := reg.Upsert(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	return reg
}

// A tool that runs longer than the deadline is a per-call timeout: the
// request reached the server, so the server is not put into backoff.
func TestExtMCPToolTimeoutDoesNotBackOffTheServer(t *testing.T) {
	release := make(chan struct{})
	fake := newExtFake()
	fake.handle("tools/call", func(w http.ResponseWriter, _ extFakeRequest) {
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	})
	reg := pinnedEchoRegistry(t, fake)
	t.Cleanup(func() { close(release) }) // before the server closes

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, err := reg.Call(ctx, "ext_srv__echo", nil)
	if err == nil || errors.Is(err, errExtUnreachable) || !strings.Contains(err.Error(), "tool timed out after 30 s") {
		t.Fatalf("err = %v, want a per-call timeout that is not 'unreachable'", err)
	}
	if _, state := reg.Lookup("ext_srv__echo"); state != extToolReady {
		t.Fatalf("state after a tool timeout = %v, want ready (no backoff)", state)
	}
}

// A server that refuses the connection is unreachable and backs off.
func TestExtMCPDialFailureBacksOffTheServer(t *testing.T) {
	reg := pinnedEchoRegistry(t, newExtFake())
	dead := netip.MustParseAddrPort("127.0.0.1:1")
	extMCPClientFor = func(s extServerEntry) *http.Client {
		return newLANPinnedHTTPClient(time.Duration(s.TimeoutSec)*time.Second, dead)
	}
	if _, err := reg.Call(context.Background(), "ext_srv__echo", nil); !errors.Is(err, errExtUnreachable) {
		t.Fatalf("err = %v, want unreachable", err)
	}
	if _, state := reg.Lookup("ext_srv__echo"); state != extToolServerDown {
		t.Fatalf("state after a refused connection = %v, want server down", state)
	}
}

// timeout_sec covers the runner's longest command (600 s) plus the 60 s it
// waits for a terminal approval.
func TestExtMCPTimeoutLimitCoversARunnerCommand(t *testing.T) {
	for sec, ok := range map[int]bool{660: true, 661: false} {
		entry := extServerEntry{Name: "pc", URL: "http://192.168.1.50:9895/mcp", Network: "lan", Enabled: true, TimeoutSec: sec}
		if err := validateExtServer(&entry, extMCPLAN, ""); (err == nil) != ok {
			t.Errorf("timeout_sec %d: err = %v, want ok=%v", sec, err, ok)
		}
	}
}
