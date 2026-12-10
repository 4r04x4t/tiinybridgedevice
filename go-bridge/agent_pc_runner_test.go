//go:build !mips && !mipsle

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeStubProgram(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

// runnerProgramLog is the systemCommand seam for runner tests. The runner
// resolves argv[0] to an absolute path at start, so unlike useStubPrograms
// it also finds a stub by its absolute path. Every other program stays
// unavailable, and every attempt is recorded with its exact argv.
type runnerProgramLog struct {
	mu    sync.Mutex
	argvs [][]string
	dir   string
}

func (l *runnerProgramLog) command(name string, args ...string) *exec.Cmd {
	l.mu.Lock()
	l.argvs = append(l.argvs, append([]string{name}, args...))
	l.mu.Unlock()
	if path, err := l.lookPath(name); err == nil {
		return exec.Command(path, args...)
	}
	return &exec.Cmd{Path: name, Args: append([]string{name}, args...), Err: errSystemCommandsDisabled}
}

func (l *runnerProgramLog) lookPath(file string) (string, error) {
	notFound := &exec.Error{Name: file, Err: exec.ErrNotFound}
	candidate := file
	if file == filepath.Base(file) {
		candidate = filepath.Join(l.dir, file)
	}
	if l.dir == "" || filepath.Dir(candidate) != l.dir {
		return "", notFound
	}
	if info, err := os.Stat(candidate); err != nil || info.IsDir() || info.Mode()&0111 == 0 {
		return "", notFound
	}
	return candidate, nil
}

func (l *runnerProgramLog) calls() [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]string(nil), l.argvs...)
}

func useRunnerStubs(t *testing.T, dir string) *runnerProgramLog {
	t.Helper()
	log := &runnerProgramLog{dir: dir}
	systemCommand, systemLookPath = log.command, log.lookPath
	t.Cleanup(func() { installSystemCommandLog(testSystemCommands) })
	return log
}

// stubRunnerCommand writes a stub program and returns a command for it,
// resolved the way the runner resolves argv[0] at start.
func stubRunnerCommand(t *testing.T, stubs, name, body string, args ...string) runnerCommand {
	t.Helper()
	writeStubProgram(t, stubs, name, body)
	return runnerCommand{ID: "stub", Argv: append([]string{name}, args...), path: filepath.Join(stubs, name)}
}

// The runner starts programs only through the systemCommand seam, so the
// test guard sees and refuses every attempt, with the exact argv.
func TestRunnerCommandStartsProgramsOnlyThroughTheSeam(t *testing.T) {
	log := useRunnerStubs(t, "")
	cmd := runnerCommand{ID: "x", Argv: []string{"go", "test", "a b;rm -rf /"}, path: "/usr/bin/go"}
	_, _, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), nil, maxRunnerOutputBytes)
	if !errors.Is(err, errSystemCommandsDisabled) {
		t.Fatalf("the runner did not go through the seam: err = %v", err)
	}
	got := log.calls()
	if len(got) != 1 || strings.Join(got[0], "|") != "/usr/bin/go|test|a b;rm -rf /" {
		t.Fatalf("recorded argv = %q, want the resolved program and the exact arguments", got)
	}
}

func TestRunnerCommandPassesEachArgumentUnsplit(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-args", `for a in "$@"; do printf '[%s]\n' "$a"; done`, "a b;rm -rf /", "$HOME", "*")
	out, code, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), nil, maxRunnerOutputBytes)
	want := "[a b;rm -rf /]\n[$HOME]\n[*]\n\nexit: 0"
	if err != nil || code != 0 || out != want {
		t.Fatalf("out = %q code = %d err = %v, want %q", out, code, err, want)
	}
}

func TestRunnerCommandRunsInItsDirectory(t *testing.T) {
	stubs, work := t.TempDir(), t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-pwd", "pwd -P")
	out, _, err := runRunnerCommand(context.Background(), cmd, work, nil, maxRunnerOutputBytes)
	want, _ := filepath.EvalSymlinks(work)
	if err != nil || !strings.HasPrefix(out, want+"\n") {
		t.Fatalf("out = %q err = %v, want it to start with %q", out, err, want)
	}
}

