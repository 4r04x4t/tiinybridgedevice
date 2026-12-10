package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const owuiAccountPath = "/router/openwebui-account"

// owuiAccountTestPass is a placeholder password the secret scan ignores.
var owuiAccountTestPass = strings.Join([]string{"fake", "pw"}, "-")

func owuiAccountCall(bridge *Bridge, method, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := lanTestRequest(method, owuiAccountPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	bridge.ServeHTTP(rec, req)
	return rec
}

func owuiAccountBody(email, password string) string {
	raw, _ := json.Marshal(map[string]string{"email": email, "password": password})
	return string(raw)
}

func decodeOwuiAccount(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("reply is not JSON: %v: %s", err, rec.Body.String())
	}
	return out
}

func readSecretsEnv(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(secretsEnvPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}

func withCleanSecretsEnv(t *testing.T) {
	t.Helper()
	_ = os.Remove(secretsEnvPath)
	t.Cleanup(func() { _ = os.Remove(secretsEnvPath) })
}

func signInCount(fake *fakeHFDevice) int {
	return len(fake.seen("/api/v1/auths/signin"))
}

func TestOpenWebUIAccountGetNeverReturnsThePassword(t *testing.T) {
	bridge := newFakeHFBridge(t, &fakeHFDevice{}, "", Config{})
	rec := owuiAccountCall(bridge, http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), fakeHFSignInSecret) {
		t.Fatalf("GET returned the password: %s", rec.Body.String())
	}
	out := decodeOwuiAccount(t, rec)
	if out["email"] != "owui-test@example.invalid" || out["password_set"] != true {
		t.Fatalf("unexpected status: %v", out)
	}
	for _, key := range []string{"signed_in", "openwebui_locked", "last_error"} {
		if _, ok := out[key]; !ok {
			t.Fatalf("status lacks %q: %v", key, out)
		}
	}
}

func TestOpenWebUIAccountPostSavesAppliesAndSignsIn(t *testing.T) {
	withCleanSecretsEnv(t)
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	bridge.owuiMu.Lock()
	bridge.owuiSessionToken = "stale-session"
	bridge.owuiMu.Unlock()

	rec := owuiAccountCall(bridge, http.MethodPost, owuiAccountBody("owner@example.invalid", owuiAccountTestPass))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeOwuiAccount(t, rec)
	if out["signed_in"] != true || out["email"] != "owner@example.invalid" {
		t.Fatalf("unexpected reply: %v", out)
	}
	if strings.Contains(rec.Body.String(), owuiAccountTestPass) {
		t.Fatalf("reply echoes the password: %s", rec.Body.String())
	}
	secrets := readSecretsEnv(t)
	if !strings.Contains(secrets, `OPENWEBUI_EMAIL="owner@example.invalid"`) || !strings.Contains(secrets, `OPENWEBUI_PASSWORD="`+owuiAccountTestPass+`"`) {
		t.Fatalf("secrets.env lacks the account: %q", secrets)
	}
	signIns := fake.seen("/api/v1/auths/signin")
	if len(signIns) != 1 || !strings.Contains(signIns[0].body, "owner@example.invalid") {
		t.Fatalf("want one fresh sign-in with the new account, got %+v", signIns)
	}
}

func TestOpenWebUIAccountAuditNeverHoldsTheValues(t *testing.T) {
	withCleanSecretsEnv(t)
	bridge := newFakeHFBridge(t, &fakeHFDevice{}, "", Config{})
	owuiAccountCall(bridge, http.MethodPost, owuiAccountBody("audit-me@example.invalid", owuiAccountTestPass))
	raw, _ := json.Marshal(auditSnapshot())
	if strings.Contains(string(raw), "audit-me@example.invalid") || strings.Contains(string(raw), owuiAccountTestPass) {
		t.Fatalf("audit log holds the account: %s", raw)
	}
	if !strings.Contains(string(raw), `"actor":"admin"`) && !strings.Contains(string(raw), `"actor":"open"`) {
		t.Fatalf("the change was not recorded as an admin request: %s", raw)
	}
	if !strings.Contains(string(raw), "openwebui_account") {
		t.Fatalf("the change was not audited: %s", raw)
	}
}

func TestOpenWebUIAccountPostReportsAFailedSignInButKeepsTheAccount(t *testing.T) {
	withCleanSecretsEnv(t)
	bridge := newFakeHFBridge(t, &fakeHFDevice{signInStatus: http.StatusUnauthorized}, "", Config{})
	rec := owuiAccountCall(bridge, http.MethodPost, owuiAccountBody("owner@example.invalid", owuiAccountTestPass))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorMentions(t, rec, `"code":"openwebui_auth_failed"`, `"type":"server_error"`, "saved")
	if !strings.Contains(readSecretsEnv(t), "owner@example.invalid") {
		t.Fatal("a failed sign-in must not undo the save")
	}
	status := decodeOwuiAccount(t, owuiAccountCall(bridge, http.MethodGet, ""))
	if status["signed_in"] != false || status["last_error"] == "" {
		t.Fatalf("status does not show the failure: %v", status)
	}
}

