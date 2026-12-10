//go:build !mips && !mipsle

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A local model that does not answer in time must not let Claude Code kill
// the hook before it writes its decision: the hook gives up at its own
// deadline, below the installed hook timeout, and blocks the prompt.
func TestLocalHookWritesDecisionAtItsDeadline(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("TIINY_API_KEY", "test-admin-token")
	t.Setenv("TIINY_LOCAL_ON_FAIL", "")
	root := t.TempDir()
	if err := enableLocalMode(root, ""); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	old := localHookDeadline
	localHookDeadline = 300 * time.Millisecond
	t.Cleanup(func() { localHookDeadline = old })

	input, _ := json.Marshal(localHookInput{Prompt: "review", SessionID: "s-slow", CWD: root})
	var output bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		runLocalHookCommand(server.URL, bytes.NewReader(input), &output)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the hook did not give up at its deadline")
	}
	if !strings.Contains(output.String(), `"decision":"block"`) || !strings.Contains(output.String(), "hook timeout") {
		t.Fatalf("hook output at its deadline = %q", output.String())
	}
}

// The deadline stays well below the timeout written into the installed hook.
func TestLocalHookDeadlineIsBelowInstalledTimeout(t *testing.T) {
	hooks, err := mergeClaudeHooks(nil, map[string]string{"UserPromptSubmit": localHookPromptCommand})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(hooks)
	var parsed map[string][]struct {
		Hooks []struct {
			Timeout int `json:"timeout"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	installed := time.Duration(parsed["UserPromptSubmit"][0].Hooks[0].Timeout) * time.Second
	if localHookDeadline <= 0 || localHookDeadline > installed-15*time.Second {
		t.Fatalf("hook deadline %s is not safely below the installed timeout %s", localHookDeadline, installed)
	}
}
