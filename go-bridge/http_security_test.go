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

func TestSafeDialBlocksPrivateAddressClasses(t *testing.T) {
	tests := []struct {
		name    string
		ip      string
		blocked bool
	}{
		{"IPv4 loopback", "127.0.0.1", true},
		{"RFC1918 10", "10.23.45.67", true},
		{"RFC1918 172", "172.20.0.1", true},
		{"RFC1918 192", "192.168.50.1", true},
		{"link local", "169.254.10.2", true},
		{"CGNAT start", "100.64.0.1", true},
		{"CGNAT end", "100.127.255.254", true},
		{"IPv6 loopback", "::1", true},
		{"IPv6 ULA", "fd12:3456::1", true},
		{"IPv6 link local", "fe80::1234", true},
		{"mapped IPv4 loopback", "::ffff:127.0.0.1", true},
		{"mapped IPv4 private", "::ffff:10.0.0.8", true},
		{"public IPv4", "203.0.113.8", false},
		{"public IPv6", "2001:4860:4860::8888", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dialed := false
			lookup := func(context.Context, string) ([]net.IPAddr, error) {
				return []net.IPAddr{{IP: net.ParseIP(test.ip)}}, nil
			}
			dial := func(context.Context, string, string) (net.Conn, error) {
				dialed = true
				left, right := net.Pipe()
				_ = right.Close()
				return left, nil
			}
			safeDial := safeDialContextFunc(false, lookup, dial)
			conn, err := safeDial(context.Background(), "tcp", "public.example:443")
			if conn != nil {
				_ = conn.Close()
			}
			if test.blocked {
				if err == nil || !strings.Contains(err.Error(), "private/local target") {
					t.Fatalf("blocked address error = %v", err)
				}
				if dialed {
					t.Fatal("blocked address was dialed")
				}
				return
			}
			if err != nil || !dialed {
				t.Fatalf("public address err=%v dialed=%v", err, dialed)
			}
		})
	}
}

func TestSafeDialForbidsOpenWebUIBackendPort(t *testing.T) {
	lookupCalled, dialCalled := false, false
	safeDial := safeDialContextFunc(
		false,
		func(context.Context, string) ([]net.IPAddr, error) {
			lookupCalled = true
			return []net.IPAddr{{IP: net.ParseIP("203.0.113.8")}}, nil
		},
		func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, context.Canceled
		},
	)

	_, err := safeDial(context.Background(), "tcp", "public.example:9891")
	if err == nil || !strings.Contains(err.Error(), "9891") {
		t.Fatalf("port 9891 error = %v", err)
	}
	if lookupCalled || dialCalled {
		t.Fatalf("forbidden port performed network work: lookup=%v dial=%v", lookupCalled, dialCalled)
	}
}

func TestSafePublicHTTPClientRejectsExcessiveRedirectChain(t *testing.T) {
	client := newSafePublicHTTPClient(time.Second, false)
	req, _ := http.NewRequest(http.MethodGet, "https://public.example/final", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = req
	}
	err := client.CheckRedirect(req, via)
	if err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("redirect limit error = %v", err)
	}
}

func TestValidatePublicFetchURLRejectsLocalTargets(t *testing.T) {
	blocked := []string{
		"http://localhost/",
		"http://router.local/",
		"http://service.internal/",
		"http://[::1]/",
		"http://[fd00::1]/",
		"http://[::ffff:10.0.0.1]/",
		"http://public.example:9891/",
		"file:///etc/hosts",
	}
	for _, raw := range blocked {
		if _, err := validatePublicFetchURL(raw, false); err == nil {
			t.Fatalf("local target was accepted: %s", raw)
		}
	}
	if _, err := validatePublicFetchURL("https://public.example/model", false); err != nil {
		t.Fatalf("public target rejected: %v", err)
	}
}

func TestOpenWebUIPortCheckIsNumeric(t *testing.T) {
	for _, port := range []string{"9891", "09891", "009891", "+9891", " 9891"} {
		if !isOpenWebUIBackendPort(port) {
			t.Errorf("isOpenWebUIBackendPort(%q) = false, want true", port)
		}
	}
	for _, port := range []string{"", "80", "443", "98910", "989", "http"} {
		if isOpenWebUIBackendPort(port) {
			t.Errorf("isOpenWebUIBackendPort(%q) = true, want false", port)
		}
	}

	dialed := false
	safeDial := safeDialContextFunc(
		true,
		func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("192.168.1.9")}}, nil
		},
		func(context.Context, string, string) (net.Conn, error) {
			dialed = true
			return nil, context.Canceled
		},
	)
	if _, err := safeDial(context.Background(), "tcp", "192.168.1.9:09891"); err == nil || !strings.Contains(err.Error(), "9891") || dialed {
		t.Fatalf("zero-padded backend port was dialed=%v err=%v", dialed, err)
	}
	if _, err := validatePublicFetchURL("http://192.168.1.9:09891/api", true); err == nil {
		t.Fatalf("zero-padded backend port passed URL validation")
	}
}
