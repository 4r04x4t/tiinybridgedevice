package main

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// A DynDNS domain that is not an ASCII host name cannot go into a TLS
// certificate. It used to be saved, and with TLS-auto on the bridge then
// failed at every start.
func TestDynDNSSettingsRejectANonASCIIDomain(t *testing.T) {
	bridge := newSettingsBridge(t)
	for _, domain := range []string{"bücher.dynv6.net", "-home.dynv6.net", "home..dynv6.net", "home_1.dynv6.net", strings.Repeat("a", 64) + ".dynv6.net"} {
		body := `{"provider":"dynv6","domain":"` + domain + `","token":"dyndns-placeholder"}`
		rec := serveHandler(bridge.handleRouterDynDNS, http.MethodPost, "/router/dyndns", body)
		assertOpenAIErrorReply(t, rec, http.StatusBadRequest, "invalid_dyndns_domain")
		if got := bridge.dynDNSSettings().domain; got != "" {
			t.Fatalf("%q: a rejected domain was stored as %q", domain, got)
		}
	}
	for _, domain := range []string{"xn--bcher-kva.dynv6.net", "Home-1.duckdns.org.", ""} {
		body := `{"provider":"dynv6","domain":"` + domain + `","token":"dyndns-placeholder"}`
		if rec := serveHandler(bridge.handleRouterDynDNS, http.MethodPost, "/router/dyndns", body); rec.Code != http.StatusOK {
			t.Fatalf("%q: status = %d: %s", domain, rec.Code, rec.Body.String())
		}
	}
}

// A bad name saved before the check existed must not stop the bridge: the
// certificate is made without it.
func TestSelfSignedCertificateSkipsAnInvalidHostName(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := ensureSelfSignedCert(certPath, keyPath, "tiiny.lan", "bücher.example.invalid", "192.0.2.7"); err != nil {
		t.Fatalf("certificate generation failed: %v", err)
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Join(cert.DNSNames, " ")
	if !strings.Contains(names, "tiiny.lan") || strings.Contains(names, "bücher") {
		t.Fatalf("DNS names = %v", cert.DNSNames)
	}
	if err := cert.VerifyHostname("192.0.2.7"); err != nil {
		t.Fatalf("IP SAN missing: %v", err)
	}
}
