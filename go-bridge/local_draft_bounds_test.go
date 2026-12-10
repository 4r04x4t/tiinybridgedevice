package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// local_draft reads its context_paths into one prompt. The list length, the
// total context and the task text are bounded, so one call cannot build a
// prompt larger than the router's RAM (24.9 MB).
func TestLocalDraftContextPathsAreBounded(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("a", 64*1024)
	for i := 0; i < 6; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("big%d.txt", i)), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "small.txt"), []byte("small context"), 0o600); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	chat := func(_ context.Context, _, _, prompt string, _ int) (string, error) {
		prompts = append(prompts, prompt)
		return "draft", nil
	}
	draft := func(task string, paths ...string) map[string]any {
		list := make([]any, 0, len(paths))
		for _, p := range paths {
			list = append(list, p)
		}
		return executeLocalMCPTool(context.Background(), root, "local_draft",
			map[string]any{"task": task, "context_paths": list}, chat, nil)
	}
	refused := func(what string, result map[string]any, want string) {
		t.Helper()
		text := result["content"].([]map[string]any)[0]["text"].(string)
		if result["isError"] != true || !strings.Contains(text, want) {
			t.Fatalf("%s: result = %v %.200q, want an error naming %q", what, result["isError"], text, want)
		}
	}

	repeated := make([]string, 400)
	for i := range repeated {
		repeated[i] = "big0.txt"
	}
	refused("400 copies of one path", draft("write docs", repeated...), "at most 16")
	refused("six 64 KiB files", draft("write docs", "big0.txt", "big1.txt", "big2.txt", "big3.txt", "big4.txt", "big5.txt"), "at most 262144 bytes")
	refused("oversized task", draft(strings.Repeat("t", maxLocalInlineInputBytes+1), "small.txt"), "task is too large")
	if len(prompts) != 0 {
		t.Fatalf("a refused local_draft call reached the model %d times", len(prompts))
	}

	result := draft("write docs", "small.txt", "small.txt", "big0.txt")
	if result["isError"] == true || len(prompts) != 1 {
		t.Fatalf("a bounded local_draft call failed: %v", result)
	}
	if strings.Count(prompts[0], "=== small.txt ===") != 1 || !strings.Contains(prompts[0], "small context") {
		t.Fatalf("a duplicate path was not read exactly once: %.300q", prompts[0])
	}
}
