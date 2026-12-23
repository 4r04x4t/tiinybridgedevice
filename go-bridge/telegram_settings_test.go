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

// /set stores what the service reads at its next start. The init script passes
// the numbers as flags, and a flag that is no number ends the service at once;
// a switch is on only as "true", so "on" stored as typed would turn it off.
func TestTelegramSetStoresOnlyValuesTheServiceCanRead(t *testing.T) {
	const refused = "Usage: /set"
	cases := []struct{ text, line, reply string }{
		{"/set max_output_tokens 2048", `TIINY_MAX_OUTPUT_TOKENS="2048"`, "max_output_tokens=2048"},
		{"/set max_output_tokens 4k", `TIINY_MAX_OUTPUT_TOKENS="4096"`, refused},
		{"/set max_output_tokens 4 000", `TIINY_MAX_OUTPUT_TOKENS="4096"`, refused},
		{"/set max_context_chars unlimited", `TIINY_MAX_CONTEXT_CHARS="48000"`, refused},
		{"/set max_context_chars -1", `TIINY_MAX_CONTEXT_CHARS="48000"`, refused},
		{"/set max_context_chars 99999999999999999999", `TIINY_MAX_CONTEXT_CHARS="48000"`, refused},
		{"/set idle_unload_minutes 0", `TIINY_IDLE_UNLOAD_MINUTES="0"`, "idle_unload_minutes=0"},
		{"/set idle_unload_minutes never", `TIINY_IDLE_UNLOAD_MINUTES="15"`, refused},
		{"/set web_tools on", `TIINY_WEB_TOOLS="true"`, "web_tools=true"},
		{"/set web_tools OFF", `TIINY_WEB_TOOLS="false"`, "web_tools=false"},
		{"/set web_tools maybe", `TIINY_WEB_TOOLS="true"`, refused},
		{"/set offline_mode 1", `BRIDGE_OFFLINE="true"`, "offline_mode=true"},
		{"/set default_model org/model-a", `TIINY_DEFAULT_MODEL="org/model-a"`, "default_model=org/model-a"},
	}
	for _, tc := range cases {
		t.Run(strings.TrimPrefix(tc.text, "/set "), func(t *testing.T) {
			useShippedInitScript(t)
			bridge, capture, _ := newTelegramAdminBridge(t, "7")

			sendTelegramText(bridge, capture, 7, 7, tc.text)

			name, _, _ := strings.Cut(tc.line, "=")
			if saved := savedInitLine(t, name); !strings.HasPrefix(saved, tc.line) {
				t.Errorf("saved line = %q, want %q", saved, tc.line)
			}
			if reply := capture.texts(); !strings.Contains(reply, tc.reply) {
				t.Errorf("reply = %q, want %q", reply, tc.reply)
			}
		})
	}
}

// The usage hint is the only place that lists the settings of the bot.
func TestTelegramSetUsageNamesEverySetting(t *testing.T) {
	for name := range tgSettings {
		if !strings.Contains(tgCommandUsage["/set"], name) {
			t.Errorf("the usage of /set does not name %s", name)
		}
	}
}
