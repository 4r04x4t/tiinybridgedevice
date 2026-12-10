//go:build !mips && !mipsle && !unix

package main

import (
	"context"
	"os/exec"
)

// Without a Unix terminal there is no one to ask: refuse.
func ttyApprove(context.Context, runnerCommand, string) bool { return false }

// Without process groups only the command itself can be killed.
func startInProcessGroup(c *exec.Cmd) {}

func killProcessGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = c.Process.Kill()
	}
}
