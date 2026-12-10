//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// On case-insensitive filesystems (macOS, Windows) ".GIT/config" opens the
// real .git/config, so every deny entry is compared without regard to case:
// VCS and key directories as well as secret file names.
func TestLocalFileToolsDenySecretPathsInAnyCase(t *testing.T) {
	for _, name := range []string{
		".GIT/config", ".Git", "sub/.GIT/HEAD", ".SSH/id_ed25519.pub", ".Ssh/known_hosts",
		".GnuPG/pubring.kbx", ".ENV", ".Env.local", "Server.KEY", "ID_RSA", "Secrets.Env", "CREDENTIALS.json",
	} {
		if !isDeniedSecretPath(name) {
			t.Fatalf("secret path %q is not denied", name)
		}
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".GIT"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".GIT", "config"), []byte("url = https://user:placeholder@example.invalid/r.git"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := executeLocalPCTool(root, LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": ".GIT/config"}}); err == nil {
		t.Fatalf("read_file returned an upper-case VCS config: %q", out)
	}
}
