package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shellSpecialValues are passwords and tokens as people type them. Every one
// holds something a shell or systemd would change in an unescaped value.
var shellSpecialValues = []string{
	"Summer$2026", "pa$$word", `blue\house7`, `ends\`, `\\two`, `say"cheese"9`, `"quoted"`,
	"tick`id`7", "$(id)", "'tis4season", "'both'", `mix\"$x'`, "#hash;semi", "inner blank", "árvíz-7", "plain-1!",
}

// sourcedValue reads key from a settings file as the init script does.
func sourcedValue(t *testing.T, path, key string) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", fmt.Sprintf(`. "$1" && printf %%s "$%s"`, key), "sh", path).CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing %s: %v: %s", path, err, out)
	}
	return string(out)
}

// A value reported as saved must be the same one after the restart, in the
// secrets file and in the init script, also after a later save.
func TestSavedSettingsKeepShellCharacters(t *testing.T) {
	for _, value := range shellSpecialValues {
		t.Run(value, func(t *testing.T) {
			useShippedInitScript(t)
			ok, err := persistInitEnvVars(map[string]string{"TIINY_PASSWORD": value, "TIINY_DEFAULT_MODEL": value})
			if !ok || err != nil {
				t.Fatalf("persist = %v, %v", ok, err)
			}
			if ok, err = persistInitEnvVars(map[string]string{"TIINY_API_KEY": "k", "TIINY_WEB_TOOLS": "false"}); !ok || err != nil {
				t.Fatalf("second save = %v, %v", ok, err)
			}
			if got := sourcedValue(t, secretsEnvPath, "TIINY_PASSWORD"); got != value {
				t.Errorf("secrets file: %q, want %q", got, value)
			}
			if got := sourcedValue(t, initScriptPath, "TIINY_DEFAULT_MODEL"); got != value {
				t.Errorf("init script: %q, want %q", got, value)
			}
		})
	}
}

// The WebUI login box "Log in again by itself" is ticked by default.
func TestRememberedPasswordIsTheOneThatLoggedIn(t *testing.T) {
	const typed = `Placeholder$1-pa$$w"rd\`
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var login struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&login)
		if r.URL.Path == "/api/v1/account/auth" && login.Password != typed {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "wrong password"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": "placeholder-device-token"})
	}))
	t.Cleanup(device.Close)
	bridge := newTelegramSettingsBridge(t)
	if err := bridge.applyDiscoveredDevice(strings.TrimPrefix(device.URL, "http://"), "usb"); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"password": typed, "persist": true})
	rec := authTestRequest(bridge, http.MethodPost, "/manage/auth/login", string(body), "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	if got := sourcedValue(t, secretsEnvPath, "TIINY_PASSWORD"); got != typed {
		t.Fatalf("remembered password = %q, want %q", got, typed)
	}
}

// What cannot be stored as typed is refused with a reason, and nothing of
// that save is written.
func TestSettingsThatCannotBeStoredAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ key, value string }{
		"line break in a secret":  {"BRIDGE_CLIENT_TOKENS", "a=one\nb=two"},
		"line break in a setting": {"TIINY_DEFAULT_MODEL", "model\nreboot"},
		"password ends in blank":  {"TIINY_PASSWORD", "ends in a blank "},
	} {
		t.Run(name, func(t *testing.T) {
			useShippedInitScript(t)
			before, _ := os.ReadFile(initScriptPath)
			ok, err := persistInitEnvVars(map[string]string{tc.key: tc.value, "TIINY_API_KEY": "k"})
			if ok || err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("persist = %v, %v; want an error that names %s", ok, err, tc.key)
			}
			if after, _ := os.ReadFile(initScriptPath); string(after) != string(before) {
				t.Error("the init script was changed")
			}
			if _, err := os.Stat(secretsEnvPath); !os.IsNotExist(err) {
				t.Error("the secrets file was written")
			}
		})
	}
}

// The bridge itself reads the Anthropic key from the secrets file, whether
// the bridge, an older bridge or the owner wrote the line.
func TestCloudKeyIsReadAsTheShellReadsIt(t *testing.T) {
	const key = "ANTHROPIC_UPSTREAM_API_KEY"
	t.Setenv(key, "")
	useShippedInitScript(t)
	read := func(line, want string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(secretsEnvPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secretsEnvPath, []byte("# keys\n"+line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadUpstreamCloudKey(key); got != want {
			t.Errorf("%s read as %q, want %q", line, got, want)
		}
	}
	read(key+`=plain-key`, "plain-key")
	read(key+`="quoted-key"`, "quoted-key")
	read(key+`='single-key'`, "single-key")
	read("export "+key+`="exported-key"`, "exported-key")
	for _, value := range shellSpecialValues {
		_ = os.Remove(secretsEnvPath)
		if err := persistSecretsEnvFile(map[string]string{key: value}); err != nil {
			t.Fatal(err)
		}
		if got := loadUpstreamCloudKey(key); got != value {
			t.Errorf("saved key %q read as %q", value, got)
		}
	}
}