func TestOpenWebUIAccountPostReportsAnUnreachableBackend(t *testing.T) {
	withCleanSecretsEnv(t)
	bridge := newFakeHFBridge(t, &fakeHFDevice{signInStatus: http.StatusServiceUnavailable}, "", Config{})
	rec := owuiAccountCall(bridge, http.MethodPost, owuiAccountBody("owner@example.invalid", owuiAccountTestPass))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorMentions(t, rec, `"code":"openwebui_unavailable"`)
}

func TestOpenWebUIAccountPostRejectsUnsafeValues(t *testing.T) {
	withCleanSecretsEnv(t)
	bridge := newFakeHFBridge(t, &fakeHFDevice{}, "", Config{})
	long := strings.Repeat("a", 300)
	cases := map[string]string{
		"empty email":          owuiAccountBody("", owuiAccountTestPass),
		"empty password":       owuiAccountBody("owner@example.invalid", ""),
		"quote in email":       owuiAccountBody(`a"b@example.invalid`, owuiAccountTestPass),
		"space in email":       owuiAccountBody("a b@example.invalid", owuiAccountTestPass),
		"long email":           owuiAccountBody(long+"@example.invalid", owuiAccountTestPass),
		"newline in password":  owuiAccountBody("owner@example.invalid", "fake\npw"),
		"dollar in password":   owuiAccountBody("owner@example.invalid", "fake$pw"),
		"backslash in passwd":  owuiAccountBody("owner@example.invalid", `fake\pw`),
		"long password":        owuiAccountBody("owner@example.invalid", long),
		"edge space in passwd": owuiAccountBody("owner@example.invalid", " fake-pw"),
		"not json":             "{",
	}
	for name, body := range cases {
		rec := owuiAccountCall(bridge, http.MethodPost, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
		assertErrorMentions(t, rec, `"type":"invalid_request_error"`)
	}
	if readSecretsEnv(t) != "" {
		t.Fatalf("a refused account was saved: %q", readSecretsEnv(t))
	}
}

func TestOpenWebUIAccountClearRemovesBothKeys(t *testing.T) {
	withCleanSecretsEnv(t)
	if err := persistSecretsEnvFile(map[string]string{"OPENWEBUI_EMAIL": "x@example.invalid", "OPENWEBUI_PASSWORD": "fake-pw", "TELEGRAM_BOT_TOKEN": "test-bot-token"}); err != nil {
		t.Fatal(err)
	}
	bridge := newFakeHFBridge(t, &fakeHFDevice{}, "", Config{})
	rec := owuiAccountCall(bridge, http.MethodPost, `{"clear":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	secrets := readSecretsEnv(t)
	if strings.Contains(secrets, "OPENWEBUI_") || !strings.Contains(secrets, "TELEGRAM_BOT_TOKEN") {
		t.Fatalf("clear must remove only the OpenWebUI keys: %q", secrets)
	}
	out := decodeOwuiAccount(t, owuiAccountCall(bridge, http.MethodGet, ""))
	if out["email"] != "" || out["password_set"] != false {
		t.Fatalf("account still applied after clear: %v", out)
	}
}

func TestOpenWebUIAccountWinsOverTheRotatedCredential(t *testing.T) {
	withCleanSecretsEnv(t)
	if err := writeOpenWebUICred(openWebUICred{Email: "rotated@example.invalid", Password: "fake-rotated"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(openWebUICredFilePath()) })
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{OpenWebUIEmail: "", OpenWebUIBootstrapEmail: "boot@example.invalid", OpenWebUIBootstrapPassword: "fake-boot"})
	owuiAccountCall(bridge, http.MethodPost, owuiAccountBody("owner@example.invalid", owuiAccountTestPass))
	signIns := fake.seen("/api/v1/auths/signin")
	if len(signIns) == 0 || !strings.Contains(signIns[len(signIns)-1].body, "owner@example.invalid") {
		t.Fatalf("sign-in did not use the account set in the WebUI: %+v", signIns)
	}
}

func TestOpenWebUIAccountTestSignsInAgain(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	first := owuiAccountCall(bridge, http.MethodPost, `{"test":true}`)
	second := owuiAccountCall(bridge, http.MethodPost, `{"test":true}`)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("status %d / %d: %s", first.Code, second.Code, second.Body.String())
	}
	if signInCount(fake) != 2 {
		t.Fatalf("each test must sign in fresh, got %d sign-ins", signInCount(fake))
	}
}

func TestOpenWebUIAccountOtherMethodsAreRefused(t *testing.T) {
	bridge := newFakeHFBridge(t, &fakeHFDevice{}, "", Config{})
	rec := owuiAccountCall(bridge, http.MethodDelete, "")
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("status %d allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestWebUIHasTheOpenWebUIAccountPanel(t *testing.T) {
	page := string(webUIHTML)
	for _, want := range []string{`id="owuiEmail"`, `id="owuiPass"`, `data-action="saveOwuiAccount"`, `data-action="testOwuiAccount"`, "'/router/openwebui-account'"} {
		if !strings.Contains(page, want) {
			t.Fatalf("WebUI lacks %s", want)
		}
	}
	if strings.Contains(page, `id="owuiPass" type="password" value=`) {
		t.Fatal("the password field must never be prefilled")
	}
}
