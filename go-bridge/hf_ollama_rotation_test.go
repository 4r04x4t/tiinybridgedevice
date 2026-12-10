package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"
)

// scriptedOpenWebUI is a fake OpenWebUI account whose password-update
// endpoint can be told to misbehave in the ways a real device does.
type scriptedOpenWebUI struct {
	mu         sync.Mutex
	password   string
	updateMode string // "apply", "reject", "apply-then-500", "drop"
	updates    int
	attempts   int
	tokenSeq   int
	validToken string
}

func (f *scriptedOpenWebUI) signIn(w http.ResponseWriter, body map[string]string) {
	if body["password"] != f.password {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.tokenSeq++
	f.validToken = "session-" + string(rune('a'+f.tokenSeq))
	_, _ = w.Write([]byte(`{"token":"` + f.validToken + `"}`))
}

func (f *scriptedOpenWebUI) updatePassword(w http.ResponseWriter, body map[string]string) {
	f.attempts++
	switch f.updateMode {
	case "reject":
		w.WriteHeader(http.StatusBadRequest)
	case "drop":
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	case "apply-then-500":
		f.password = body["new_password"]
		f.updates++
		w.WriteHeader(http.StatusInternalServerError)
	default:
		f.password = body["new_password"]
		f.updates++
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *scriptedOpenWebUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]string
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/v1/auths/signin":
		f.signIn(w, body)
	case "/api/v1/auths/update/password":
		f.updatePassword(w, body)
	default:
		_, _ = w.Write([]byte(`{}`))
	}
}

func (f *scriptedOpenWebUI) snapshot() (password string, updates, attempts int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.password, f.updates, f.attempts
}

func (f *scriptedOpenWebUI) setMode(mode string) {
	f.mu.Lock()
	f.updateMode = mode
	f.mu.Unlock()
}

const testBootstrapPassword = "bootstrap-placeholder" // preflight-allow: test placeholder, not a credential

func newRotationFixture(t *testing.T, mode string) (*Bridge, *scriptedOpenWebUI, *url.URL) {
	t.Helper()
	originalDir := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = originalDir })

	fake := &scriptedOpenWebUI{password: testBootstrapPassword, updateMode: mode}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:                   base.Host,
		OpenWebUIBootstrapEmail:    "bootstrap@example.invalid",
		OpenWebUIBootstrapPassword: testBootstrapPassword,
	})
	return bridge, fake, base
}

func readSavedOpenWebUICred(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(openWebUICredFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

// A lost update request (the client hung up, the connection dropped) must not
// leave the bridge holding only a password that OpenWebUI never accepted.
func TestOpenWebUIRotationLostUpdateFallsBackToBootstrapLogin(t *testing.T) {
	bridge, fake, base := newRotationFixture(t, "drop")

	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("sign-in after a lost password update failed: %v", err)
	}
	current, updates, _ := fake.snapshot()
	if updates != 0 || current != testBootstrapPassword {
		t.Fatalf("fake changed its password unexpectedly: updates=%d", updates)
	}
	saved := readSavedOpenWebUICred(t)
	if saved["password"] != current || saved["pending_password"] != "" {
		t.Fatal("credential file does not hold exactly the password that was proven by sign-in")
	}
}

// The rotation must finish even when the HTTP client that triggered it is gone.
func TestOpenWebUIRotationIgnoresCallerCancellation(t *testing.T) {
	bridge, fake, base := newRotationFixture(t, "apply")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, _, err := bridge.rotateOpenWebUIBootstrap(ctx, base); err != nil {
		t.Fatalf("rotation under a cancelled caller context failed: %v", err)
	}
	current, updates, _ := fake.snapshot()
	if updates != 1 {
		t.Fatalf("password updates = %d, want 1", updates)
	}
	saved := readSavedOpenWebUICred(t)
	if saved["pending_password"] != current || saved["password"] != testBootstrapPassword {
		t.Fatal("credential file must keep the previous and the pending password until a sign-in proves one")
	}
	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("sign-in after rotation failed: %v", err)
	}
	saved = readSavedOpenWebUICred(t)
	if saved["password"] != current || saved["pending_password"] != "" {
		t.Fatal("proven password was not promoted in the credential file")
	}
}

// A 5xx answer says nothing about whether the password changed.
func TestOpenWebUIRotationServerErrorKeepsBothPasswords(t *testing.T) {
	bridge, fake, base := newRotationFixture(t, "apply-then-500")

	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("sign-in after an applied-but-500 password update failed: %v", err)
	}
	current, updates, _ := fake.snapshot()
	if updates != 1 || current == testBootstrapPassword {
		t.Fatalf("fake did not apply the update: updates=%d", updates)
	}
	saved := readSavedOpenWebUICred(t)
	if saved["password"] != current || saved["pending_password"] != "" {
		t.Fatal("credential file does not hold the password OpenWebUI now expects")
	}
	info, err := os.Stat(openWebUICredFilePath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("credential file mode = %v, err = %v; want 0600", info.Mode().Perm(), err)
	}
}

// A real rejection leaves the bridge on the bootstrap login, and the rotation
// is tried again later instead of being recorded as done.
func TestOpenWebUIRotationRejectedIsRetriedLater(t *testing.T) {
	bridge, fake, base := newRotationFixture(t, "reject")

	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("bridge did not fall back to the bootstrap login: %v", err)
	}
	if _, err := bridge.openWebUIToken(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if _, _, attempts := fake.snapshot(); attempts != 1 {
		t.Fatalf("rotation attempts before the retry time = %d, want 1", attempts)
	}

	fake.setMode("apply")
	bridge.owuiMu.Lock()
	bridge.owuiRotateAfter = time.Now().Add(-time.Second)
	bridge.owuiMu.Unlock()
	token, err = bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("sign-in after the retried rotation failed: %v", err)
	}
	current, updates, attempts := fake.snapshot()
	if updates != 1 || attempts != 2 || current == testBootstrapPassword {
		t.Fatalf("rotation was not retried: updates=%d attempts=%d", updates, attempts)
	}
	saved := readSavedOpenWebUICred(t)
	if saved["password"] != current || saved["pending_password"] != "" {
		t.Fatal("credential file does not hold the rotated password")
	}
}

// A credential file whose passwords are both stale must not lock the bridge
// out while the bootstrap login still works.
func TestOpenWebUISignInTriesEveryKnownPassword(t *testing.T) {
	bridge, fake, base := newRotationFixture(t, "reject")
	stale := `{"email":"bootstrap@example.invalid","password":"stale-one","pending_password":"stale-two"}`
	if err := writeFileAtomic(openWebUICredFilePath(), []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}

	token, err := bridge.openWebUIToken(context.Background(), base)
	if err != nil || token == "" {
		t.Fatalf("bootstrap login was not tried after both stored passwords failed: %v", err)
	}
	current, _, _ := fake.snapshot()
	saved := readSavedOpenWebUICred(t)
	if saved["password"] != current || saved["pending_password"] != "" {
		t.Fatal("credential file was not settled on the proven password")
	}
}
