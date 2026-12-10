package main

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// harmlessCommands only read system state. Every other command a handler
// tries to run during the tests is refused, so a test run can never change
// the network, Wi-Fi, WireGuard, flash or service state of the machine it
// runs on, not even as root on a router.
var harmlessCommands = map[string]bool{"uname": true, "uptime": true, "free": true, "df": true, "ip": true}

func init() {
	routerExec = func(name string, args ...string) ([]byte, error) {
		if !harmlessCommands[name] {
			return nil, fmt.Errorf("command %q is disabled in tests", name)
		}
		return exec.Command(name, args...).CombinedOutput()
	}
}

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
