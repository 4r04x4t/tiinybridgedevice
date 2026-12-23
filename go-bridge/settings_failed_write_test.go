//go:build linux

package main

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const savedSecrets = "BRIDGE_AUTH_TOKEN=\"test-admin-token\"\n" +
	"OPENWEBUI_EMAIL=\"owner@example.invalid\"\n" +
	"TIINY_API_KEY=\"placeholder-device-key\"\n"

func writeSavedSecrets(t *testing.T, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(secretsEnvPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretsEnvPath, []byte(savedSecrets), mode); err != nil {
		t.Fatal(err)
	}
}

// inOwnProcess runs the calling test again in a process of its own and reports
// whether this is that process. The limit of withFullDisk holds for every file
// of a process, also for the log of opened files that "go test" checks.
func inOwnProcess(t *testing.T) bool {
	t.Helper()
	const marker = "TIINY_TEST_OWN_PROCESS"
	if os.Getenv(marker) == t.Name() {
		return true
	}
	run := exec.Command(os.Args[0], "-test.count=1", "-test.run=^"+t.Name()+"$")
	run.Env = append(os.Environ(), marker+"="+t.Name())
	out, err := run.CombinedOutput()
	if errors.Is(err, syscall.ENOEXEC) {
		t.Skipf("an emulated test binary cannot start itself: %v", err)
	}
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}

// withFullDisk runs save while no file of this process may grow past limit
// bytes, so a write stops part way as it does on a full router overlay.
func withFullDisk(t *testing.T, limit uint64, save func()) {
	t.Helper()
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Skipf("getrlimit: %v", err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: limit, Max: old.Max}); err != nil {
		t.Skipf("setrlimit: %v", err)
	}
	defer func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old) }()
	save()
}

// A save that fails must leave what was there. Without BRIDGE_AUTH_TOKEN the
// init script refuses a LAN address, and a cut off init script starts nothing.
func TestFailedSettingsSaveKeepsTheOldFiles(t *testing.T) {
	if !inOwnProcess(t) {
		return
	}
	for _, tc := range []struct {
		name, body string
		limit      uint64
		path       *string
		want       string
	}{
		{"secrets file", `{"client_tokens":"laptop=placeholder-client-token"}`, 16, &secretsEnvPath, savedSecrets},
		{"init script", `{"max_output_tokens":256}`, 64, &initScriptPath, settingsInitScript},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newSettingsBridge(t)
			writeSavedSecrets(t, 0600)
			var reply string
			withFullDisk(t, tc.limit, func() {
				reply = serveHandler(bridge.handleRouterSettings, http.MethodPost, "/router/settings", tc.body).Body.String()
			})
			if !strings.Contains(reply, `"persisted":false`) {
				t.Errorf("a failed write was reported as saved: %s", reply)
			}
			if got, err := os.ReadFile(*tc.path); err != nil || string(got) != tc.want {
				t.Fatalf("%d of %d bytes left: %q (%v)", len(got), len(tc.want), got, err)
			}
		})
	}
}

// A secrets file that exists but cannot be read is not an empty one: writing
// over it would leave only the key that is being saved.
func TestUnreadableSecretsFileIsNotReplaced(t *testing.T) {
	save := func(t *testing.T) {
		t.Helper()
		if err := persistSecretsEnvFile(map[string]string{"TIINY_API_KEY": "new"}); err == nil {
			t.Error("the save reported success")
		}
	}
	t.Run("no read permission", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads every file")
		}
		newSettingsBridge(t)
		writeSavedSecrets(t, 0200)
		save(t)
		_ = os.Chmod(secretsEnvPath, 0600)
		if got, err := os.ReadFile(secretsEnvPath); err != nil || string(got) != savedSecrets {
			t.Fatalf("secrets file = %q, %v", got, err)
		}
	})
	t.Run("broken link", func(t *testing.T) {
		newSettingsBridge(t)
		writeSavedSecrets(t, 0600)
		_ = os.Remove(secretsEnvPath)
		if err := os.Symlink(filepath.Base(secretsEnvPath), secretsEnvPath); err != nil {
			t.Fatal(err)
		}
		save(t)
		if info, err := os.Lstat(secretsEnvPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the link was replaced: %v, %v", info, err)
		}
	})
}

// The files are replaced, not rewritten, and must keep the owner's mode.
func TestSettingsSaveKeepsTheFileModes(t *testing.T) {
	newSettingsBridge(t)
	writeSavedSecrets(t, 0600)
	for path, mode := range map[string]os.FileMode{secretsEnvPath: 0640, initScriptPath: 0750} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := persistInitEnvVars(map[string]string{"TIINY_API_KEY": "new", "TIINY_WEB_TOOLS": "false"}); !ok || err != nil {
		t.Fatalf("persist = %v, %v", ok, err)
	}
	for path, mode := range map[string]os.FileMode{secretsEnvPath: 0640, initScriptPath: 0750} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Errorf("%s: mode %v, want %v", filepath.Base(path), got, mode)
		}
	}
}
