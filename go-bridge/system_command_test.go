package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var errSystemCommandsDisabled = errors.New("system commands are disabled in tests")

// systemCommandLog stands in for the host's programs during tests: every
// attempt is recorded, no host program is "installed" and none is started.
// The only programs that can run are stub scripts a test wrote into stubDir.
type systemCommandLog struct {
	mu      sync.Mutex
	calls   []string
	stubDir string
}

func (l *systemCommandLog) command(name string, args ...string) *exec.Cmd {
	l.mu.Lock()
	l.calls = append(l.calls, strings.Join(append([]string{name}, args...), " "))
	l.mu.Unlock()
	if path, err := l.lookPath(name); err == nil {
		return exec.Command(path, args...)
	}
	// A Cmd with Err set fails in Start, Run, Output and CombinedOutput
	// before any process is created.
	return &exec.Cmd{Path: name, Args: append([]string{name}, args...), Err: errSystemCommandsDisabled}
}

func (l *systemCommandLog) lookPath(file string) (string, error) {
	notFound := &exec.Error{Name: file, Err: exec.ErrNotFound}
	if l.stubDir == "" || file != filepath.Base(file) {
		return "", notFound
	}
	candidate := filepath.Join(l.stubDir, file)
	if info, err := os.Stat(candidate); err != nil || info.IsDir() || info.Mode()&0111 == 0 {
		return "", notFound
	}
	return candidate, nil
}

// Calls returns the recorded command lines and clears the log.
func (l *systemCommandLog) Calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	calls := l.calls
	l.calls = nil
	return calls
}

func installSystemCommandLog(l *systemCommandLog) {
	systemCommand = l.command
	systemLookPath = l.lookPath
}

// testSystemCommands is the log TestMain installs for the whole run.
var testSystemCommands = &systemCommandLog{}

// captureSystemCommands gives the test its own log, so it can assert exactly
// which host programs the code under test tried to start.
func captureSystemCommands(t *testing.T) *systemCommandLog {
	t.Helper()
	return useStubPrograms(t, "")
}

// useStubPrograms is captureSystemCommands for tests that need a program to
// exist: executable files the test wrote into dir are found and run by their
// base name; every other program stays unavailable.
func useStubPrograms(t *testing.T, dir string) *systemCommandLog {
	t.Helper()
	log := &systemCommandLog{stubDir: dir}
	installSystemCommandLog(log)
	t.Cleanup(func() { installSystemCommandLog(testSystemCommands) })
	return log
}

func TestSystemCommandsNeverRunInTests(t *testing.T) {
	log := captureSystemCommands(t)
	if out := runCmdTrimmed("uname", "-a"); out != "" {
		t.Fatalf("a real command ran in a test: %q", out)
	}
	if err := execCommandRestart(); !errors.Is(err, errSystemCommandsDisabled) {
		t.Fatalf("restart command error = %v, want the disabled marker", err)
	}
	if _, _, err := genWGKeyPair(); !errors.Is(err, errSystemCommandsDisabled) {
		t.Fatalf("wg key generation error = %v, want the disabled marker", err)
	}
	if _, err := systemLookPath("sh"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("lookPath error = %v, want not found", err)
	}
	want := []string{"uname -a", "/etc/init.d/tiiny-bridge restart", "wg genkey"}
	if got := log.Calls(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("recorded commands = %q, want %q", got, want)
	}
}
