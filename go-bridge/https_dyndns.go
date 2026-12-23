package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// changeDynDNSSettings changes the settings that are given; nil, or an empty
// token, keeps the old one. It is one step under the lock, so that requests
// that name different settings do not undo each other.
func (b *Bridge) changeDynDNSSettings(provider, domain *string, token string) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	dynDNSCfgMu.Lock()
	defer dynDNSCfgMu.Unlock()
	if provider != nil {
		b.cfg.DynDNSProvider = strings.TrimSpace(*provider)
	}
	if domain != nil {
		b.cfg.DynDNSDomain = strings.TrimSpace(*domain)
	}
	if token = strings.TrimSpace(token); token != "" {
		b.cfg.DynDNSToken = token
	}
}

// selfSignedRenewBefore is how long before its end the certificate is made
// anew, so clients that trust it never meet an expired one.
const selfSignedRenewBefore = 30 * 24 * time.Hour

// ensureSelfSignedCert makes a 1-year ECDSA P-256 certificate when there is
// none, when it does not match its key, ends within selfSignedRenewBefore
// or does not cover every name in extraHosts (a DynDNS domain set later).
func ensureSelfSignedCert(certPath, keyPath string, extraHosts ...string) error {
	reason := selfSignedCertRenewalReason(certPath, keyPath, extraHosts)
	if reason == "" {
		return nil
	}
	log.Printf("[tls] making a new self-signed certificate: %s", reason)
	certPEM, keyPEM, err := newSelfSignedCert(extraHosts)
	if err != nil {
		return err
	}
	return writeCertPair(certPath, keyPath, certPEM, keyPEM)
}

// selfSignedCertRenewalReason says why the certificate must be made anew,
// or "" when it can stay.
func selfSignedCertRenewalReason(certPath, keyPath string, extraHosts []string) string {
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return "no usable certificate and key"
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return "certificate cannot be parsed"
	}
	// Without a set clock (no RTC, before NTP) the end date says nothing.
	if isClockSane() && time.Now().Add(selfSignedRenewBefore).After(cert.NotAfter) {
		return "it ends " + cert.NotAfter.Format(time.RFC3339)
	}
	for _, host := range selfSignedCertHosts(extraHosts) {
		if cert.VerifyHostname(host) != nil {
			return "it does not name " + host
		}
	}
	return ""
}

// selfSignedCertHosts lists the names and addresses the certificate must
// cover. A name a certificate cannot carry is left out (and logged when the
// certificate is made); failing on it stopped the bridge at start.
func selfSignedCertHosts(extraHosts []string) []string {
	hosts := []string{"localhost", "tiiny-bridge.local"}
	for _, h := range extraHosts {
		h = strings.TrimSpace(h)
		if net.ParseIP(h) != nil || isASCIIHostName(h) {
			hosts = append(hosts, strings.TrimSuffix(h, "."))
		} else if h != "" {
			log.Printf("[tls] %q left out of the certificate: not an ASCII host name", h)
		}
	}
	return hosts
}

func newSelfSignedCert(extraHosts []string) (certPEM, keyPEM []byte, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "tiiny-bridge"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  localCertIPs(),
	}
	for _, h := range selfSignedCertHosts(extraHosts) {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes}), nil
}

// writeCertPair writes both files through writeFileAtomic (temporary file,
// fsync, rename), so a crash never leaves a half-written file. A crash between
// the two renames leaves a pair that does not match, which the next check
// replaces.
func writeCertPair(certPath, keyPath string, certPEM, keyPEM []byte) error {
	if err := writeFileAtomic(keyPath, keyPEM, 0600); err != nil {
		return err
	}
	return writeFileAtomic(certPath, certPEM, 0644)
}

// autoTLSCheckInterval is how often the running bridge checks its
// self-signed certificate.
const autoTLSCheckInterval = 24 * time.Hour

// autoTLSCert serves the self-signed certificate of --tls-auto and swaps in
// a new one when the daily check makes it, so no restart is needed.
type autoTLSCert struct {
	certPath, keyPath string
	hosts             func() []string
	mu                sync.Mutex
	checked           time.Time
	cert              *tls.Certificate
}

// activeAutoTLS is the certificate the server uses, if --tls-auto made it.
// The monitor loop checks it once a day (renewAutoTLSIfDue).
var activeAutoTLS atomic.Pointer[autoTLSCert]

