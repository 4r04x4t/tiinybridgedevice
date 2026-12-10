//go:build !mips && !mipsle && unix

package main

import (
	"os/exec"
	"syscall"
)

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
