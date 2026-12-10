//go:build !mips && !mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The placeholder is built from pieces so it never looks like a real key.
var testRunnerToken = strings.Repeat("runner-test-token-", 3)

type runnerTestEnv struct {
	home, work, stubs, tokenFile string
}

// newRunnerTestEnv gives the test its own $HOME, project dir, token file and
// a stub "go" program, and points the OpenWrt marker at a missing file.
func newRunnerTestEnv(t *testing.T) runnerTestEnv {
	t.Helper()
	root := t.TempDir()
	env := runnerTestEnv{
		home:  filepath.Join(root, "home"),
		work:  filepath.Join(root, "home", "proj"),
		stubs: filepath.Join(root, "bin"),
	}
	for _, dir := range []string{env.work, env.stubs} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env.tokenFile = filepath.Join(env.home, "runner.token")
	if err := os.WriteFile(env.tokenFile, []byte(testRunnerToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", env.home)
	t.Setenv(runnerTokenEnv, "")
	old := runnerOpenWrtReleasePath
	runnerOpenWrtReleasePath = filepath.Join(root, "no-openwrt_release")
	t.Cleanup(func() { runnerOpenWrtReleasePath = old })
	writeStubProgram(t, env.stubs, "go", "echo go-stub")
	useRunnerStubs(t, env.stubs)
	return env
}

func (e runnerTestEnv) config() runnerConfig {
	return runnerConfig{
		Listen:    "10.9.8.7:9895",
		AllowFrom: []string{"10.9.8.1"},
		TokenFile: e.tokenFile,
		Dir:       e.work,
		EnvAllow:  []string{"PATH"},
		Commands: []runnerCommand{
			{ID: "go_test", Argv: []string{"go", "test", "./..."}, TimeoutSec: 300},
			{ID: "go_version", Argv: []string{"go", "version"}, Safe: true},
		},
	}
}

func TestRunnerAcceptsAValidSetup(t *testing.T) {
	env := newRunnerTestEnv(t)
	setup, err := prepareRunner(env.config(), "tty")
	if err != nil {
		t.Fatalf("prepareRunner: %v", err)
	}
	wantDir, _ := filepath.EvalSymlinks(env.work)
	if setup.dir != wantDir || string(setup.token) != testRunnerToken || setup.listen.String() != "10.9.8.7:9895" {
		t.Fatalf("setup = dir %q listen %v, want %q and the trimmed token", setup.dir, setup.listen, wantDir)
	}
	if got := setup.commands[0]; got.path != filepath.Join(env.stubs, "go") || got.TimeoutSec != 300 {
		t.Fatalf("command = %+v, want argv[0] resolved and the timeout kept", got)
	}
	if got := setup.commands[1].TimeoutSec; got != defaultRunnerTimeoutSec {
		t.Fatalf("default timeout = %d, want %d", got, defaultRunnerTimeoutSec)
	}
}

func TestRunnerTokenMayComeFromTheEnvironment(t *testing.T) {
	env := newRunnerTestEnv(t)
	cfg := env.config()
	cfg.TokenFile = ""
	t.Setenv(runnerTokenEnv, testRunnerToken)
	if _, err := prepareRunner(cfg, "deny"); err != nil {
		t.Fatalf("prepareRunner with the token in %s: %v", runnerTokenEnv, err)
	}
}

func TestRunnerRefusesUnsafeStartups(t *testing.T) {
	cases := []struct {
		name    string
		approve string
		mutate  func(t *testing.T, env runnerTestEnv, cfg *runnerConfig)
		want    string
	}{
		{"no token", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.TokenFile = "" }, "token"},
		{"short token", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			writeRunnerFile(t, e.tokenFile, "short-token", 0600)
		}, "at least 32"},
		{"group-readable token", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			writeRunnerFile(t, e.tokenFile, testRunnerToken, 0640)
		}, "group or others"},
		{"ipv4 wildcard", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = "0.0.0.0:9895" }, "wildcard"},
		{"ipv6 wildcard", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = "[::]:9895" }, "wildcard"},
		{"empty host", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = ":9895" }, "literal IP"},
		{"host name", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = "pc.lan:9895" }, "literal IP"},
		{"lan without allow_from", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.AllowFrom = nil }, "allow_from"},
		{"bad allow_from", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.AllowFrom = []string{"10.9.8.0/24"} }, "allow_from"},
		{"port 9891", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = "127.0.0.1:9891" }, "9891"},
		{"port 0", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Listen = "127.0.0.1:0" }, "port"},
		{"openwrt", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			writeRunnerFile(t, runnerOpenWrtReleasePath, "DISTRIB_ID='OpenWrt'", 0644)
		}, "router"},
		{"dir is root", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Dir = "/" }, "dir"},
		{"dir is home", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Dir = e.home }, "dir"},
		{"dir is a symlink to home", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			link := filepath.Join(e.work, "home-link")
			if err := os.Symlink(e.home, link); err != nil {
				t.Fatal(err)
			}
			c.Dir = link
		}, "dir"},
		{"dir missing", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Dir = filepath.Join(e.work, "nope") }, "dir"},
		{"dir empty", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Dir = "" }, "dir"},
		{"argv0 missing", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands[0].Argv = []string{"cargo", "test"} }, "cargo"},
		{"no commands", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands = nil }, "command"},
		{"bad id", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands[0].ID = "Go-Test" }, "id"},
		{"duplicate id", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands[1].ID = "go_test" }, "duplicate"},
		{"empty argv", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands[0].Argv = nil }, "argv"},
		{"long argument", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			c.Commands[0].Argv = []string{"go", strings.Repeat("x", 513)}
		}, "argv"},
		{"too many arguments", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			c.Commands[0].Argv = append([]string{"go"}, make([]string, 32)...)
		}, "argv"},
		{"timeout too long", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.Commands[0].TimeoutSec = 601 }, "timeout"},
		{"too many commands", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {
			for i := 0; i < 16; i++ {
				c.Commands = append(c.Commands, runnerCommand{ID: "c" + strings.Repeat("x", i), Argv: []string{"go"}})
			}
		}, "commands"},
		{"bad env name", "tty", func(t *testing.T, e runnerTestEnv, c *runnerConfig) { c.EnvAllow = []string{"PATH=/tmp"} }, "env_allow"},
		{"bad approve mode", "always", func(t *testing.T, e runnerTestEnv, c *runnerConfig) {}, "approve"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newRunnerTestEnv(t)
			cfg := env.config()
			tc.mutate(t, env, &cfg)
			_, err := prepareRunner(cfg, tc.approve)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a refusal that mentions %q", err, tc.want)
			}
		})
	}
}

func writeRunnerFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerConfigFileChecks(t *testing.T) {
	env := newRunnerTestEnv(t)
	good := `{"listen":"10.9.8.7:9895","allow_from":["10.9.8.1"],"token_file":"~/runner.token","dir":"~/proj",` +
		`"env_allow":["PATH"],"commands":[{"id":"go_test","argv":["go","test","./..."],"timeout_sec":300}]}`
	path := filepath.Join(env.home, "runner.json")
	writeRunnerFile(t, path, good, 0600)
	cfg, err := readRunnerConfig(path)
	if err != nil {
		t.Fatalf("readRunnerConfig: %v", err)
	}
	if _, err := prepareRunner(cfg, "tty"); err != nil {
		t.Fatalf("a good config file was refused: %v", err)
	}

	writeRunnerFile(t, path, good, 0602)
	if _, err := readRunnerConfig(path); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("world-writable config: err = %v", err)
	}
	unsafeTarget := filepath.Join(env.home, "unsafe.json")
	writeRunnerFile(t, unsafeTarget, good, 0620)
	link := filepath.Join(env.home, "link.json")
	if err := os.Symlink(unsafeTarget, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readRunnerConfig(link); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("symlink to a group-writable config: err = %v", err)
	}
	writeRunnerFile(t, path, good[:len(good)-1]+`,"pad":"`+strings.Repeat("x", maxRunnerConfigBytes)+`"}`, 0600)
	if _, err := readRunnerConfig(path); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversize config: err = %v", err)
	}
	writeRunnerFile(t, path, good[:len(good)-1]+`,"shell":true}`, 0600)
	if _, err := readRunnerConfig(path); err == nil {
		t.Fatal("a config with an unknown field was accepted")
	}
	if _, err := readRunnerConfig(filepath.Join(env.home, "missing.json")); err == nil {
		t.Fatal("a missing config was accepted")
	}
}