func TestRunnerCommandEnvironmentHoldsOnlyAllowedKeys(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	t.Setenv("TIINY_RUNNER_TEST_KEEP", "kept-value")
	t.Setenv("TIINY_RUNNER_TEST_DROP", "dropped-value")
	t.Setenv("TIINY_RUNNER_TOKEN", "placeholder-runner-token")
	cmd := stubRunnerCommand(t, stubs, "runner-env", "export -p")
	env := runnerEnv([]string{"TIINY_RUNNER_TEST_KEEP", "TIINY_RUNNER_TEST_UNSET"})
	if strings.Join(env, "|") != "TIINY_RUNNER_TEST_KEEP=kept-value" {
		t.Fatalf("runnerEnv = %q, want only the allowed key that is set", env)
	}
	out, _, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), env, maxRunnerOutputBytes)
	if err != nil || !strings.Contains(out, "kept-value") {
		t.Fatalf("out = %q err = %v, want the allowed variable", out, err)
	}
	for _, leaked := range []string{"dropped-value", "placeholder-runner-token"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("a variable outside env_allow reached the command: %q", out)
		}
	}
}

func TestRunnerCommandStdinIsDevNull(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-stdin", `if read x; then echo "got:$x"; else echo eof; fi`)
	out, _, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), nil, maxRunnerOutputBytes)
	if err != nil || out != "eof\n\nexit: 0" {
		t.Fatalf("out = %q err = %v, want an empty stdin", out, err)
	}
}

func TestRunnerCommandReportsANonZeroExit(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-fail", "echo boom >&2; exit 3")
	out, code, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), nil, maxRunnerOutputBytes)
	if err != nil || code != 3 || out != "boom\n\nexit: 3" {
		t.Fatalf("out = %q code = %d err = %v, want stderr and exit 3", out, code, err)
	}
}

func TestRunnerCommandOutputIsCapped(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-loud", `i=0; while [ $i -lt 3000 ]; do echo 0123456789; i=$((i+1)); done`)
	out, _, err := runRunnerCommand(context.Background(), cmd, t.TempDir(), nil, maxRunnerOutputBytes)
	if err != nil || len(out) != maxRunnerOutputBytes+len("\nexit: 0") || !strings.HasSuffix(out, "\nexit: 0") {
		t.Fatalf("output = %d bytes err = %v, want the %d byte cap plus the exit line", len(out), err, maxRunnerOutputBytes)
	}
}

func TestRunnerCommandStopsWhenTheContextEnds(t *testing.T) {
	stubs := t.TempDir()
	useRunnerStubs(t, stubs)
	cmd := stubRunnerCommand(t, stubs, "runner-spin", "while :; do :; done")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	started := time.Now()
	if _, _, err := runRunnerCommand(ctx, cmd, t.TempDir(), nil, maxRunnerOutputBytes); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancelled context", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the runner kept waiting %v after its context ended", elapsed)
	}
}

// The per-command timeout kills the whole process group, so a child the
// command started in the background does not outlive it.
func TestRunnerCommandTimeoutKillsTheProcessGroup(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("needs /proc to see the child process")
	}
	stubs, work := t.TempDir(), t.TempDir()
	useRunnerStubs(t, stubs)
	pidFile := filepath.Join(work, "child.pid")
	cmd := stubRunnerCommand(t, stubs, "runner-family", `( while :; do :; done ) & echo $! > "$1"; wait`, pidFile)
	cmd.TimeoutSec = 1
	_, _, err := runRunnerCommand(context.Background(), cmd, work, nil, maxRunnerOutputBytes)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the timeout", err)
	}
	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatal(readErr)
	}
	pid := strings.TrimSpace(string(raw))
	waitFor(t, "the background child to be gone", func() bool { return processGone(pid) })
}

// processGone reports that pid no longer runs: it is missing or a zombie
// waiting for a reaper.
func processGone(pid string) bool {
	raw, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

// The old intent of the PC runner tests, now through the runner's MCP
// endpoint: a command that is not in the config is refused without
// starting anything, and a configured one runs.
func TestPCRunnerRunsOnlyConfiguredCommands(t *testing.T) {
	s := newTestRunnerServer(t, "bridge")
	log := useRunnerStubs(t, s.env.stubs)
	if text, isErr := s.call(t, "cmd_touch_pc_runner_not_allowed", nil); !isErr || !strings.Contains(text, "unknown tool") {
		t.Fatalf("unconfigured command: text %q isError %v", text, isErr)
	}
	if calls := log.calls(); len(calls) != 0 {
		t.Fatalf("an unconfigured command started %q", calls)
	}
	if text, isErr := s.call(t, "cmd_go_test", nil); isErr || text != "go-stub\n\nexit: 0" {
		t.Fatalf("configured command: text %q isError %v", text, isErr)
	}
}