// startAutoTLS makes or checks the certificate and returns the TLS settings
// that serve it.
func (b *Bridge) startAutoTLS(certPath, keyPath string) (*tls.Config, error) {
	a := &autoTLSCert{certPath: certPath, keyPath: keyPath, hosts: b.autoTLSHosts, checked: time.Now()}
	if err := a.refresh(); err != nil {
		return nil, err
	}
	activeAutoTLS.Store(a)
	return &tls.Config{GetCertificate: a.getCertificate}, nil
}

func (b *Bridge) autoTLSHosts() []string {
	return []string{b.cfg.LocalDomain, b.dynDNSSettings().domain}
}

func (a *autoTLSCert) refresh() error {
	if err := ensureSelfSignedCert(a.certPath, a.keyPath, a.hosts()...); err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(a.certPath, a.keyPath)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.cert = &pair
	a.mu.Unlock()
	return nil
}

func (a *autoTLSCert) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cert == nil {
		return nil, errors.New("tls-auto certificate not loaded")
	}
	return a.cert, nil
}

// renewAutoTLSIfDue checks the served certificate when autoTLSCheckInterval
// has passed since the last check. A failed check keeps the old certificate.
func renewAutoTLSIfDue(now time.Time) {
	a := activeAutoTLS.Load()
	if a == nil {
		return
	}
	a.mu.Lock()
	due := now.Sub(a.checked) >= autoTLSCheckInterval || now.Before(a.checked)
	if due {
		a.checked = now
	}
	a.mu.Unlock()
	if !due {
		return
	}
	if err := a.refresh(); err != nil {
		log.Printf("[tls] certificate check failed, keeping the current one: %v", err)
	}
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

// dynDNSStatus shows the settings in force, which the last update only
// recorded if it ran with them: offline or without a set clock it did not.
// The WebUI fills its form from this and posts it back.
func (b *Bridge) dynDNSStatus() DynDNSStatus {
	settings, status := b.dynDNSSettings(), getDynDNSStatus()
	if status.Provider != settings.provider || status.Domain != settings.domain {
		status = DynDNSStatus{Provider: settings.provider, Domain: settings.domain}
	}
	status.TokenSet = settings.token != ""
	return status
}

// dynDNSSettingsRequest uses pointers so that a field the client did not send
// stays as it is; an empty value clears it. An empty token keeps the old one.
type dynDNSSettingsRequest struct {
	Provider *string `json:"provider"`
	Domain   *string `json:"domain"`
	Token    string  `json:"token"`
	TLSAuto  *bool   `json:"tls_auto"`
	Restart  bool    `json:"restart"`
}

// normalize checks the fields that were sent. The domain ends up in the init
// script, in update URLs, in the TLS certificate and, as the WireGuard
// endpoint, in client configs.
func (req *dynDNSSettingsRequest) normalize() bool {
	if req.Domain != nil {
		*req.Domain = strings.TrimSuffix(strings.TrimSpace(*req.Domain), ".")
		if *req.Domain != "" && !isASCIIHostName(*req.Domain) {
			return false
		}
	}
	return req.Provider == nil || !hasControlChars(*req.Provider)
}

// applyDynDNSSettings changes the runtime settings and returns the environment
// variables to persist for them.
func (b *Bridge) applyDynDNSSettings(req dynDNSSettingsRequest) map[string]string {
	b.changeDynDNSSettings(req.Provider, req.Domain, req.Token)
	updates := map[string]string{}
	if req.Provider != nil {
		updates["DYNDNS_PROVIDER"] = *req.Provider
	}
	if req.Domain != nil {
		updates["DYNDNS_DOMAIN"] = *req.Domain
	}
	if strings.TrimSpace(req.Token) != "" {
		updates["DYNDNS_TOKEN"] = req.Token
	}
	if req.TLSAuto != nil {
		updates["BRIDGE_TLS_AUTO"] = strconv.FormatBool(*req.TLSAuto)
	}
	return updates
}

func (b *Bridge) handleRouterDynDNS(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"dyndns":       b.dynDNSStatus(),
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
	var req dynDNSSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(normalizeErrorBytes(http.StatusBadRequest, []byte(`{"error":"invalid_request","message":"Invalid JSON body"}`)))
		return
	}
	if !req.normalize() {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_dyndns_domain",
			"domain must be an ASCII host name (an international name in its xn-- form) and provider must not contain control characters")
		return
	}
	persisted, pErr := persistInitEnvVars(b.applyDynDNSSettings(req))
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
			_ = execCommandRestart()
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"persisted":    persisted,
		"persist_note": note,
		"dyndns":       b.dynDNSStatus(),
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
