//go:build !mips && !mipsle

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureCLIOutput runs fn with stdout and stderr redirected to files.
func captureCLIOutput(t *testing.T, fn func() int) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	outFile, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	previousOut, previousErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	defer func() { os.Stdout, os.Stderr = previousOut, previousErr }()
	code = fn()
	_ = outFile.Close()
	_ = errFile.Close()
	rawOut, _ := os.ReadFile(outFile.Name())
	rawErr, _ := os.ReadFile(errFile.Name())
	return code, string(rawOut), string(rawErr)
}

const codexProfileSnippet = "\n[model_providers.tiiny]\nbase_url = \"http://192.0.2.1:11435/v1\"\nname = \"Tiiny\"\nwire_api = \"responses\"\n" +
	"\n[profiles.tiiny]\nmodel = \"model-a\"\nmodel_provider = \"tiiny\"\n"

const codexDefaultSnippet = "model = \"model-a\"\nmodel_provider = \"tiiny\"\nmodel_context_window = 32768\n" + codexProfileSnippet

// codexSetupServer answers /router/client-config like the bridge does.
func codexSetupServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") == "default" {
			_, _ = w.Write([]byte(codexDefaultSnippet))
			return
		}
		_, _ = w.Write([]byte(codexProfileSnippet))
	}))
	t.Cleanup(server.Close)
	return server
}

func runCodexSetup(t *testing.T, mode, configPath string) (int, string, string) {
	t.Helper()
	server := codexSetupServer(t)
	return captureCLIOutput(t, func() int {
		return runRemoteCLI(server.URL, "admin-token", []string{"codex-setup", "--mode", mode, "--config", configPath})
	})
}

func TestCodexSetupReportsSuccessInsteadOfUsage(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "codex", "config.toml")
	code, stdout, stderr := runCodexSetup(t, "profile", configPath)
	if code != 0 || !strings.Contains(stdout, "Wrote new Codex profile config "+configPath) {
		t.Fatalf("exit code = %d, stdout = %q", code, stdout)
	}
	if strings.Contains(stderr, "usage:") {
		t.Fatalf("a successful run printed the usage text: %q", stderr)
	}
	written, err := os.ReadFile(configPath)
	if err != nil || string(written) != codexProfileSnippet {
		t.Fatalf("config = %q, %v", written, err)
	}
}

func TestCodexSetupReportsWriteErrors(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(blocker, "config.toml")
	code, stdout, stderr := runCodexSetup(t, "profile", configPath)
	if code == 0 || strings.Contains(stdout, "Merged") {
		t.Fatalf("a failed write was reported as success: code = %d, stdout = %q", code, stdout)
	}
	if strings.Contains(stderr, "usage:") || !strings.Contains(stderr, "not-a-directory") {
		t.Fatalf("the error was replaced by the usage text: %q", stderr)
	}
}

const existingCodexConfig = `# my settings
model = "old-model"
approval_policy = "never"
notify = [
  "notify-send",
  "[not a table]",
]

[mcp_servers.existing]
command = "existing-tool"
`

// tomlSection returns the lines from the header up to the next table header.
func tomlSection(doc, header string) string {
	_, rest, found := strings.Cut(doc, header+"\n")
	if !found {
		return ""
	}
	if next := strings.Index(rest, "\n["); next >= 0 {
		rest = rest[:next]
	}
	return rest
}

func TestCodexSetupDefaultModeKeepsTopLevelKeysAtTopLevel(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(configPath, []byte(existingCodexConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCodexSetup(t, "default", configPath); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	raw, _ := os.ReadFile(configPath)
	merged := string(raw)
	topLevel, _, _ := strings.Cut(merged, "\n[mcp_servers.existing]")
	for _, want := range []string{`model = "model-a"`, `model_provider = "tiiny"`, "model_context_window = 32768", `approval_policy = "never"`, `"[not a table]",`, "# my settings"} {
		if !strings.Contains(topLevel, want) {
			t.Errorf("top level of the merged config lacks %q:\n%s", want, merged)
		}
	}
	if strings.Contains(merged, `"old-model"`) || strings.Count(topLevel, "\nmodel = ") != 1 {
		t.Errorf("the old top-level model was not replaced exactly once:\n%s", merged)
	}
	if section := tomlSection(merged, "[mcp_servers.existing]"); strings.TrimSpace(section) != `command = "existing-tool"` {
		t.Errorf("keys were added to the user's last table: %q", section)
	}
	if section := tomlSection(merged, "[profiles.tiiny]"); !strings.Contains(section, `model_provider = "tiiny"`) {
		t.Errorf("profile table is missing or incomplete:\n%s", merged)
	}
	backup, err := os.ReadFile(configPath + ".bak")
	if err != nil || string(backup) != existingCodexConfig {
		t.Fatalf("backup = %q, %v", backup, err)
	}
}

func TestCodexSetupProfileModeStillAppendsTables(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(configPath, []byte(existingCodexConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCodexSetup(t, "profile", configPath); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	raw, _ := os.ReadFile(configPath)
	if want := strings.TrimRight(existingCodexConfig, "\n") + "\n\n" + codexProfileSnippet; string(raw) != want {
		t.Fatalf("profile merge changed:\n%s", raw)
	}
}

func codexClientConfig(t *testing.T, providerID string) string {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{DefaultModel: "model-a"})
	req := httptest.NewRequest(http.MethodGet, "/router/client-config", nil)
	query := req.URL.Query()
	query.Set("client", "codex")
	query.Set("format", "raw")
	query.Set("provider_id", providerID)
	req.URL.RawQuery = query.Encode()
	rec := httptest.NewRecorder()
	bridge.handleRouterClientConfig(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("client-config = %d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestCodexProviderIDIsQuotedInTheTableHeader(t *testing.T) {
	if config := codexClientConfig(t, "lab_1-x"); !strings.Contains(config, "\n[model_providers.lab_1-x]\n") {
		t.Errorf("a bare provider id must stay unquoted:\n%s", config)
	}
	if config := codexClientConfig(t, "my.provider"); !strings.Contains(config, "\n[model_providers.\"my.provider\"]\n") {
		t.Errorf("a dotted provider id was not quoted:\n%s", config)
	}
	hostile := "x]\n[mcp_servers.evil]\ncommand = \"sh\"\n[y"
	config := codexClientConfig(t, hostile)
	for _, line := range strings.Split(config, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "[mcp_servers.evil") || strings.HasPrefix(strings.TrimSpace(line), "command") {
			t.Fatalf("provider_id added a table of its own:\n%s", config)
		}
	}
	if !strings.Contains(config, `[model_providers."x]\n[mcp_servers.evil]\ncommand = \"sh\"\n[y"]`) {
		t.Errorf("hostile provider id is not one quoted key:\n%s", config)
	}
}
