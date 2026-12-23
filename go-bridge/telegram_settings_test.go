package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTelegramSettingsBridge(t *testing.T) *Bridge {
	t.Helper()
	shipped, err := os.ReadFile("tiiny-bridge.openwrt")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	previousInit, previousSecrets := initScriptPath, secretsEnvPath
	initScriptPath, secretsEnvPath = filepath.Join(dir, "tiiny-bridge"), filepath.Join(dir, "etc", "secrets.env")
	t.Cleanup(func() { initScriptPath, secretsEnvPath = previousInit, previousSecrets })
	if err := os.WriteFile(initScriptPath, shipped, 0755); err != nil {
		t.Fatal(err)
	}
	return newRouteTestBridge(t, Config{BridgeToken: "admin-token", TGAllowedUsers: "7,8"})
}

func savedInitLine(t *testing.T, key string) string {
	t.Helper()
	raw, err := os.ReadFile(initScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, key+"=") {
			return line
		}
	}
	return ""
}

func TestTelegramSettingsSaveTheAdminList(t *testing.T) {
	bridge := newTelegramSettingsBridge(t)
	const lan = "192.168.1.120:40000"

	rec := authTestRequest(bridge, http.MethodPost, "/router/telegram", `{"allowed_users":"7,8","admin_users":" 7 , 9 "}`, "admin-token", lan)
	var reply struct {
		Persisted            bool     `json:"persisted"`
		AdminUsersNotAllowed []string `json:"admin_users_not_allowed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK || !reply.Persisted {
		t.Fatalf("save = %d %s", rec.Code, rec.Body.String())
	}
	if got := savedInitLine(t, "TELEGRAM_ADMIN_USERS"); got != `TELEGRAM_ADMIN_USERS="7,9"` {
		t.Fatalf("saved admin list line = %q", got)
	}
	if len(reply.AdminUsersNotAllowed) != 1 || reply.AdminUsersNotAllowed[0] != "9" {
		t.Fatalf("admins missing from the allow-list were not reported: %v", reply.AdminUsersNotAllowed)
	}

	// A client that does not know the field must not wipe the saved list.
	rec = authTestRequest(bridge, http.MethodPost, "/router/telegram", `{"allowed_users":"7,8","model":"m"}`, "admin-token", lan)
	if rec.Code != http.StatusOK || savedInitLine(t, "TELEGRAM_ADMIN_USERS") != `TELEGRAM_ADMIN_USERS="7,9"` {
		t.Fatalf("a request without admin_users changed the saved list: %d %q", rec.Code, savedInitLine(t, "TELEGRAM_ADMIN_USERS"))
	}

	// An empty value clears the list on purpose.
	rec = authTestRequest(bridge, http.MethodPost, "/router/telegram", `{"allowed_users":"7,8","admin_users":""}`, "admin-token", lan)
	if rec.Code != http.StatusOK || savedInitLine(t, "TELEGRAM_ADMIN_USERS") != `TELEGRAM_ADMIN_USERS=""` {
		t.Fatalf("clearing the admin list failed: %d %q", rec.Code, savedInitLine(t, "TELEGRAM_ADMIN_USERS"))
	}
}

// An empty allow-list blocks every user, so a client that only switches the
// mode must not clear it.
func TestTelegramSettingsKeepTheFieldsNotSent(t *testing.T) {
	bridge := newTelegramSettingsBridge(t)
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := authTestRequest(bridge, http.MethodPost, "/router/telegram", body, "admin-token", lanTestRemoteAddr)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
			t.Fatalf("POST %s = %d %s", body, rec.Code, rec.Body.String())
		}
		return rec
	}
	assertSaved := func(users, model string) {
		t.Helper()
		if got := savedInitLine(t, "TELEGRAM_ALLOWED_USERS"); got != `TELEGRAM_ALLOWED_USERS="`+users+`"` {
			t.Errorf("saved allow-list line = %q, want %q", got, users)
		}
		if got := savedInitLine(t, "TELEGRAM_MODEL"); got != `TELEGRAM_MODEL="`+model+`"` {
			t.Errorf("saved model line = %q, want %q", got, model)
		}
	}
	post(`{"allowed_users":"7,8","model":"model-a"}`)
	assertSaved("7,8", "model-a")
	post(`{"mode":"polling"}`)
	assertSaved("7,8", "model-a")
	// The admins are checked against the list that stays in force.
	if rec := post(`{"admin_users":"7,9"}`); !strings.Contains(rec.Body.String(), `"admin_users_not_allowed":["9"]`) {
		t.Errorf("admins missing from the allow-list = %s, want only 9", rec.Body.String())
	}
	assertSaved("7,8", "model-a")
	post(`{"allowed_users":"","model":""}`)
	assertSaved("", "")
}

func TestTelegramSettingsRejectAMalformedAdminList(t *testing.T) {
	for _, value := range []string{"7,abc", "7;8", "-5", "7,,8", "7 8", "12345678901234567890123"} {
		bridge := newTelegramSettingsBridge(t)
		body, _ := json.Marshal(map[string]string{"allowed_users": "7,8", "admin_users": value})
		rec := authTestRequest(bridge, http.MethodPost, "/router/telegram", string(body), "admin-token", "192.168.1.121:40000")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_admin_users") {
			t.Errorf("admin_users %q = %d %s, want 400 invalid_admin_users", value, rec.Code, rec.Body.String())
		}
		// The shipped lines (empty value plus a comment) must be untouched.
		if got := savedInitLine(t, "TELEGRAM_ADMIN_USERS"); !strings.HasPrefix(got, `TELEGRAM_ADMIN_USERS="" `) {
			t.Errorf("admin_users %q was saved as %q", value, got)
		}
		if got := savedInitLine(t, "TELEGRAM_ALLOWED_USERS"); !strings.HasPrefix(got, `TELEGRAM_ALLOWED_USERS="" `) {
			t.Errorf("a rejected request still changed other settings: %q", got)
		}
	}
}

func TestWebUIHasTheTelegramAdminField(t *testing.T) {
	page := servedWebUI(t)
	for _, marker := range []string{
		`<label for="tgAdmins">`, `id="tgAdmins"`, `aria-describedby="tgAdminsHint"`, `id="tgAdminsHint"`,
		`document.getElementById('tgAdmins').value = res.data.admin_users || ''`,
		`admin_users: document.getElementById('tgAdmins').value`,
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
}
