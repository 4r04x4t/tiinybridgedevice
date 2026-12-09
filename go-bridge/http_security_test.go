package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSafePublicHTTPClientRejectsLoopbackRedirect(t *testing.T) {
	var loopbackHits atomic.Int32
	loopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopbackHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer loopback.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loopback.URL, http.StatusFound)
	}))
	defer redirector.Close()

	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("203.0.113.8")}}, nil
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, redirector.Listener.Addr().String())
	}
	client := newSafePublicHTTPClientWithDial(time.Second, false, lookup, dial)
	_, port, _ := net.SplitHostPort(redirector.Listener.Addr().String())
	_, err := client.Get("http://public.example:" + port + "/start")
	if err == nil {
		t.Fatal("loopback redirect unexpectedly succeeded")
	}
	if loopbackHits.Load() != 0 {
		t.Fatal("loopback redirect target was reached")
	}
}

func TestSafePublicHTTPClientRejectsMixedPublicPrivateDNS(t *testing.T) {
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("203.0.113.8")},
			{IP: net.ParseIP("127.0.0.1")},
		}, nil
	}
	var dialed atomic.Bool
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialed.Store(true)
		return nil, context.Canceled
	}
	client := newSafePublicHTTPClientWithDial(time.Second, false, lookup, dial)
	_, err := client.Get("http://public.example/resource")
	if err == nil || !strings.Contains(err.Error(), "private/local target") {
		t.Fatalf("mixed DNS error = %v", err)
	}
	if dialed.Load() {
		t.Fatal("dial occurred before all DNS answers were validated")
	}
}

func TestFixedHostClientRejectsRedirectAwayFromHuggingFace(t *testing.T) {
	client := newFixedHostHTTPClient(time.Second, "huggingface.co")
	target, _ := url.Parse("http://127.0.0.1/private")
	request := &http.Request{URL: target}
	via, _ := http.NewRequest(http.MethodGet, "https://huggingface.co/api/models", nil)
	err := client.CheckRedirect(request, []*http.Request{via})
	if err == nil {
		t.Fatal("redirect away from fixed Hugging Face host was accepted")
	}
}
