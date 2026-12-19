package main

import (
	"path/filepath"
	"testing"
)

func TestStateDirEnvMovesPrivateState(t *testing.T) {
	prevState, prevCred, prevJobs := bridgePrivateStateDir, openWebUICredDir, agentJobsDir
	t.Cleanup(func() { bridgePrivateStateDir, openWebUICredDir, agentJobsDir = prevState, prevCred, prevJobs })
	dir := t.TempDir()
	t.Setenv("TIINY_STATE_DIR", dir)
	applyStateDirEnv()
	if bridgePrivateStateDir != dir || openWebUICredDir != dir || agentJobsDir != filepath.Join(dir, "jobs") {
		t.Fatalf("state paths = %q %q %q, want %q", bridgePrivateStateDir, openWebUICredDir, agentJobsDir, dir)
	}
}
