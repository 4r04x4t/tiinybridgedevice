package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeStubProgram(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

// The PC runner starts programs only through the systemCommand seam, so the
// test guard sees and refuses every attempt.
func TestPCRunnerStartsProgramsOnlyThroughTheSeam(t *testing.T) {
	log := captureSystemCommands(t)
	_, err := executePCRunnerCommand(context.Background(), t.TempDir(), []string{"echo ok"}, "echo ok")
	if !errors.Is(err, errSystemCommandsDisabled) {
		t.Fatalf("the runner did not go through the seam: err = %v", err)
	}
	if got := log.Calls(); strings.Join(got, "|") != "echo ok" {
		t.Fatalf("recorded commands = %q, want the allowlisted command", got)
	}
}

func TestPCRunnerRunsTheCommandInItsDirectory(t *testing.T) {
	stubs, work := t.TempDir(), t.TempDir()
	writeStubProgram(t, stubs, "runner-pwd", "pwd -P")
	useStubPrograms(t, stubs)
	out, err := executePCRunnerCommand(context.Background(), work, []string{"runner-pwd"}, "runner-pwd")
	want, _ := filepath.EvalSymlinks(work)
	if err != nil || strings.TrimSpace(out) != want {
		t.Fatalf("out = %q err = %v, want %q", out, err, want)
	}
}

func TestPCRunnerOutputIsCapped(t *testing.T) {
	stubs := t.TempDir()
	writeStubProgram(t, stubs, "runner-loud", `i=0; while [ $i -lt 3000 ]; do echo 0123456789; i=$((i+1)); done`)
	useStubPrograms(t, stubs)
	out, err := executePCRunnerCommand(context.Background(), t.TempDir(), []string{"runner-loud"}, "runner-loud")
	if err != nil || len(out) != maxPCRunnerOutputBytes {
		t.Fatalf("output = %d bytes err = %v, want exactly the %d byte cap", len(out), err, maxPCRunnerOutputBytes)
	}
}

func TestPCRunnerStopsWhenTheContextEnds(t *testing.T) {
	stubs := t.TempDir()
	writeStubProgram(t, stubs, "runner-spin", "while :; do :; done")
	useStubPrograms(t, stubs)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := executePCRunnerCommand(ctx, t.TempDir(), []string{"runner-spin"}, "runner-spin"); err == nil {
		t.Fatal("a command that outlived its context reported success")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the runner kept waiting %v after its context ended", elapsed)
	}
}
