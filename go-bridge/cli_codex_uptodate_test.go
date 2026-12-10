//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexSetupSaysWhenTheConfigIsAlreadyUpToDate(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if code, stdout, stderr := runCodexSetup(t, "profile", configPath); code != 0 || !strings.Contains(stdout, "Wrote new Codex profile config") || strings.Contains(stdout, ".bak") {
		t.Fatalf("first run: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	before, _ := os.ReadFile(configPath)

	code, stdout, stderr := runCodexSetup(t, "profile", configPath)
	if code != 0 {
		t.Fatalf("second run: exit code = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "Merged") || !strings.Contains(stdout, "nothing changed") {
		t.Fatalf("second run claims a merge that did not happen: %q", stdout)
	}
	after, _ := os.ReadFile(configPath)
	if string(after) != string(before) {
		t.Fatalf("an up-to-date config was changed:\n%s", after)
	}
	if _, err := os.Stat(configPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("a backup was written although nothing changed: %v", err)
	}
}
