//go:build !mips && !mipsle

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeDefaultCLITokenFile(t *testing.T, home string, mode os.FileMode) {
	t.Helper()
	dir := filepath.Join(home, ".config", "tiiny-bridge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(mcpSyncTestToken), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestCLIUsesDefaultTokenFile(t *testing.T) {
	_, home := useMCPSyncTestEnv(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	writeDefaultCLITokenFile(t, home, 0o600)
	if code, _, errOut := captureCLIOutput(t, func() int { return runRemoteCLI(srv.URL, "", []string{"health"}) }); code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if gotAuth != "Bearer "+mcpSyncTestToken {
		t.Fatalf("Authorization = %q, want the token file's token", gotAuth)
	}
	gotAuth = ""
	_, _, _ = captureCLIOutput(t, func() int { return runRemoteCLI(srv.URL, "explicit-tok", []string{"health"}) })
	if gotAuth != "Bearer explicit-tok" {
		t.Fatalf("explicit token lost to the file: %q", gotAuth)
	}
}

func TestCLIRefusesReadableDefaultTokenFile(t *testing.T) {
	_, home := useMCPSyncTestEnv(t)
	writeDefaultCLITokenFile(t, home, 0o640)
	code, _, errOut := captureCLIOutput(t, func() int { return runRemoteCLI("http://127.0.0.1:1", "", []string{"health"}) })
	if code != 1 || !strings.Contains(errOut, "chmod 600") || strings.Contains(errOut, mcpSyncTestToken) {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
}

func TestMCPSyncReplacesShadowingProjectAndLocalEntries(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	log, home := useMCPSyncTestEnv(t, bridge.URL)
	cwd, _ := os.Getwd()
	claudeJSON := `{"mcpServers":{"tiiny":{}},"projects":{` + strconv.Quote(cwd) + `:{"mcpServers":{"tiiny":{}}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	state := `{"last_url":"` + bridge.URL + `","scope":"user","token_sha256":"` + mcpSyncTokenHash(mcpSyncTestToken) + `"}`
	_ = os.MkdirAll(filepath.Join(home, ".config", "tiiny-bridge"), 0o700)
	if err := os.WriteFile(filepath.Join(home, ".config", "tiiny-bridge", "mcp-sync.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, nil) })
	calls := strings.Join(log.Calls(), "\n")
	if code != 0 || !strings.Contains(calls, "mcp remove tiiny -s local") || !strings.Contains(calls, "--scope user tiiny") {
		t.Fatalf("code=%d out=%q err=%q calls=%q", code, out, errOut, calls)
	}
	if !strings.Contains(out, "removed the local-scope entry") {
		t.Fatalf("out = %q", out)
	}
	// Only the user entry left: nothing to do.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"tiiny":{}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, nil) }); code != 0 || !strings.Contains(out, "unchanged") {
		t.Fatalf("second run: %d %q", code, out)
	}
	if calls := log.Calls(); len(calls) != 0 {
		t.Fatalf("unexpected claude calls: %q", calls)
	}
}
