package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var panicCount atomic.Int64
var bridgePrivateStateDir = "/etc/tiiny-bridge/state"

// applyStateDirEnv points the private state directory at TIINY_STATE_DIR when
// set. A user service on a Linux PC cannot write /etc, so the local installer
// keeps state under the user's home.
func applyStateDirEnv() {
	dir := strings.TrimSpace(os.Getenv("TIINY_STATE_DIR"))
	if dir == "" {
		return
	}
	bridgePrivateStateDir = dir
	openWebUICredDir = dir
	agentJobsDir = filepath.Join(dir, "jobs")
}

func init() { applyStateDirEnv() }

func recordBridgePanic(name string, recovered any, stack []byte) {
	panicCount.Add(1)
	_ = writePrivateStateAtomic("tiiny-bridge-crash.log", []byte(fmt.Sprintf(
		"%s [%s] panic recovered\n%s\n",
		time.Now().UTC().Format(time.RFC3339),
		name,
		string(stack),
	)))
}

func ensurePrivateStateDir() (string, error) {
	dir := bridgePrivateStateDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("private state path is not a directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func writePrivateStateAtomic(name string, data []byte) error {
	dir, err := ensurePrivateStateDir()
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, name), data, 0600)
}
