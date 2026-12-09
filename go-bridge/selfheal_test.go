package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivateStateFilesAreAtomicAndSecretSafe(t *testing.T) {
	originalDir := bridgePrivateStateDir
	bridgePrivateStateDir = filepath.Join(t.TempDir(), "state")
	t.Cleanup(func() { bridgePrivateStateDir = originalDir })

	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		DefaultModel:   "local-model",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	bridge.saveBridgeState()
	statePath := bridgeStatePath()
	if statePath == "" || filepath.Dir(statePath) != bridgePrivateStateDir {
		t.Fatalf("state path = %q", statePath)
	}
	stateInfo, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if stateInfo.Mode().Perm() != 0600 {
		t.Fatalf("state permissions = %o", stateInfo.Mode().Perm())
	}
	dirInfo, _ := os.Stat(bridgePrivateStateDir)
	if dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("state directory permissions = %o", dirInfo.Mode().Perm())
	}

	recordBridgePanic("test", errors.New("super-secret-test-value"), []byte("safe stack frame"))
	crashPath := filepath.Join(bridgePrivateStateDir, "tiiny-bridge-crash.log")
	crash, err := os.ReadFile(crashPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(crash), "super-secret-test-value") {
		t.Fatal("crash log persisted a panic value")
	}
	crashInfo, _ := os.Stat(crashPath)
	if crashInfo.Mode().Perm() != 0600 {
		t.Fatalf("crash permissions = %o", crashInfo.Mode().Perm())
	}
}

func TestPrivateStateUnavailableSkipsTmpFallback(t *testing.T) {
	originalDir := bridgePrivateStateDir
	bridgePrivateStateDir = "/dev/null/private-state"
	t.Cleanup(func() { bridgePrivateStateDir = originalDir })
	if path := bridgeStatePath(); path != "" {
		t.Fatalf("private state fell back to %q", path)
	}
	recordBridgePanic("unavailable", errors.New("secret"), []byte("stack"))
}
