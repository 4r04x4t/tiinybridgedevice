//go:build !mips && !mipsle

package main

import (
	"strings"
	"testing"
)

// The runner's own token must never reach a command's environment, where
// the command (go test runs repository code) could read it.
func TestRunnerRefusesTheTokenVariableInEnvAllow(t *testing.T) {
	for _, allow := range [][]string{{runnerTokenEnv}, {"PATH", "TIINY_RUNNER_TOKEN"}} {
		env := newRunnerTestEnv(t)
		cfg := env.config()
		cfg.EnvAllow = allow
		_, err := prepareRunner(cfg, "tty")
		if err == nil || !strings.Contains(err.Error(), "TIINY_RUNNER_TOKEN") {
			t.Fatalf("env_allow %v: err = %v, want a refusal naming TIINY_RUNNER_TOKEN", allow, err)
		}
	}
}
