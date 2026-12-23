package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// The /device.json relay replaces the box's address with the router's only
// where it stands as a whole address: a longer address that merely starts
// or ends with the same digits stays as it is.
func TestTiinyOSDiscoveryRewritesOnlyWholeAddresses(t *testing.T) {
	box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"127.0.0.1","gateway":"127.0.0.10","dns":"127.0.0.100","peer":"1127.0.0.1",` +
			`"url":"http://127.0.0.1:39218/device.json","list":["127.0.0.1"]}`))
	}))
	t.Cleanup(box.Close)
	u, _ := url.Parse(box.URL)
	b := newRouteTestBridge(t, Config{DeviceIP: u.Host, Timeout: 2 * time.Second})

	req := httptest.NewRequest(http.MethodGet, "/device.json", nil)
	req.Host = "198.51.100.7:39218"
	rec := httptest.NewRecorder()
	b.newTiinyOSDiscoveryHandler(u.Port()).ServeHTTP(rec, req)

	want := `{"ip":"198.51.100.7","gateway":"127.0.0.10","dns":"127.0.0.100","peer":"1127.0.0.1",` +
		`"url":"http://198.51.100.7:39218/device.json","list":["198.51.100.7"]}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("status %d, body\n%s\nwant\n%s", rec.Code, rec.Body.String(), want)
	}
}

// The relay asks the box and nobody else: only the path and the query of a
// request go into the address it calls. A target without a path still ends at
// the box.
func TestTiinyOSDiscoveryAlwaysAsksTheBox(t *testing.T) {
	box := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		box.Add(r.URL.RequestURI())
	}))
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	b := newRouteTestBridge(t, Config{DeviceIP: u.Host, Timeout: 2 * time.Second})

	for _, target := range []*url.URL{{Path: "/device.json", RawQuery: "v=1"}, {Opaque: "0"}} {
		req := lanTestRequest(http.MethodGet, "/", nil)
		req.URL = target
		b.newTiinyOSDiscoveryHandler(u.Port()).ServeHTTP(httptest.NewRecorder(), req)
	}

	if got := box.Take(); !equalStrings(got, []string{"/device.json?v=1", "/"}) {
		t.Fatalf("box received %q, want both requests", got)
	}
}

func TestReplaceWholeAddress(t *testing.T) {
	cases := []struct{ in, want string }{
		{"127.0.0.1", "R"},
		{"127.0.0.12", "127.0.0.12"},
		{"x127.0.0.1", "x127.0.0.1"},
		{"127.0.0.1.5", "127.0.0.1.5"},
		{"[127.0.0.1]:80 127.0.0.1/24", "[R]:80 R/24"},
		{"127.0.0.1127.0.0.1", "127.0.0.1127.0.0.1"},
		{"", ""},
	}
	for _, c := range cases {
		if got := string(replaceWholeAddress([]byte(c.in), "127.0.0.1", "R")); got != c.want {
			t.Errorf("replaceWholeAddress(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := string(replaceWholeAddress([]byte("[fe80::1]:80 fe80::1:5"), "fe80::1", "R")); got != "[R]:80 fe80::1:5" {
		t.Errorf("IPv6: got %q, want %q", got, "[R]:80 fe80::1:5")
	}
}
