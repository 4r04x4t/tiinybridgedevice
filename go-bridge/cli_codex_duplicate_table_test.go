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

// mergeIntoCodexConfig runs codex-setup with the bridge's own snippet on a
// config with the given content. It returns the new content and the output.
func mergeIntoCodexConfig(t *testing.T, mode, existing string) (merged, stdout string) {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{DefaultModel: "model-a"})
	server := httptest.NewServer(http.HandlerFunc(bridge.handleRouterClientConfig))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := captureCLIOutput(t, func() int {
		return runRemoteCLI(server.URL, "test-token", []string{"codex-setup", "--mode", mode, "--config", path})
	})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), stdout
}

func countTOMLHeader(doc, header string) int {
	count := 0
	for _, line := range strings.Split(doc, "\n") {
		if strings.TrimSpace(line) == header {
			count++
		}
	}
	return count
}

// TOML forbids defining a table twice, and Codex does not load such a file
// at all. A table the config already has stays as the user wrote it, and the
// command says so.
func TestCodexSetupNeverDefinesATableTwice(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		tables     string // what the config has
		header     string // the snippet's header for the same table
	}{
		{"sandbox settings", "default",
			"[sandbox_workspace_write]\nnetwork_access = false\nwritable_roots = [\n  \"/srv/data\",\n]\n", "[sandbox_workspace_write]"},
		{"MCP server added by hand", "profile",
			"[mcp_servers.tiiny-bridge]\nurl = \"http://192.0.2.1:11435/mcp\"\n", "[mcp_servers.tiiny-bridge]"},
		{"header with spaces, quotes and a comment", "profile",
			"[ mcp_servers . \"tiiny-bridge\" ] # by hand\nurl = \"http://192.0.2.1:11435/mcp\"\n", "[mcp_servers.tiiny-bridge]"},
		{"inline table", "profile",
			"[mcp_servers]\ntiiny-bridge = { url = \"http://192.0.2.1:11435/mcp\" }\n", "[mcp_servers.tiiny-bridge]"},
		{"dotted key", "default",
			"[model_providers]\ntiiny.base_url = \"http://192.0.2.1:11435/v1\"\n", "[model_providers.tiiny]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged, stdout := mergeIntoCodexConfig(t, tc.mode, "approval_policy = \"never\"\n\n"+tc.tables)
			if strings.Count(merged, tc.tables) != 1 {
				t.Errorf("the user's own table was changed:\n%s", merged)
			}
			if added := countTOMLHeader(strings.Replace(merged, tc.tables, "", 1), tc.header); added != 0 {
				t.Errorf("%s is defined again:\n%s", tc.header, merged)
			}
			if countTOMLHeader(merged, "[profiles.tiiny]") != 1 {
				t.Errorf("the profile is missing:\n%s", merged)
			}
			if !strings.Contains(stdout, tc.header) {
				t.Errorf("the output does not name the table that was kept: %q", stdout)
			}
		})
	}
}

// A header inside a string is text. The snippet's table must still be added.
func TestCodexSetupAddsATableThatIsOnlyQuoted(t *testing.T) {
	merged, stdout := mergeIntoCodexConfig(t, "profile",
		"[notes]\ntext = \"\"\"\n[mcp_servers.tiiny-bridge]\n\"\"\"\n")
	if countTOMLHeader(merged, "[mcp_servers.tiiny-bridge]") != 2 || strings.Contains(stdout, "[mcp_servers") {
		t.Fatalf("the table was not added next to the quoted text, stdout %q:\n%s", stdout, merged)
	}
}

// The "nothing changed" message tells the user to remove [profiles.tiiny] and
// to run the command again. The other tables of the first run are still there
// then.
func TestCodexSetupMergesAgainAfterTheProfileWasRemoved(t *testing.T) {
	first, _ := mergeIntoCodexConfig(t, "profile", "model = \"gpt-5\"\n")
	withoutProfile := strings.Replace(first, "[profiles.tiiny]\n"+tomlSection(first, "[profiles.tiiny]"), "", 1)
	if countTOMLHeader(withoutProfile, "[profiles.tiiny]") != 0 {
		t.Fatalf("the profile was not removed:\n%s", withoutProfile)
	}

	merged, stdout := mergeIntoCodexConfig(t, "profile", withoutProfile)
	for _, header := range []string{"[model_providers.tiiny]", "[mcp_servers.tiiny-bridge]", "[profiles.tiiny]", "[profiles.tiiny-fast]"} {
		if count := countTOMLHeader(merged, header); count != 1 {
			t.Errorf("%s is defined %d times:\n%s", header, count, merged)
		}
		if named := strings.Contains(stdout, header); named != (header != "[profiles.tiiny]") {
			t.Errorf("output names %s as kept = %v: %q", header, named, stdout)
		}
	}
}

// TOML allows no table below an inline table, so the snippet cannot be merged
// into such a config. The command says why and leaves the file as it was.
func TestCodexSetupRefusesAConfigItCannotExtend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	const existing = "model_providers = { other = { base_url = \"http://192.0.2.1/v1\" } }\n"
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCodexSetup(t, "profile", path)

	if code == 0 || !strings.Contains(stderr, "[model_providers.<name>]") {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q; want an error that names the key", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(path); string(after) != existing {
		t.Errorf("the config was changed:\n%s", after)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Errorf("a backup was written although nothing changed: %v", err)
	}
}
