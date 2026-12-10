//go:build !mips && !mipsle

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localHookRootServer answers the first turn with a read_file call for
// top.txt and the second with a final answer. It sends what the hook
// returned for the tool on the results channel.
func localHookRootServer(t *testing.T, results chan<- string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ToolResults []LocalToolResult `json:"tool_results"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.ToolResults) == 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "tool_calls", "tool_calls": []LocalToolCall{
				{ID: "call-1", Name: "read_file", Arguments: map[string]any{"path": "top.txt"}},
			}})
			return
		}
		results <- body.ToolResults[0].Content
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "done", "answer": "local answer"})
	}))
	t.Cleanup(server.Close)
	return server
}

func localHookRootProject(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	if err := enableLocalMode(root, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "top.txt"), []byte("project top file"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "go-bridge", "deep")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, sub
}

// A session that has cd'ed into a subdirectory still runs under the local
// mode switched on in the project root: the hook walks up to the directory
// that holds .tiiny/local-mode and uses it as the tool root too.
func TestLocalHookFindsProjectRootFromSubdirectory(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("TIINY_API_KEY", "test-admin-token")
	t.Setenv("TIINY_LOCAL_ON_FAIL", "")
	root, sub := localHookRootProject(t)
	results := make(chan string, 4)
	server := localHookRootServer(t, results)

	input, _ := json.Marshal(localHookInput{Prompt: "review", SessionID: "s-sub", CWD: sub})
	var output bytes.Buffer
	runLocalHookCommand(server.URL, bytes.NewReader(input), &output)
	if !strings.Contains(output.String(), `"decision":"block"`) || !strings.Contains(output.String(), "local answer") {
		t.Fatalf("hook in a subdirectory let the prompt go to the cloud: %q", output.String())
	}
	if got := <-results; got != "project top file" {
		t.Fatalf("read_file ran against the wrong root: %q", got)
	}

	// Outside the project tree, CLAUDE_PROJECT_DIR still names the project.
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	input, _ = json.Marshal(localHookInput{Prompt: "review", SessionID: "s-out", CWD: t.TempDir()})
	output.Reset()
	runLocalHookCommand(server.URL, bytes.NewReader(input), &output)
	if !strings.Contains(output.String(), `"decision":"block"`) {
		t.Fatalf("hook outside the tree ignored CLAUDE_PROJECT_DIR: %q", output.String())
	}
	<-results
}

// The local-* CLI commands resolve the same root, so `local off` in a
// subdirectory really switches local mode off and the status line shows it.
func TestLocalCommandsFindProjectRootFromSubdirectory(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	root, sub := localHookRootProject(t)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(sub); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })

	var start bytes.Buffer
	runLocalSessionStart(&start)
	if !strings.Contains(start.String(), "TIINY LOCAL is enabled") {
		t.Fatalf("session start in a subdirectory = %q", start.String())
	}
	if code := runLocalControl([]string{"off"}); code != 0 {
		t.Fatalf("local off exit = %d", code)
	}
	if _, err := os.Stat(filepath.Join(root, ".tiiny", "local-mode")); !os.IsNotExist(err) {
		t.Fatalf("local off in a subdirectory left the root state file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sub, ".tiiny")); !os.IsNotExist(err) {
		t.Fatalf("local off created state in the subdirectory: %v", err)
	}
}
