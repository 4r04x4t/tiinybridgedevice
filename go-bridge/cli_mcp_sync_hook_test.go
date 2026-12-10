//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mcpSyncOtherSettings = `{
  "model": "opus",
  "hooks": {
    "SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "echo other"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "echo stop"}]}]
  }
}`

func TestMCPSyncHookInstallMergesAndUninstalls(t *testing.T) {
	_, home := useMCPSyncTestEnv(t)
	saved := mcpSyncExecutable
	mcpSyncExecutable = func() (string, error) { return "/opt/tiiny/tiiny-bridge", nil }
	t.Cleanup(func() { mcpSyncExecutable = saved })
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(mcpSyncOtherSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if code, _, errOut := captureCLIOutput(t, func() int { return runMCPSync("", "", []string{"--install-hook"}) }); code != 0 {
			t.Fatalf("install: code=%d err=%q", code, errOut)
		}
	}
	raw, _ := os.ReadFile(path)
	got := string(raw)
	if strings.Count(got, mcpSyncHookMarker) != 1 || !strings.Contains(got, `\"/opt/tiiny/tiiny-bridge\" --cli mcp-sync --quiet`) {
		t.Fatalf("hook not installed once: %s", got)
	}
	for _, keep := range []string{"echo other", "echo stop", `"model": "opus"`, `"timeout": 10`, "|| true"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("settings lost %q: %s", keep, got)
		}
	}
	if code, _, _ := captureCLIOutput(t, func() int { return runMCPSync("", "", []string{"--uninstall-hook"}) }); code != 0 {
		t.Fatal("uninstall failed")
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), mcpSyncHookMarker) || !strings.Contains(string(raw), "echo other") || !strings.Contains(string(raw), "echo stop") {
		t.Fatalf("uninstall result: %s", raw)
	}
}

func TestMCPSyncHookRefusesBrokenSettings(t *testing.T) {
	_, home := useMCPSyncTestEnv(t)
	path := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := captureCLIOutput(t, func() int { return runMCPSync("", "", []string{"--install-hook"}) }); code != 1 {
		t.Fatalf("code %d, want 1", code)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "{not json" {
		t.Fatalf("broken settings rewritten: %q", raw)
	}
}
