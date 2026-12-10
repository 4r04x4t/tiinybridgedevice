//go:build !mips && !mipsle

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalGitLogToolReadsTheLog(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	// Keep the user's and the system's git configuration out of the test.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("HOME", root)
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "note.txt"},
		{"-c", "user.name=Test User", "-c", "user.email=test@example.invalid", "commit", "-q", "-m", "first test commit"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("git %v does not work here: %v %s", args, err, out)
		}
	}
	out, err := executeLocalPCTool(root, LocalToolCall{Name: "git_log", Arguments: map[string]any{"limit": float64(5)}})
	if err != nil || !strings.Contains(out, "first test commit") {
		t.Fatalf("git_log = %q, %v", out, err)
	}
}

func TestLocalHookFailsClosedOnABrokenStateFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".tiiny"), 0700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(root, ".tiiny", "local-mode")
	input, _ := json.Marshal(localHookInput{Prompt: "review the secret design", SessionID: "s1", CWD: root})
	run := func() string {
		var out bytes.Buffer
		if code := runLocalHookCommand("http://127.0.0.1:1", bytes.NewReader(input), &out); code != 0 {
			t.Fatalf("hook exit = %d", code)
		}
		return out.String()
	}
	t.Setenv("TIINY_LOCAL_MODE", "")
	t.Setenv("TIINY_LOCAL_ON_FAIL", "")

	if err := os.WriteFile(statePath, []byte(`{"enabled": tr`), 0600); err != nil {
		t.Fatal(err)
	}
	if out := run(); !strings.Contains(out, `"suppressOriginalPrompt":true`) || !strings.Contains(out, "local-mode") {
		t.Fatalf("a corrupt state file let the prompt go to the cloud: %q", out)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0700); err != nil { // unreadable as a file
		t.Fatal(err)
	}
	if out := run(); !strings.Contains(out, `"suppressOriginalPrompt":true`) {
		t.Fatalf("an unreadable state file let the prompt go to the cloud: %q", out)
	}
	t.Setenv("TIINY_LOCAL_ON_FAIL", "cloud")
	if out := run(); out != "" {
		t.Fatalf("the explicit cloud fallback was not honoured: %q", out)
	}
}

func readInstalledSettings(t *testing.T, root string) (map[string]any, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("installed settings are not JSON: %s", raw)
	}
	return settings, string(raw)
}

func TestLocalInstallMergesWithExistingHooks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	existing := `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"my-own-prompt-hook"}]}],
		"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"my-bash-guard"}]}]},
		"statusLine":{"type":"command","command":"my-status-line"}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.local.json"), []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // installing twice must not duplicate anything
		if err := installLocalHookSettings(root); err != nil {
			t.Fatal(err)
		}
	}
	settings, raw := readInstalledSettings(t, root)
	for _, kept := range []string{"my-own-prompt-hook", "my-bash-guard", "my-status-line", "local-hook", "local-session-start"} {
		if !strings.Contains(raw, kept) {
			t.Fatalf("installed settings lost %q: %s", kept, raw)
		}
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if entries, _ := hooks["UserPromptSubmit"].([]any); len(entries) != 2 {
		t.Fatalf("UserPromptSubmit has %d entries, want the user's hook and ours: %s", len(entries), raw)
	}
	if strings.Count(raw, "local-session-start") != 1 {
		t.Fatalf("a second install duplicated the hook: %s", raw)
	}
}

func TestLocalInstallRefusesUnparseableSettings(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.local.json")
	broken := `{"permissions": {"allow": ["Read"],} // edited by hand`
	if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
		t.Fatal(err)
	}
	if err := installLocalHookSettings(root); err == nil {
		t.Fatal("the installer overwrote a settings file it could not parse")
	}
	if raw, _ := os.ReadFile(path); string(raw) != broken {
		t.Fatalf("the unparseable settings file was changed: %s", raw)
	}
}
