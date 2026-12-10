package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const testDeviceToken = "device-token-placeholder"

// authRecordingOpenWebUI is a fake device that serves OpenWebUI and the Tiiny
// device login on one port and records the Authorization header of every
// request, so a test can prove the device token never reaches OpenWebUI.
type authRecordingOpenWebUI struct {
	mu           sync.Mutex
	rejectSignIn bool
	auth         map[string][]string // path -> Authorization headers seen
	deviceLogins int
}

func newAuthRecordingOpenWebUI(rejectSignIn bool) *authRecordingOpenWebUI {
	return &authRecordingOpenWebUI{rejectSignIn: rejectSignIn, auth: map[string][]string{}}
}

func (f *authRecordingOpenWebUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth[r.URL.Path] = append(f.auth[r.URL.Path], r.Header.Get("Authorization"))
	switch r.URL.Path {
	case "/api/v1/account/auth":
		f.deviceLogins++
		_, _ = w.Write([]byte(`{"code":0,"data":{"token":"` + testDeviceToken + `"}}`))
	case "/api/v1/auths/signin":
		if f.rejectSignIn {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"Not authenticated"}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"owui-session"}`))
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"content":"ok"}}]}`))
	}
}

// openWebUISawDeviceToken reports the first OpenWebUI path that received the
// device token. The device login itself is the only place it may appear.
func (f *authRecordingOpenWebUI) openWebUISawDeviceToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for path, headers := range f.auth {
		if path == "/api/v1/account/auth" {
			continue
		}
		for _, header := range headers {
			if strings.Contains(header, testDeviceToken) {
				return path
			}
		}
	}
	return ""
}

func (f *authRecordingOpenWebUI) seen(path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auth[path]...)
}

func newDeviceTokenBridge(t *testing.T, fake *authRecordingOpenWebUI, cfg Config) (*Bridge, *url.URL) {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	cfg.DeviceIP = base.Host
	cfg.OllamaPort = base.Port()
	bridge := newRouteTestBridge(t, cfg)
	bridge.auth.Set(testDeviceToken)
	return bridge, base
}

func TestOpenWebUISignInSendsNoDeviceToken(t *testing.T) {
	fake := newAuthRecordingOpenWebUI(false)
	bridge, base := newDeviceTokenBridge(t, fake, Config{
		OpenWebUIEmail:    "owui-test@example.invalid",
		OpenWebUIPassword: "placeholder-password",
	})
	if _, err := bridge.openWebUIToken(context.Background(), bridge.openWebUIBase(base)); err != nil {
		t.Fatalf("openWebUIToken: %v", err)
	}
	signIns := fake.seen("/api/v1/auths/signin")
	if len(signIns) != 1 || signIns[0] != "" {
		t.Fatalf("sign-in Authorization headers = %q, want one request without Authorization", signIns)
	}
	if path := fake.openWebUISawDeviceToken(); path != "" {
		t.Fatalf("OpenWebUI path %s received the device token", path)
	}
}

func TestOpenWebUIBootstrapSignInSendsNoDeviceToken(t *testing.T) {
	originalDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = originalDir })
	fake := newAuthRecordingOpenWebUI(false)
	bridge, base := newDeviceTokenBridge(t, fake, Config{
		OpenWebUIBootstrapEmail:    "bootstrap@example.invalid",
		OpenWebUIBootstrapPassword: testBootstrapPassword,
	})
	if _, err := bridge.openWebUIToken(context.Background(), bridge.openWebUIBase(base)); err != nil {
		t.Fatalf("openWebUIToken: %v", err)
	}
	if len(fake.seen("/api/v1/auths/signin")) == 0 {
		t.Fatal("the bootstrap path never signed in")
	}
	if path := fake.openWebUISawDeviceToken(); path != "" {
		t.Fatalf("OpenWebUI path %s received the device token", path)
	}
}

// A refused OpenWebUI sign-in says nothing about the device token, so it
// must not log in to the device again, and it must stay a definite
// rejection so the next candidate password is still tried.
func TestOpenWebUISignIn401DoesNotReloginDevice(t *testing.T) {
	fake := newAuthRecordingOpenWebUI(true)
	bridge, base := newDeviceTokenBridge(t, fake, Config{TiinyPassword: "placeholder-device-pass"})
	_, err := bridge.openWebUISignInOnce(context.Background(), bridge.openWebUIBase(base), "owui-test@example.invalid", "placeholder-password")
	var statusErr *upstreamStatusError
	if !errors.As(err, &statusErr) || statusErr.status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want an upstreamStatusError with status 401", err)
	}
	if fake.deviceLogins != 0 {
		t.Fatalf("device logins = %d, want 0", fake.deviceLogins)
	}
	if path := fake.openWebUISawDeviceToken(); path != "" {
		t.Fatalf("OpenWebUI path %s received the device token", path)
	}
}
