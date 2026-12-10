package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestCallDeviceBoundsReplySize(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/small" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte("z"), defaultDeviceResponseBytes+4096))
	}))
	defer device.Close()
	base, _ := url.Parse(device.URL)
	bridge := newRouteTestBridge(t, Config{})

	status, raw, err := bridge.callDevice(context.Background(), base, http.MethodGet, "/small", "", nil)
	if err != nil || status != http.StatusOK || string(raw) != `{"ok":true}` {
		t.Fatalf("small reply = %d %q %v", status, raw, err)
	}
	_, raw, err = bridge.callDevice(context.Background(), base, http.MethodGet, "/huge", "", nil)
	if err == nil || len(raw) > defaultDeviceResponseBytes+1 {
		t.Fatalf("oversized device reply was accepted: %d bytes, err %v", len(raw), err)
	}
}

func TestCallDeviceGivesUpOnAStalledReply(t *testing.T) {
	stall := make(chan struct{})
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"partial":`))
		w.(http.Flusher).Flush()
		select {
		case <-stall:
		case <-r.Context().Done():
		}
	}))
	defer device.Close()
	defer close(stall)
	previous := deviceCallTimeout
	deviceCallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { deviceCallTimeout = previous })
	base, _ := url.Parse(device.URL)
	bridge := newRouteTestBridge(t, Config{})

	done := make(chan error, 1)
	go func() {
		_, _, err := bridge.callDevice(context.Background(), base, http.MethodGet, "/stalled", "", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("a stalled reply was reported as success")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("a device that stalls after its headers blocks the caller forever (the monitor loop uses a context without a deadline)")
	}
}
