//go:build !mips && !mipsle

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalSessionReturnsPCToolCallsAndFinalAnswer(t *testing.T) {
	var turns int
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turns++
		w.Header().Set("Content-Type", "application/json")
		if turns == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"call-1","function":{"name":"read_file","arguments":"{\"path\":\"main.go\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"local answer"}}]}`))
	}))
	defer model.Close()
	bridge, err := newBridge(Config{
		OpenAIUpstream: model.URL + "/v1",
		AnthropicUp:    model.URL,
		OllamaUp:       model.URL,
		DefaultModel:   "local-model",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	first := httptest.NewRecorder()
	bridge.ServeHTTP(first, lanTestRequest(http.MethodPost, "/router/local-session/session-1", strings.NewReader(`{"prompt":"review"}`)))
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"status":"tool_calls"`) {
		t.Fatalf("initial session = %d %s", first.Code, first.Body.String())
	}
	second := httptest.NewRecorder()
	bridge.ServeHTTP(second, lanTestRequest(http.MethodPost, "/router/local-session/session-1", strings.NewReader(`{"tool_results":[{"id":"call-1","name":"read_file","content":"package main"}]}`)))
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"answer":"local answer"`) {
		t.Fatalf("continued session = %d %s", second.Code, second.Body.String())
	}
}

func TestLocalHookFlagOutputAndLongAnswerArtifact(t *testing.T) {
	root := t.TempDir()
	if err := enableLocalMode(root, ""); err != nil {
		t.Fatal(err)
	}
	longAnswer := strings.Repeat("x", 9500)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "done", "answer": longAnswer})
	}))
	defer server.Close()
	t.Setenv("TIINY_API_KEY", "test-admin-token")
	input, _ := json.Marshal(localHookInput{Prompt: "review", SessionID: "session-1", CWD: root})
	var output bytes.Buffer
	if code := runLocalHookCommand(server.URL, bytes.NewReader(input), &output); code != 0 {
		t.Fatalf("hook exit = %d", code)
	}
	var decision map[string]any
	if err := json.Unmarshal(output.Bytes(), &decision); err != nil {
		t.Fatal(err)
	}
	hook := decision["hookSpecificOutput"].(map[string]any)
	if decision["decision"] != "block" || decision["reason"] == "" ||
		hook["hookEventName"] != "UserPromptSubmit" || hook["suppressOriginalPrompt"] != true {
		t.Fatalf("hook decision = %#v", hook)
	}
	contextText := hook["additionalContext"].(string)
	if !strings.Contains(contextText, ".tiiny/answers/") || len(contextText) >= len(longAnswer) {
		t.Fatalf("long answer preview = %q", contextText)
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".tiiny", "answers", "*.md"))
	if len(matches) != 1 {
		t.Fatalf("answer artifacts = %#v", matches)
	}
}

