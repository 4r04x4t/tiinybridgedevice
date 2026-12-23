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

// The --tls-auto private key belongs to the state too. Under its fixed name
// in the shared /tmp a reboot removes it, and clients must trust a new one.
func TestStateDirEnvMovesTheAutoTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TIINY_STATE_DIR", " "+dir+" ")
	certPath, keyPath := persistentTLSCertPaths()
	if certPath != filepath.Join(dir, "cert.pem") || keyPath != filepath.Join(dir, "key.pem") {
		t.Fatalf("certificate and key at %s and %s, want them in %s", certPath, keyPath, dir)
	}
}
