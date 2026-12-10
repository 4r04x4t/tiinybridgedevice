package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newLocalRootTestBridge(t *testing.T) *Bridge {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"summary"}}],"usage":{"total_tokens":2}}`))
	}))
	t.Cleanup(model.Close)
	return newRouteTestBridge(t, Config{BridgeToken: "admin-token", OpenAIUpstream: model.URL + "/v1", DefaultModel: "m"})
}

func TestLocalFileToolsNeedAnExplicitRootOverHTTP(t *testing.T) {
	bridge := newLocalRootTestBridge(t)
	t.Setenv("TIINY_MCP_ROOT", "")
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"local_summarize_file", map[string]any{"path": "main.go"}},
		{"local_summarize_dir", map[string]any{"path": "."}},
		{"local_grep_explain", map[string]any{"path": ".", "pattern": "package"}},
		{"local_extract", map[string]any{"path": "main.go", "json_schema": "{}"}},
		{"local_log_digest", map[string]any{"path": "main.go"}},
	} {
		result := callMCPTool(t, bridge, "admin-token", call.name, call.args)
		text := mcpResultText(t, result)
		if result["isError"] != true || !strings.Contains(text, "TIINY_MCP_ROOT") {
			t.Fatalf("%s read the bridge host without an explicit root: %v %q", call.name, result["isError"], text)
		}
	}
}

func TestLocalFileToolsRejectTheFilesystemRoot(t *testing.T) {
	bridge := newLocalRootTestBridge(t)
	t.Setenv("TIINY_MCP_ROOT", "/")
	result := callMCPTool(t, bridge, "admin-token", "local_summarize_file", map[string]any{"path": "etc/hostname"})
	if text := mcpResultText(t, result); result["isError"] != true || !strings.Contains(text, "filesystem root") {
		t.Fatalf("a root of / was accepted: %q", text)
	}
	if _, err := safeProjectPath("/", "etc/hostname"); err == nil {
		t.Fatal("safeProjectPath accepted / as the project root")
	}
}

func TestLocalFileToolsStayInsideTheExplicitRoot(t *testing.T) {
	bridge := newLocalRootTestBridge(t)
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, path := range []string{filepath.Join(root, "inside.txt"), outside} {
		if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TIINY_MCP_ROOT", root)
	result := callMCPTool(t, bridge, "admin-token", "local_summarize_file", map[string]any{"path": "inside.txt"})
	if result["isError"] == true {
		t.Fatalf("a file inside the explicit root was refused: %q", mcpResultText(t, result))
	}
	for _, path := range []string{outside, "/etc/hostname", "../outside.txt"} {
		result = callMCPTool(t, bridge, "admin-token", "local_summarize_file", map[string]any{"path": path})
		if text := mcpResultText(t, result); result["isError"] != true || !strings.Contains(text, "escapes project root") {
			t.Fatalf("path %q outside the root was accepted: %q", path, text)
		}
	}
}

func TestLocalStdioCallerKeepsTheWorkingDirectoryAsRoot(t *testing.T) {
	t.Setenv("TIINY_MCP_ROOT", "")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := localToolRootFor(withLocalStdioCaller(context.Background())); got != wd {
		t.Fatalf("stdio root = %q, want the working directory %q", got, wd)
	}
	if got := localToolRootFor(context.Background()); got != "" {
		t.Fatalf("server root without TIINY_MCP_ROOT = %q, want none", got)
	}
}

func TestLocalFileToolsDenySecretAndSystemPaths(t *testing.T) {
	for _, name := range []string{
		".git-credentials", ".netrc", ".npmrc", ".envrc", "id_ecdsa", "cert.pfx", "store.P12",
		"sub/.netrc", "home/user/.ssh/config", ".env", "server.key",
	} {
		if !isDeniedSecretPath(name) {
			t.Fatalf("secret path %q is not denied", name)
		}
	}
	for _, name := range []string{"main.go", "docs/environment.md", "keys/readme.txt"} {
		if isDeniedSecretPath(name) {
			t.Fatalf("ordinary path %q is denied", name)
		}
	}
	for _, path := range []string{"/proc/self/environ", "/sys/kernel/notes", "/dev/mem", "/proc", "/dev"} {
		if !isDeniedSystemPath(path) {
			t.Fatalf("system path %q is not denied", path)
		}
	}
	for _, path := range []string{"/home/user/proc/file", "/developer/notes", "/system/file"} {
		if isDeniedSystemPath(path) {
			t.Fatalf("ordinary path %q is denied as a system path", path)
		}
	}
}
