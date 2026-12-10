package main

import (
	"strings"
	"sync"
	"testing"
)

// By default routerExec goes through systemCommand, which TestMain replaces
// for the whole run (see testmain_test.go and system_command_test.go): no
// test can start a real host program. The recorder below is for tests that
// need scripted answers from uci, wifi, wg and the like.

// routerExecRecorder replaces routerExec with a scripted fake.
type routerExecRecorder struct {
	mu    sync.Mutex
	calls []string
	// reply returns the output and error for one command line.
	reply func(line string) ([]byte, error)
}

func (rec *routerExecRecorder) run(name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	rec.mu.Lock()
	rec.calls = append(rec.calls, line)
	reply := rec.reply
	rec.mu.Unlock()
	if reply == nil {
		return nil, nil
	}
	return reply(line)
}

func (rec *routerExecRecorder) lines() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.calls...)
}

func (rec *routerExecRecorder) ran(prefix string) bool {
	for _, line := range rec.lines() {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func stubRouterExec(t *testing.T, reply func(line string) ([]byte, error)) *routerExecRecorder {
	t.Helper()
	rec := &routerExecRecorder{reply: reply}
	previous := routerExec
	routerExec = rec.run
	t.Cleanup(func() { routerExec = previous })
	return rec
}

func init() {
	// Nothing below /dev/null can be created, so a test that forgets to
	// redirect the WireGuard directory cannot write keys into /etc.
	wireGuardDir = "/dev/null/wireguard-disabled-in-tests"
}

const testWGPrivateKey = "cHJpdmF0ZS1rZXktcGxhY2Vob2xkZXItMDAwMDAwMDA="
const testWGPublicKey = "cHVibGljLWtleS1wbGFjZWhvbGRlci0wMDAwMDAwMDA="

// stubWireGuard makes the VPN handler believe wg and uci are installed and
// routes every command to the returned recorder.
func stubWireGuard(t *testing.T, reply func(line string) ([]byte, error)) *routerExecRecorder {
	t.Helper()
	previousDir, previousKeys, previousHas := wireGuardDir, wgKeyPair, routerHasCommand
	wireGuardDir = t.TempDir()
	wgKeyPair = func() (string, string, error) { return testWGPrivateKey, testWGPublicKey, nil }
	routerHasCommand = func(string) bool { return true }
	t.Cleanup(func() { wireGuardDir, wgKeyPair, routerHasCommand = previousDir, previousKeys, previousHas })
	return stubRouterExec(t, reply)
}
