package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type DynDNSStatus struct {
	Provider   string `json:"provider,omitempty"`
	Domain     string `json:"domain,omitempty"`
	TokenSet   bool   `json:"token_set"`
	LastUpdate string `json:"last_update,omitempty"`
	LastResult string `json:"last_result,omitempty"`
	LastError  string `json:"last_error,omitempty"`
}

var dynDNSState struct {
	mu     sync.RWMutex
	status DynDNSStatus
}

// dynDNSCfgMu guards cfg.DynDNSProvider, DynDNSDomain and DynDNSToken, which
// POST /router/dyndns changes at run time. It is a leaf lock: nothing else
// is taken while it is held, so the secret scrubber may use it from any
// goroutine. The writer also holds b.state.mu, for the readers that read
// these fields under that lock.
var dynDNSCfgMu sync.RWMutex

// dynDNSSettings is a consistent copy of the DynDNS settings.
type dynDNSSettings struct {
	provider, domain, token string
}

func (b *Bridge) dynDNSSettings() dynDNSSettings {
	dynDNSCfgMu.RLock()
	defer dynDNSCfgMu.RUnlock()
	return dynDNSSettings{
		provider: strings.TrimSpace(b.cfg.DynDNSProvider),
		domain:   strings.TrimSpace(b.cfg.DynDNSDomain),
		token:    strings.TrimSpace(b.cfg.DynDNSToken),
	}
}

// setDynDNSSettings stores new settings; an empty token keeps the old one.
func (b *Bridge) setDynDNSSettings(provider, domain, token string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	dynDNSCfgMu.Lock()
	defer dynDNSCfgMu.Unlock()
	b.cfg.DynDNSProvider = strings.TrimSpace(provider)
	b.cfg.DynDNSDomain = strings.TrimSpace(domain)
	if token = strings.TrimSpace(token); token != "" {
		b.cfg.DynDNSToken = token
	}
}

// ensureSelfSignedCert generates a 1-year ECDSA P-256 certificate if certPath or keyPath does not exist.
func ensureSelfSignedCert(certPath, keyPath string, extraHosts ...string) error {
	if _, err := os.Stat(certPath); err == nil {
		if _, kErr := os.Stat(keyPath); kErr == nil {
			return nil
		}
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "tiiny-bridge"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", "tiiny-bridge.local"},
		IPAddresses:  localCertIPs(),
	}
	for _, h := range extraHosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if isASCIIHostName(h) {
			tmpl.DNSNames = append(tmpl.DNSNames, strings.TrimSuffix(h, "."))
		} else {
			// A certificate cannot carry it; failing here stopped the bridge.
			log.Printf("[tls] %q left out of the certificate: not an ASCII host name", h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return err
	}
	certOut, err := os.OpenFile(certPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer certOut.Close()
	if err := pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		return err
	}
	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return err
	}
	keyOut, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer keyOut.Close()
	return pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
}

func localCertIPs() []net.IP {
	ips := []net.IP{net.ParseIP("127.0.0.1")}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
			continue
		}
		if v4 := ipNet.IP.To4(); v4 != nil {
			ips = append(ips, v4)
		}
	}
	return ips
}

func buildDynDNSURL(provider, domain, token string) (string, error) {
	domain = strings.TrimSpace(domain)
	token = strings.TrimSpace(token)
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "duckdns":
		short := strings.TrimSuffix(domain, ".duckdns.org")
		return fmt.Sprintf("https://www.duckdns.org/update?domains=%s&token=%s&ip=", url.QueryEscape(short), url.QueryEscape(token)), nil
	case "dynv6":
		return fmt.Sprintf("https://dynv6.com/api/update?hostname=%s&token=%s&ipv4=auto&ipv6=auto", url.QueryEscape(domain), url.QueryEscape(token)), nil
	default:
		return "", fmt.Errorf("unsupported dyndns provider %q", provider)
	}
}

