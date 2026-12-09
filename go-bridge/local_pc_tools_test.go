package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPCToolDispatchValidationAndBoundaries(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secrets.env"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}

	for _, call := range []LocalToolCall{
		{Name: "read_file", Arguments: map[string]any{}},
		{Name: "list_dir", Arguments: map[string]any{}},
		{Name: "unknown", Arguments: map[string]any{}},
	} {
		if _, err := executeLocalPCTool(root, call); err == nil {
			t.Fatalf("invalid local tool call succeeded: %#v", call)
		}
	}
	listing, err := executeLocalPCTool(root, LocalToolCall{
		Name: "list_dir", Arguments: map[string]any{"path": "."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listing, "main.go") || strings.Contains(listing, "secrets.env") {
		t.Fatalf("safe listing = %q", listing)
	}
	grep, err := executeLocalPCTool(root, LocalToolCall{
		Name: "grep", Arguments: map[string]any{"path": ".", "pattern": "package"},
	})
	if err != nil || !strings.Contains(grep, "main.go") {
		t.Fatalf("grep = %q, %v", grep, err)
	}
	if strings.TrimSpace(marshalToolCall(LocalToolCall{Name: "read_file"})) == "" {
		t.Fatal("tool call did not marshal")
	}
}

func TestLocalGitToolValidationAndSecretFiltering(t *testing.T) {
	root := t.TempDir()
	if _, err := executeLocalGitDiff(root, map[string]any{"base": "--output=/tmp/out"}); err == nil {
		t.Fatal("option-like git diff base accepted")
	}
	_, _ = executeLocalGitDiff(root, map[string]any{"base": "HEAD"})
	_, _ = executeLocalGitLog(root, map[string]any{"limit": float64(0)})
	_, _ = executeLocalGitLog(root, map[string]any{"limit": "100"})
	_, _ = executeLocalGitLog(root, map[string]any{"limit": "invalid"})

	rawDiff := "" +
		"diff --git a/main.go b/main.go\n+safe\n" +
		"diff --git a/secrets.env b/secrets.env\n+secret\n" +
		"diff --git a/../escape b/../escape\n+outside"
	filtered := filterSecretGitDiff(root, rawDiff)
	if !strings.Contains(filtered, "main.go") ||
		strings.Contains(filtered, "secrets.env") ||
		strings.Contains(filtered, "../escape") {
		t.Fatalf("filtered diff = %q", filtered)
	}

	call := LocalToolCall{Name: "read_file", Arguments: map[string]any{"path": "main.go"}}
	raw := marshalToolCall(call)
	var decoded LocalToolCall
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Name != call.Name {
		t.Fatalf("decoded tool call = %#v, %v", decoded, err)
	}
}
