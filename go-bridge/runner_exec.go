//go:build !mips && !mipsle

// The PC runner never runs on the router: these files are left out of the
// MIPS build, and scripts/verify.sh checks that none of their symbols is in
// the router binary. The router itself never runs commands for a client.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// maxRunnerOutputBytes bounds what one runner command returns.
const maxRunnerOutputBytes = 16 * 1024

// defaultRunnerTimeoutSec applies when a command sets no timeout_sec.
const defaultRunnerTimeoutSec = 60

// runnerCommand is one entry of the runner config: an exact argv, never a
// command line, so the model cannot add arguments and no shell sees it.
type runnerCommand struct {
	ID         string   `json:"id"`
	Argv       []string `json:"argv"`
	Safe       bool     `json:"safe"`
	TimeoutSec int      `json:"timeout_sec"`
	// path is argv[0] resolved once at start, so a later PATH change or a
	// program dropped into the jail directory cannot replace it.
	path string
}

func (c runnerCommand) timeout() time.Duration {
	if c.TimeoutSec <= 0 {
		return defaultRunnerTimeoutSec * time.Second
	}
	return time.Duration(c.TimeoutSec) * time.Second
}

// runnerEnv copies only the env_allow variables that are set, so the token
// and every other secret of the runner's own environment stay out.
func runnerEnv(allow []string) []string {
	env := []string{}
	for _, key := range allow {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

// runRunnerCommand runs cmd's exact argv in dir with exactly env and stdin
// from /dev/null. The timeout or the end of ctx kills the whole process
// group. The capped output comes back with "\nexit: N" appended; a non-zero
// exit is not an error, only a failure to start or a kill is.
func runRunnerCommand(ctx context.Context, cmd runnerCommand, dir string, env []string, limit int) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, cmd.timeout())
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", -1, err
	}
	program := cmd.path
	if program == "" {
		program = cmd.Argv[0]
	}
	// The systemCommand seam builds every host program the binary starts, so
	// the test guard sees each attempt.
	c := systemCommand(program, cmd.Argv[1:]...)
	c.Dir = dir
	c.Env = append([]string{}, env...) // never nil: nil would inherit everything
	c.Stdin = nil                      // os/exec connects nil to /dev/null
	out := &cappedBuffer{limit: limit}
	c.Stdout, c.Stderr = out, out
	// A child that keeps the output pipe open must not block Wait forever.
	c.WaitDelay = time.Second
	startInProcessGroup(c)
	if err := c.Start(); err != nil {
		return "", -1, err
	}
	stop := context.AfterFunc(ctx, func() { killProcessGroup(c) })
	waitErr := c.Wait()
	stop()
	// Background children the command left behind do not outlive it.
	killProcessGroup(c)
	code := c.ProcessState.ExitCode()
	text := fmt.Sprintf("%s\nexit: %d", out.buf.String(), code)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return text, code, ctxErr
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return text, code, waitErr
	}
	return text, code, nil
}

// cappedBuffer keeps the first limit bytes written to it and drops the rest,
// so a chatty command cannot grow the runner's memory. exec.Cmd calls Write
// from one goroutine at a time when Stdout and Stderr are the same writer.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := c.limit - c.buf.Len()
	if room > len(p) {
		room = len(p)
	}
	if room > 0 {
		c.buf.Write(p[:room])
	}
	return len(p), nil
}