func (b *Bridge) updateDynDNSOnce(ctx context.Context) {
	settings := b.dynDNSSettings()
	provider, domain, token := settings.provider, settings.domain, settings.token

	dynDNSState.mu.Lock()
	dynDNSState.status.Provider = provider
	dynDNSState.status.Domain = domain
	dynDNSState.status.TokenSet = token != ""
	dynDNSState.mu.Unlock()

	if provider == "" || domain == "" || token == "" {
		return
	}
	u, err := buildDynDNSURL(provider, domain, token)
	if err != nil {
		dynDNSState.mu.Lock()
		dynDNSState.status.LastError = err.Error()
		dynDNSState.mu.Unlock()
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	resp, err := b.httpClient.Do(req)
	nowStr := time.Now().Format(time.RFC3339)
	dynDNSState.mu.Lock()
	defer dynDNSState.mu.Unlock()
	dynDNSState.status.LastUpdate = nowStr
	if err != nil {
		dynDNSState.status.LastError = scrubSecrets(err.Error())
		dynDNSState.status.LastResult = ""
		log.Printf("[dyndns] %s update failed: %v", provider, err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	txt := strings.TrimSpace(string(body))
	if resp.StatusCode >= 400 || (strings.EqualFold(provider, "duckdns") && !strings.HasPrefix(txt, "OK")) {
		dynDNSState.status.LastError = fmt.Sprintf("http=%d body=%s", resp.StatusCode, txt)
		dynDNSState.status.LastResult = ""
		log.Printf("[dyndns] %s rejected: %s", provider, dynDNSState.status.LastError)
		return
	}
	dynDNSState.status.LastResult = txt
	dynDNSState.status.LastError = ""
	log.Printf("[dyndns] %s updated %s -> %s", provider, domain, txt)
}

func (b *Bridge) startDynDNSLoop(ctx context.Context) {
	interval := b.cfg.DynDNSInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	b.updateDynDNSOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.updateDynDNSOnce(ctx)
		}
	}
}

func getDynDNSStatus() DynDNSStatus {
	dynDNSState.mu.RLock()
	defer dynDNSState.mu.RUnlock()
	return dynDNSState.status
}

func (b *Bridge) handleRouterDynDNS(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"dyndns":       getDynDNSStatus(),
			"tls_auto":     b.cfg.TLSAuto,
			"tls_enabled":  b.cfg.TLSAuto || (b.cfg.TLSCert != "" && b.cfg.TLSKey != ""),
			"offline_mode": b.cfg.OfflineMode,
		})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "GET, POST")
		return
	}
	var req struct {
		Provider string `json:"provider"`
		Domain   string `json:"domain"`
		Token    string `json:"token"`
		TLSAuto  *bool  `json:"tls_auto"`
		Restart  bool   `json:"restart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	// The domain ends up in the init script, in update URLs, in the TLS
	// certificate and, as the WireGuard endpoint, in client configs.
	req.Domain = strings.TrimSuffix(strings.TrimSpace(req.Domain), ".")
	if hasControlChars(req.Provider) || (req.Domain != "" && !isASCIIHostName(req.Domain)) {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_dyndns_domain",
			"domain must be an ASCII host name (an international name in its xn-- form) and provider must not contain control characters")
		return
	}
	updates := map[string]string{
		"DYNDNS_PROVIDER": req.Provider,
		"DYNDNS_DOMAIN":   req.Domain,
	}
	if strings.TrimSpace(req.Token) != "" {
		updates["DYNDNS_TOKEN"] = req.Token
	}
	b.setDynDNSSettings(req.Provider, req.Domain, req.Token)
	if req.TLSAuto != nil {
		if *req.TLSAuto {
			updates["BRIDGE_TLS_AUTO"] = "true"
		} else {
			updates["BRIDGE_TLS_AUTO"] = "false"
		}
	}
	persisted, pErr := persistInitEnvVars(updates)
	note := ""
	if pErr != nil {
		note = pErr.Error()
	}
	if s := b.dynDNSSettings(); s.provider != "" && s.domain != "" && s.token != "" && !b.cfg.OfflineMode {
		b.updateDynDNSOnce(r.Context())
	}
	if persisted && req.Restart {
		b.goSafe("dyndns-settings-restart", func() {
			time.Sleep(500 * time.Millisecond)
			_ = systemCommand("/etc/init.d/tiiny-bridge", "restart").Run()
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"persisted":    persisted,
		"persist_note": note,
		"dyndns":       getDynDNSStatus(),
		"restarting":   persisted && req.Restart,
	})
}

// isASCIIHostName reports whether h can go into a TLS certificate and an
// update URL: labels of 1 to 63 ASCII letters, digits and inner hyphens,
// 253 characters at most, one trailing dot allowed. The standard library has
// no IDNA conversion, so an international name must be given in its
// punycode (xn--) form.
func isASCIIHostName(h string) bool {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !isASCIIHostLabel(label) {
			return false
		}
	}
	return true
}

func isASCIIHostLabel(label string) bool {
	if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if c != '-' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}
