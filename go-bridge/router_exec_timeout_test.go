package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeHangingStub writes a stub program that starts a child which keeps the
// output pipe open, like a reload script that hangs on a stuck daemon.
func writeHangingStub(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho reloading\nsleep 4\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func useRouterExecTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	previous := routerExecTimeout
	routerExecTimeout = d
	t.Cleanup(func() { routerExecTimeout = previous })
}

// A host program that hangs is stopped after routerExecTimeout, so the uci
// sequence fails and lets go of routerUCIMu instead of holding it forever.
func TestRouterUCIStepsReleaseTheLockWhenAReloadHangs(t *testing.T) {
	useStubPrograms(t, writeHangingStub(t, "wifi"))
	useRouterExecTimeout(t, 200*time.Millisecond)

	start := time.Now()
	err := runUCISteps([]string{"wifi", "reload"})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the hanging wifi reload kept the uci sequence busy for %s", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "wifi reload") {
		t.Fatalf("err = %v, want an error that names the hanging step", err)
	}
	if !routerUCIMu.TryLock() {
		t.Fatal("routerUCIMu is still held after the uci sequence returned")
	}
	routerUCIMu.Unlock()
}

// A program that finishes in time still returns its combined output.
func TestRouterExecReturnsTheOutputOfAQuickProgram(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho out\necho err >&2\n"
	if err := os.WriteFile(filepath.Join(dir, "uci"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	useStubPrograms(t, dir)
	useRouterExecTimeout(t, 3*time.Second)

	out, err := routerExec("uci", "show")
	if err != nil {
		t.Fatalf("routerExec: %v", err)
	}
	if got := string(out); !strings.Contains(got, "out") || !strings.Contains(got, "err") {
		t.Fatalf("output = %q, want stdout and stderr", got)
	}
}
