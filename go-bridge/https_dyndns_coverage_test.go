package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSelfSignedCertificateAndDynDNSURLs(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "bridge.crt")
	keyPath := filepath.Join(dir, "bridge.key")
	if err := ensureSelfSignedCert(certPath, keyPath, "bridge.example", "192.0.2.10"); err != nil {
		t.Fatal(err)
	}
	certRaw, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certRaw)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.DNSNames) == 0 || len(cert.IPAddresses) == 0 {
		t.Fatalf("certificate SANs dns=%v ips=%v", cert.DNSNames, cert.IPAddresses)
	}
	if err := ensureSelfSignedCert(certPath, keyPath); err != nil {
		t.Fatalf("existing certificate = %v", err)
	}

	duck, err := buildDynDNSURL("duckdns", "home.duckdns.org", "token value")
	if err != nil || !strings.Contains(duck, "domains=home") || !strings.Contains(duck, "token=token+value") {
		t.Fatalf("duck URL = %q, %v", duck, err)
	}
	dynv6, err := buildDynDNSURL("dynv6", "home.example", "token")
	if err != nil || !strings.Contains(dynv6, "hostname=home.example") {
		t.Fatalf("dynv6 URL = %q, %v", dynv6, err)
	}
	if _, err := buildDynDNSURL("other", "home.example", "token"); err == nil {
		t.Fatal("unsupported DynDNS provider accepted")
	}
	if len(localCertIPs()) == 0 {
		t.Fatal("local certificate addresses are empty")
	}
}

func TestDynDNSUpdateStateTransitions(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		DynDNSProvider: "duckdns",
		DynDNSDomain:   "home.duckdns.org",
		DynDNSToken:    "token",
	})
	mode := "success"
	bridge.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch mode {
		case "network":
			return nil, errors.New("network unavailable")
		case "reject":
			return telegramHTTPResponse(req, "KO"), nil
		default:
			return telegramHTTPResponse(req, "OK updated"), nil
		}
	})}

	bridge.updateDynDNSOnce(context.Background())
	success := getDynDNSStatus()
	if !success.TokenSet || success.LastResult == "" || success.LastError != "" {
		t.Fatalf("success status = %#v", success)
	}
	mode = "reject"
	bridge.updateDynDNSOnce(context.Background())
	rejected := getDynDNSStatus()
	if rejected.LastError == "" || rejected.LastResult != "" {
		t.Fatalf("reject status = %#v", rejected)
	}
	mode = "network"
	bridge.updateDynDNSOnce(context.Background())
	failed := getDynDNSStatus()
	if !strings.Contains(failed.LastError, "network unavailable") {
		t.Fatalf("network status = %#v", failed)
	}

	bridge.cfg.DynDNSProvider = "invalid"
	bridge.updateDynDNSOnce(context.Background())
	if !strings.Contains(getDynDNSStatus().LastError, "unsupported") {
		t.Fatalf("provider status = %#v", getDynDNSStatus())
	}
	bridge.cfg.DynDNSProvider = ""
	bridge.updateDynDNSOnce(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bridge.cfg.DynDNSInterval = time.Second
	bridge.startDynDNSLoop(ctx)
}

func TestDynDNSRouterHandlerBranches(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{OfflineMode: true})
	assertHandlerStatus(t, http.MethodGet, "/router/dyndns", "", http.StatusOK, bridge.handleRouterDynDNS)
	assertHandlerStatus(t, http.MethodDelete, "/router/dyndns", "", http.StatusMethodNotAllowed, bridge.handleRouterDynDNS)
	assertHandlerStatus(t, http.MethodPost, "/router/dyndns", `{`, http.StatusBadRequest, bridge.handleRouterDynDNS)
	assertHandlerStatus(t, http.MethodPost, "/router/dyndns",
		`{"provider":"duckdns","domain":"home.duckdns.org","tls_auto":true}`,
		http.StatusOK, bridge.handleRouterDynDNS)

	rec := httptest.NewRecorder()
	bridge.handleRouterDynDNS(rec, httptest.NewRequest(http.MethodGet, "/router/dyndns", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tls_enabled") {
		t.Fatalf("DynDNS GET = %d %s", rec.Code, rec.Body.String())
	}
}
