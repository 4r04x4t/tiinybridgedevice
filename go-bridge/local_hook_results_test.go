//go:build !mips && !mipsle

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A turn that asks for many large reads must not post more than the
// bridge's 4 MiB local-session body cap: the hook cuts each tool output to
// what the bridge keeps (maxLocalToolResultBytes) and the whole turn to
// maxLocalHookResultsBytes, and says so in the text.
func TestLocalHookBoundsToolResultsItPosts(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("TIINY_API_KEY", "test-admin-token")
	t.Setenv("TIINY_LOCAL_ON_FAIL", "")
	root := t.TempDir()
	if err := enableLocalMode(root, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(strings.Repeat("é", 125*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := make([]LocalToolCall, 40)
	for i := range calls {
		calls[i] = LocalToolCall{ID: "c", Name: "read_file", Arguments: map[string]any{"path": "big.txt"}}
	}
	posted := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte("tool_results")) {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "tool_calls", "tool_calls": calls})
			return
		}
		posted <- body
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "done", "answer": "local answer"})
	}))
	t.Cleanup(server.Close)

	input, _ := json.Marshal(localHookInput{Prompt: "read a lot", SessionID: "s-big", CWD: root})
	var output bytes.Buffer
	runLocalHookCommand(server.URL, bytes.NewReader(input), &output)
	if !strings.Contains(output.String(), "local answer") {
		t.Fatalf("hook output = %.300q", output.String())
	}
	body := <-posted
	if len(body) > 4*1024*1024/2 {
		t.Fatalf("tool results body = %d bytes, want well under the 4 MiB cap", len(body))
	}
	var request struct {
		ToolResults []LocalToolResult `json:"tool_results"`
	}
	if err := json.Unmarshal(body, &request); err != nil || len(request.ToolResults) != len(calls) {
		t.Fatalf("tool results = %d, %v", len(request.ToolResults), err)
	}
	first, last := request.ToolResults[0].Content, request.ToolResults[len(calls)-1].Content
	if len(first) > maxLocalToolResultBytes || !strings.Contains(first, "[truncated") || !strings.HasPrefix(first, "é") {
		t.Fatalf("first result = %d bytes, tail %q", len(first), first[len(first)-80:])
	}
	if !strings.Contains(last, "not run") {
		t.Fatalf("a result over the turn budget = %.120q", last)
	}
}
