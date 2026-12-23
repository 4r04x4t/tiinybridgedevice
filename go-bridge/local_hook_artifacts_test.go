//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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
	text, err := withLocalPatchNote(root, answer, answer)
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

// savedLocalPatch returns the one patch file below root.
func savedLocalPatch(t *testing.T, root string) string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(root, ".tiiny", "patches", "*.diff"))
	if len(matches) != 1 {
		t.Fatalf("patch files = %v, want one", matches)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A long answer is shown as a preview, but the patch it proposes is saved
// whole, wherever it starts: the user is told to run git apply on that file.
func TestLocalLongAnswerSavesTheWholePatch(t *testing.T) {
	diff := "diff --git a/list.txt b/list.txt\nnew file mode 100644\n--- /dev/null\n+++ b/list.txt\n@@ -0,0 +1,400 @@\n" +
		strings.Repeat("+a line of the new file\n", 400)
	for name, intro := range map[string]string{
		"diff inside the preview": "Here is the change.\n\n",
		"diff after the preview":  strings.Repeat("Some background first. ", 60) + "\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			text, err := persistLocalHookAnswer(root, intro+"```diff\n"+diff+"```\n\nReview it first.\n")
			if err != nil {
				t.Fatal(err)
			}
			if saved := savedLocalPatch(t, root); saved != diff {
				t.Errorf("saved patch has %d bytes, the proposed one %d; it ends with %q", len(saved), len(diff), saved[max(len(saved)-120, 0):])
			}
			if len(text) > 2000 || !strings.Contains(text, "Full Tiiny answer: ") || !strings.Contains(text, "Proposed patch saved to ") {
				t.Errorf("shown text (%d bytes) = %q", len(text), text)
			}
		})
	}
}

// git counts the lines of a hunk, so a blank context line at its end belongs
// to the patch.
func TestLocalPatchKeepsABlankLastContextLine(t *testing.T) {
	for name, last := range map[string]string{"space only": " \n", "empty line": "\n"} {
		diff := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n-a\n+b\n" + last
		for form, answer := range map[string]string{"fenced": "Fix:\n```diff\n" + diff + "```\n", "bare": "Fix:\n" + diff} {
			if patch := extractUnifiedDiff(answer); patch != diff {
				t.Errorf("%s, %s: patch = %q, want %q", name, form, patch, diff)
			}
		}
	}
}

// The preview of a long answer never ends in half a character.
func TestLocalLongAnswerPreviewKeepsWholeCharacters(t *testing.T) {
	text, err := persistLocalHookAnswer(t.TempDir(), "x"+strings.Repeat("é", 5000))
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(text) || !strings.Contains(text, "é...") {
		t.Fatalf("preview = %q", text)
	}
}
