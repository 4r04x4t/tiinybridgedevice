//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newWalkTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("needle in a regular file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "blocking.fifo"), 0600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	return root
}

// runBounded fails the test when fn is still running after two seconds: an
// open() on a FIFO without a writer never returns.
func runBounded(t *testing.T, fn func() (string, error)) (string, error) {
	t.Helper()
	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		text, err := fn()
		done <- outcome{text, err}
	}()
	select {
	case got := <-done:
		return got.text, got.err
	case <-time.After(2 * time.Second):
		t.Fatal("the walk blocked on a non-regular file")
		return "", nil
	}
}

func TestLocalDirectoryWalksSkipNonRegularFiles(t *testing.T) {
	root := newWalkTestRoot(t)
	ctx := context.Background()
	text, err := runBounded(t, func() (string, error) { return readProjectDirBounded(ctx, root, ".", "") })
	if err != nil || !strings.Contains(text, "notes.txt") || strings.Contains(text, "blocking.fifo") {
		t.Fatalf("directory read = %q, %v", text, err)
	}
	text, err = runBounded(t, func() (string, error) { return grepProjectBounded(ctx, root, ".", "needle") })
	if err != nil || !strings.Contains(text, "notes.txt:1") {
		t.Fatalf("grep = %q, %v", text, err)
	}
	if _, err := runBounded(t, func() (string, error) { return readProjectFileBounded(root, "blocking.fifo", 64) }); err == nil {
		t.Fatal("a FIFO was read as a file")
	}
	if _, err := runBounded(t, func() (string, error) { return readProjectLogTail(root, "blocking.fifo", 64) }); err == nil {
		t.Fatal("a FIFO was read as a log")
	}
}

func TestLocalDirectoryWalksStopWhenTheContextIsCancelled(t *testing.T) {
	root := newWalkTestRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readProjectDirBounded(ctx, root, ".", ""); err != context.Canceled {
		t.Fatalf("directory read after cancel = %v, want context.Canceled", err)
	}
	if _, err := grepProjectBounded(ctx, root, ".", "needle"); err != context.Canceled {
		t.Fatalf("grep after cancel = %v, want context.Canceled", err)
	}
}
