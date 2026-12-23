package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalEnvSettingsAndLoginPersistToLocalEnv(t *testing.T) {
	dir := t.TempDir()
	prevLocal := localEnvPath
	prevInit, prevSecrets := initScriptPath, secretsEnvPath
	localEnvPath = filepath.Join(dir, "local.env")
	initScriptPath = filepath.Join(dir, "init.d", "tiiny-bridge")
	secretsEnvPath = filepath.Join(dir, "etc", "secrets.env")
	t.Cleanup(func() { localEnvPath, initScriptPath, secretsEnvPath = prevLocal, prevInit, prevSecrets })

	existing := "# my comment\nBRIDGE_LISTEN=127.0.0.1:11435\nTIINY_MAX_OUTPUT_TOKENS=512\n#TIINY_API_KEY=\n"
	if err := os.WriteFile(localEnvPath, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}

	// A WebUI "save settings" call: one normal key and one secret key.
	persisted, err := persistInitEnvVars(map[string]string{
		"TIINY_MAX_OUTPUT_TOKENS": "256", "TIINY_PASSWORD": "pw-123",
	})
	if err != nil || !persisted {
		t.Fatalf("persistInitEnvVars = %v, %v", persisted, err)
	}
	// A WebUI login "remember" call and a Telegram /login save the token.
	if err := persistSecretsEnvFile(map[string]string{"TIINY_API_KEY": "tok-abc"}); err != nil {
		t.Fatalf("persistSecretsEnvFile = %v", err)
	}

	raw, err := os.ReadFile(localEnvPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{
		"# my comment\n", "BRIDGE_LISTEN=127.0.0.1:11435\n", "TIINY_MAX_OUTPUT_TOKENS=256\n",
		"TIINY_PASSWORD=pw-123\n", "TIINY_API_KEY=tok-abc\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("local.env lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "512") {
		t.Errorf("old setting survived:\n%s", got)
	}
	if info, err := os.Stat(localEnvPath); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("local.env mode is not 0600: %v, %v", info, err)
	}
	if _, err := os.Stat(initScriptPath); !os.IsNotExist(err) {
		t.Errorf("router init script was touched in local mode")
	}
	if _, err := os.Stat(secretsEnvPath); !os.IsNotExist(err) {
		t.Errorf("router secrets file was touched in local mode")
	}

	if err := removeSecretsEnvKeys("TIINY_PASSWORD"); err != nil {
		t.Fatalf("removeSecretsEnvKeys = %v", err)
	}
	raw, _ = os.ReadFile(localEnvPath)
	if strings.Contains(string(raw), "TIINY_PASSWORD") || !strings.Contains(string(raw), "TIINY_API_KEY=tok-abc\n") {
		t.Errorf("removeSecretsEnvKeys changed the wrong keys:\n%s", raw)
	}
}

func TestDetectLocalEnvPathHonoursOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.env")
	t.Setenv("TIINY_LOCAL_ENV", path)
	if got := detectLocalEnvPath(); got != path {
		t.Fatalf("detectLocalEnvPath = %q, want %q", got, path)
	}
}
