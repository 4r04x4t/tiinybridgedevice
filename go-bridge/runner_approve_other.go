//go:build !mips && !mipsle && !unix

package main

import "os/exec"

// Without process groups only the command itself can be killed.
func startInProcessGroup(c *exec.Cmd) {}

func killProcessGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = c.Process.Kill()
	}
}
