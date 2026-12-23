package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// digestLogFile runs local_log_digest on a file with the given text and
// returns what the model was asked to read.
func digestLogFile(t *testing.T, log string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	var asked string
	chat := func(_ context.Context, _, _, prompt string, _ int) (string, error) {
		asked = prompt
		return "ok", nil
	}
	result := executeLocalMCPTool(context.Background(), root, "local_log_digest", map[string]any{"path": "test.log"}, chat, nil)
	if result["isError"] == true {
		t.Fatalf("local_log_digest failed: %v", result)
	}
	return asked
}

// The failure is usually at the end of a long log, so a file is cut like
// command_output: the model gets the last part and is told that it was cut.
func TestLogDigestOfALongFileKeepsItsEnd(t *testing.T) {
	const failure = "--- FAIL: TestRouterBoot (0.01s)\n    boot_test.go:42: no route\nFAIL\n"
	asked := digestLogFile(t, "FIRST LINE\n"+strings.Repeat("ok      example/pkg     0.012s\n", 12000)+failure)
	if !strings.HasSuffix(asked, failure) || strings.Contains(asked, "FIRST LINE") {
		t.Fatalf("the model got %d bytes ending in %q, not the end of the log", len(asked), asked[len(asked)-40:])
	}
	notice := fmt.Sprintf("[log cut to its last %d bytes]\n", maxLocalFileBytes)
	if !strings.HasPrefix(asked, notice) || len(asked) != len(notice)+maxLocalFileBytes {
		t.Fatalf("the model got %d bytes starting with %q, want the cut notice and the last %d bytes", len(asked), asked[:40], maxLocalFileBytes)
	}
}

func TestLogDigestOfAFileUpToTheLimitIsUncut(t *testing.T) {
	for _, size := range []int{1, maxLocalFileBytes - 1, maxLocalFileBytes} {
		log := strings.Repeat("x", size)
		if asked := digestLogFile(t, log); asked != log {
			t.Fatalf("a log of %d bytes reached the model as %d bytes starting with %.40q", size, len(asked), asked)
		}
	}
}
