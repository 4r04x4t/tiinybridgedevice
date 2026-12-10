//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A new patch takes the number after the highest saved one, so deleting an
// applied 001.diff never makes the next patch overwrite an unreviewed one.
func TestLocalPatchNumberingNeverOverwritesASavedPatch(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".tiiny", "patches")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "002.diff"), []byte("unreviewed patch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	answer := "Fix:\n```diff\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n```\n"
	text, err := withLocalPatchNote(root, answer)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(filepath.Join(dir, "002.diff"))
	if string(saved) != "unreviewed patch\n" {
		t.Fatalf("a saved patch was overwritten: %q", saved)
	}
	if !strings.Contains(text, ".tiiny/patches/003.diff") {
		t.Fatalf("patch note = %q, want 003.diff", text)
	}
	if _, err := os.Stat(filepath.Join(dir, "003.diff")); err != nil {
		t.Fatal(err)
	}
}

// Two long answers saved in the same second keep separate files.
func TestLocalLongAnswersInOneSecondKeepSeparateFiles(t *testing.T) {
	root := t.TempDir()
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	old := localModeNow
	localModeNow = func() time.Time { return fixed }
	t.Cleanup(func() { localModeNow = old })
	for _, fill := range []string{"a", "b"} {
		if _, err := persistLocalHookAnswer(root, strings.Repeat(fill, 9500)); err != nil {
			t.Fatal(err)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".tiiny", "answers", "*.md"))
	if len(matches) != 2 {
		t.Fatalf("answer files = %v, want two", matches)
	}
}