func TestLocalHookAbsentAndFailurePolicies(t *testing.T) {
	root := t.TempDir()
	input, _ := json.Marshal(localHookInput{Prompt: "review", SessionID: "s1", CWD: root})
	var absent bytes.Buffer
	if code := runLocalHookCommand("http://127.0.0.1:1", bytes.NewReader(input), &absent); code != 0 {
		t.Fatalf("disabled hook exit = %d", code)
	}
	if absent.Len() != 0 {
		t.Fatalf("disabled hook wrote %q", absent.String())
	}

	if err := enableLocalMode(root, ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIINY_API_KEY", "test-admin-token")
	t.Setenv("TIINY_LOCAL_ON_FAIL", "cloud")
	var cloud bytes.Buffer
	runLocalHookCommand("http://127.0.0.1:1", bytes.NewReader(input), &cloud)
	if cloud.Len() != 0 {
		t.Fatalf("cloud failure policy wrote %q", cloud.String())
	}
	t.Setenv("TIINY_LOCAL_ON_FAIL", "block")
	var block bytes.Buffer
	runLocalHookCommand("http://127.0.0.1:1", bytes.NewReader(input), &block)
	if !strings.Contains(block.String(), `"suppressOriginalPrompt":true`) {
		t.Fatalf("block failure policy = %s", block.String())
	}
}

func TestLocalPCToolsRejectSecretsAndPathEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "main.go"), "package main\n")
	write(filepath.Join(root, ".env"), "TOKEN=never-read")
	write(filepath.Join(outside, "outside.txt"), "outside-content")
	// Links inside the project that point out of it: one to a file, one to
	// the directory that holds it.
	for link, target := range map[string]string{"link.txt": filepath.Join(outside, "outside.txt"), "linkdir": outside} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}
	outsideRel, err := filepath.Rel(root, filepath.Join(outside, "outside.txt"))
	if err != nil {
		t.Fatal(err)
	}

	const escapes, denied = "path escapes project root", "access to secret, VCS or system path denied"
	cases := []struct {
		name    string
		call    LocalToolCall
		wantErr string
	}{
		{"read through a parent path", LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": outsideRel}}, escapes},
		{"read an absolute outside path", LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": filepath.Join(outside, "outside.txt")}}, escapes},
		{"read through a file symlink", LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": "link.txt"}}, escapes},
		{"read through a directory symlink", LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": "linkdir/outside.txt"}}, escapes},
		{"list a directory symlink", LocalToolCall{Name: "list_dir", Arguments: map[string]any{"path": "linkdir"}}, escapes},
		{"list the parent", LocalToolCall{Name: "list_dir", Arguments: map[string]any{"path": ".."}}, escapes},
		{"grep through a directory symlink", LocalToolCall{Name: "grep", Arguments: map[string]any{"path": "linkdir", "pattern": "outside"}}, escapes},
		{"read a secret file", LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": ".env"}}, denied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executeLocalPCTool(root, tc.call)
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("error = %v, want %q (output %q)", err, tc.wantErr, out)
			}
			if strings.Contains(out, "outside-content") || strings.Contains(out, "never-read") {
				t.Fatalf("refused call still returned content: %q", out)
			}
		})
	}

	content, err := executeLocalPCTool(root, LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": "main.go"}})
	if err != nil || content != "package main\n" {
		t.Fatalf("safe read = %q %v", content, err)
	}
	listing, err := executeLocalPCTool(root, LocalToolCall{Name: "list_dir", Arguments: map[string]any{"path": "."}})
	if err != nil || !strings.Contains(listing, "main.go") || strings.Contains(listing, ".env") {
		t.Fatalf("project listing = %q %v, want main.go and no secret file", listing, err)
	}
}

func TestLocalModeExpiryAndInstall(t *testing.T) {
	root := t.TempDir()
	originalNow := localModeNow
	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	localModeNow = func() time.Time { return now }
	t.Cleanup(func() { localModeNow = originalNow })
	if err := enableLocalMode(root, "15m"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(14*time.Minute + 59*time.Second)
	enabled, _, err := localModeEnabled(root)
	if err != nil || !enabled {
		t.Fatalf("mode expired early: enabled=%v err=%v", enabled, err)
	}
	now = now.Add(time.Second)
	enabled, _, err = localModeEnabled(root)
	if err != nil || enabled {
		t.Fatalf("mode did not expire: enabled=%v err=%v", enabled, err)
	}

	claudeDir := filepath.Join(root, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(claudeDir, "settings.local.json")
	_ = os.WriteFile(existing, []byte(`{"permissions":{"allow":["Read"]}}`), 0600)
	if err := installLocalHookSettings(root); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"UserPromptSubmit", "SessionStart", "statusLine", "respondToBashCommands", `"Read"`} {
		if !strings.Contains(string(raw), required) {
			t.Fatalf("installed settings missing %q: %s", required, raw)
		}
	}

	ensureTiinyGitignore(root)
	ignore, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
	if !strings.Contains(string(ignore), ".tiiny/") {
		t.Fatalf(".gitignore missing .tiiny: %s", ignore)
	}
}

func TestLocalAgentTaskMCPUsesPCReadOnlyTools(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var turns int
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turns++
		w.Header().Set("Content-Type", "application/json")
		if turns == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"read-1","function":{"name":"read_file","arguments":"{\"path\":\"main.go\"}"}}]}}],"usage":{"total_tokens":12}}`))
			return
		}
		_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"Summary: package main\\n```diff\\ndiff --git a/main.go b/main.go\\n--- a/main.go\\n+++ b/main.go\\n@@ -1 +1 @@\\n-package main\\n+package main\\n```\"}}],\"usage\":{\"total_tokens\":20}}"))
	}))
	defer model.Close()
	bridge, err := newBridge(Config{
		OpenAIUpstream: model.URL + "/v1",
		AnthropicUp:    model.URL,
		OllamaUp:       model.URL,
		DefaultModel:   "local-model",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(bridge)
	defer remote.Close()
	stats := &TokenStats{}
	result := executeLocalAgentTaskMCP(context.Background(), remote.Client(), remote.URL, "", root, map[string]any{
		"task":  "summarise main.go",
		"paths": []any{"main.go"},
	}, stats)
	if result["isError"] == true {
		t.Fatalf("local_agent_task failed: %#v", result)
	}
	content := result["content"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(content, "estimated_cloud_tokens_saved") || !strings.Contains(content, ".tiiny/patches/") {
		t.Fatalf("delegation result = %s", content)
	}
}
