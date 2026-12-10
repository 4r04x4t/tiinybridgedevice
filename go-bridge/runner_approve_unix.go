//go:build !mips && !mipsle && unix

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// ttyApprove shows the exact argv and dir on the runner's controlling
// terminal and waits up to runnerApprovalTimeout for "y". Without a
// terminal (a service, a pipe) every command not marked safe is refused.
func ttyApprove(ctx context.Context, cmd runnerCommand, dir string) bool {
	tty, err := os.OpenFile(runnerTTYPath, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	// Closing the terminal also ends the read when the wait gives up.
	defer tty.Close()
	fmt.Fprintf(tty, "\ntiiny-bridge runner: the bridge asks to run\n  argv: %s\n  dir:  %s\nRun it? [y/N] (%d s) ",
		quoteRunnerArgv(cmd.Argv), strconv.Quote(dir), int(runnerApprovalTimeout/time.Second))
	return readRunnerApproval(ctx, tty, runnerApprovalTimeout)
}

// startInProcessGroup makes the command lead its own process group, so a
// kill reaches every child it started.
func startInProcessGroup(c *exec.Cmd) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Setpgid = true
}

// killProcessGroup kills the command's whole process group. It is safe to
// call after the command ended: an empty group only answers ESRCH.
func killProcessGroup(c *exec.Cmd) {
	if c.Process == nil || c.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	_ = c.Process.Kill()
}
