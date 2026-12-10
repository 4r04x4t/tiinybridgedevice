package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the whole test run away from the host's system files: state,
// credentials, the init script and the secrets file all live in a temporary
// directory, even when the tests run as root on a router or in a container.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tiiny-bridge-test-")
	if err != nil {
		panic(err)
	}
	bridgePrivateStateDir = filepath.Join(dir, "state")
	openWebUICredDir = filepath.Join(dir, "state")
	agentJobsDir = filepath.Join(dir, "state", "jobs")
	initScriptPath = filepath.Join(dir, "init.d", "tiiny-bridge")
	secretsEnvPath = filepath.Join(dir, "etc", "secrets.env")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
