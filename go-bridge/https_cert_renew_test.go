package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTestCertPair writes a self-signed pair that ends at notAfter and
// names the given hosts.
func writeTestCertPair(t *testing.T, certPath, keyPath string, notAfter time.Time, names ...string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "test"},
		NotBefore: notAfter.Add(-365 * 24 * time.Hour), NotAfter: notAfter, DNSNames: names,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestCert(t *testing.T, certPath string) *x509.Certificate {
	t.Helper()
	raw, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("%s holds no PEM block", certPath)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func testCertPaths(t *testing.T) (string, string) {
	dir := t.TempDir()
	return filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
}

func TestSelfSignedCertificateIsRenewedBeforeItExpires(t *testing.T) {
	certPath, keyPath := testCertPaths(t)
	writeTestCertPair(t, certPath, keyPath, time.Now().Add(10*24*time.Hour), "localhost", "tiiny-bridge.local", "tiiny.lan")

	if err := ensureSelfSignedCert(certPath, keyPath, "tiiny.lan"); err != nil {
		t.Fatal(err)
	}
	if cert := readTestCert(t, certPath); cert.NotAfter.Before(time.Now().Add(300 * 24 * time.Hour)) {
		t.Fatalf("a certificate ending %s was kept", cert.NotAfter)
	}
}

func TestSelfSignedCertificateGainsANameSetLater(t *testing.T) {
	certPath, keyPath := testCertPaths(t)
	if err := ensureSelfSignedCert(certPath, keyPath, "tiiny.lan"); err != nil {
		t.Fatal(err)
	}
	if err := ensureSelfSignedCert(certPath, keyPath, "tiiny.lan", "home.example.invalid", "192.0.2.9"); err != nil {
		t.Fatal(err)
	}
	cert := readTestCert(t, certPath)
	for _, host := range []string{"tiiny.lan", "home.example.invalid", "192.0.2.9"} {
		if err := cert.VerifyHostname(host); err != nil {
			t.Fatalf("renewed certificate does not cover %s: %v", host, err)
		}
	}
}

func TestSelfSignedCertificateThatFitsIsKept(t *testing.T) {
	certPath, keyPath := testCertPaths(t)
	if err := ensureSelfSignedCert(certPath, keyPath, "tiiny.lan"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(certPath)
	if err := ensureSelfSignedCert(certPath, keyPath, "TIINY.lan."); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(certPath); !bytes.Equal(before, after) {
		t.Fatal("a certificate that still fits was made anew")
	}
}

func TestSelfSignedCertificateWithAForeignKeyIsMadeAnew(t *testing.T) {
	certPath, keyPath := testCertPaths(t)
	otherCert, otherKey := testCertPaths(t)
	writeTestCertPair(t, certPath, keyPath, time.Now().Add(200*24*time.Hour), "localhost", "tiiny-bridge.local")
	writeTestCertPair(t, otherCert, otherKey, time.Now().Add(200*24*time.Hour), "localhost", "tiiny-bridge.local")
	foreign, _ := os.ReadFile(otherKey)
	if err := os.WriteFile(keyPath, foreign, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureSelfSignedCert(certPath, keyPath); err != nil {
		t.Fatal(err)
	}
	if cert := readTestCert(t, certPath); cert.SerialNumber.Cmp(big.NewInt(7)) == 0 {
		t.Fatal("a certificate that does not match its key was kept")
	}
}
