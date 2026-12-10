package main

import (
	"crypto/tls"
	"crypto/x509"
	"testing"
	"time"
)

func servedTestCert(t *testing.T, cfg *tls.Config) *x509.Certificate {
	t.Helper()
	pair, err := cfg.GetCertificate(&tls.ClientHelloInfo{ServerName: "tiiny-bridge.local"})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// A DynDNS domain set while the bridge runs reaches the served certificate
// at the next daily check, without a restart; between checks nothing is
// regenerated.
func TestAutoTLSServesARenewedCertificateWithoutARestart(t *testing.T) {
	certPath, keyPath := testCertPaths(t)
	bridge := newSettingsBridge(t) // offline: no DynDNS update is sent
	t.Cleanup(func() { activeAutoTLS.Store(nil) })

	cfg, err := bridge.startAutoTLS(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := servedTestCert(t, cfg).VerifyHostname("later.example.invalid"); err == nil {
		t.Fatal("the first certificate already names a domain that was never set")
	}

	bridge.setDynDNSSettings("dynv6", "later.example.invalid", "")
	renewAutoTLSIfDue(time.Now().Add(time.Hour))
	if err := servedTestCert(t, cfg).VerifyHostname("later.example.invalid"); err == nil {
		t.Fatal("the certificate was checked again before a day had passed")
	}
	renewAutoTLSIfDue(time.Now().Add(25 * time.Hour))
	if err := servedTestCert(t, cfg).VerifyHostname("later.example.invalid"); err != nil {
		t.Fatalf("the daily check did not serve the new name: %v", err)
	}
}
