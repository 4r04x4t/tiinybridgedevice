//go:build !mips && !mipsle

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Limits of the runner config. Each refusal stops the start with exit 2;
// there is no flag that skips one.
const (
	maxRunnerConfigBytes = 16 * 1024
	maxRunnerTokenBytes  = 4096
	minRunnerTokenBytes  = 32
	maxRunnerCommands    = 16
	maxRunnerArgv        = 32
	maxRunnerArgBytes    = 512
	maxRunnerTimeoutSec  = 600
	maxRunnerListItems   = 32
	runnerTokenEnv       = "TIINY_RUNNER_TOKEN"
)

var (
	runnerIDPattern      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	runnerEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	runnerApproveModes   = map[string]bool{"tty": true, "deny": true, "bridge": true}
)

// runnerOpenWrtReleasePath marks an OpenWrt system. The runner refuses to
// start there, so even a non-MIPS router never runs commands for a client.
var runnerOpenWrtReleasePath = "/etc/openwrt_release"

// runnerConfig is runner.json on the PC (0600, at most 16 KiB).
type runnerConfig struct {
	Listen    string          `json:"listen"`
	AllowFrom []string        `json:"allow_from"`
	TokenFile string          `json:"token_file"`
	Dir       string          `json:"dir"`
	EnvAllow  []string        `json:"env_allow"`
	Commands  []runnerCommand `json:"commands"`
}

// runnerSetup is a config that passed every start check.
type runnerSetup struct {
	listen    netip.AddrPort
	allowFrom []netip.Addr
	token     []byte
	dir       string
	envAllow  []string
	commands  []runnerCommand
	approve   string
}

// readRunnerConfig reads the config file. A group- or world-writable file
// (also behind a symlink), an oversize file or an unknown field is refused.
func readRunnerConfig(path string) (runnerConfig, error) {
	var cfg runnerConfig
	raw, err := readPrivateRunnerFile(expandRunnerHome(path), maxRunnerConfigBytes, 0022)
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// readPrivateRunnerFile reads a regular file of at most limit bytes whose
// permission bits share nothing with forbidden. os.Stat follows a symlink,
// so the file the link points to is what gets checked.
func readPrivateRunnerFile(path string, limit int64, forbidden os.FileMode) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	switch {
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a regular file", path)
	case info.Mode().Perm()&forbidden&0022 != 0:
		return nil, fmt.Errorf("%s is group- or world-writable", path)
	case info.Mode().Perm()&forbidden != 0:
		return nil, fmt.Errorf("%s is readable by group or others (chmod 600 it)", path)
	case info.Size() > limit:
		return nil, fmt.Errorf("%s is too large (over %d bytes)", path, limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = fmt.Errorf("%s is too large (over %d bytes)", path, limit)
	}
	return raw, err
}

func expandRunnerHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// prepareRunner runs every start check and resolves the dir and argv[0]s.
func prepareRunner(cfg runnerConfig, approve string) (*runnerSetup, error) {
	if _, err := os.Stat(runnerOpenWrtReleasePath); err == nil {
		return nil, errors.New("this looks like an OpenWrt router (" + runnerOpenWrtReleasePath + "); the runner never runs on the router")
	}
	if !runnerApproveModes[approve] {
		return nil, fmt.Errorf("--approve must be tty, deny or bridge, not %q", approve)
	}
	setup := &runnerSetup{approve: approve}
	steps := []func(runnerConfig, *runnerSetup) error{
		checkRunnerListen, checkRunnerToken, checkRunnerDir, checkRunnerEnvAllow, checkRunnerCommands,
	}
	for _, step := range steps {
		if err := step(cfg, setup); err != nil {
			return nil, err
		}
	}
	return setup, nil
}

func checkRunnerListen(cfg runnerConfig, setup *runnerSetup) error {
	listen, err := netip.ParseAddrPort(strings.TrimSpace(cfg.Listen))
	switch {
	case err != nil:
		return fmt.Errorf("listen %q must be a literal IP:port such as 192.168.1.50:9895", cfg.Listen)
	case listen.Addr().IsUnspecified():
		return fmt.Errorf("listen %q is a wildcard address; name the one LAN IP of this PC", cfg.Listen)
	case listen.Port() == 0:
		return fmt.Errorf("listen %q needs a port", cfg.Listen)
	case isOpenWebUIBackendPort(strconv.Itoa(int(listen.Port()))):
		return fmt.Errorf("listen port 9891 is reserved")
	}
	if len(cfg.AllowFrom) > maxRunnerListItems {
		return fmt.Errorf("allow_from has more than %d entries", maxRunnerListItems)
	}
	for _, raw := range cfg.AllowFrom {
		addr, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("allow_from entry %q must be a literal IP address", raw)
		}
		setup.allowFrom = append(setup.allowFrom, addr.Unmap())
	}
	if len(setup.allowFrom) == 0 && !listen.Addr().IsLoopback() {
		return fmt.Errorf("listen %s is not loopback, so allow_from must name the bridge's IP", listen)
	}
	setup.listen = netip.AddrPortFrom(listen.Addr().Unmap(), listen.Port())
	return nil
}

// checkRunnerToken reads the token from token_file, or else from
// TIINY_RUNNER_TOKEN. The file must not be readable by anyone but its owner.
func checkRunnerToken(cfg runnerConfig, setup *runnerSetup) error {
	token := os.Getenv(runnerTokenEnv)
	if cfg.TokenFile != "" {
		raw, err := readPrivateRunnerFile(expandRunnerHome(cfg.TokenFile), maxRunnerTokenBytes, 0077)
		if err != nil {
			return fmt.Errorf("token_file: %w", err)
		}
		token = string(raw)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("no token: set token_file (or --token-file) or %s", runnerTokenEnv)
	}
	if len(token) < minRunnerTokenBytes {
		return fmt.Errorf("the token must be at least %d bytes", minRunnerTokenBytes)
	}
	setup.token = []byte(token)
	return nil
}

// checkRunnerDir resolves the jail dir through every symlink. It must exist
// and must not be /, $HOME or a parent of $HOME.
func checkRunnerDir(cfg runnerConfig, setup *runnerSetup) error {
	if strings.TrimSpace(cfg.Dir) == "" {
		return errors.New("dir is not set")
	}
	dir, err := filepath.Abs(expandRunnerHome(cfg.Dir))
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return fmt.Errorf("dir %q: %w", cfg.Dir, err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("dir %q is not a directory", cfg.Dir)
	}
	home := runnerHomeDir()
	if dir == "/" || (home != "" && (home == dir || strings.HasPrefix(home, dir+"/"))) {
		return fmt.Errorf("dir %q resolves to %s, which is /, $HOME or a parent of it; name a project directory", cfg.Dir, dir)
	}
	setup.dir = dir
	return nil
}

func runnerHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		return resolved
	}
	return filepath.Clean(home)
}

func checkRunnerEnvAllow(cfg runnerConfig, setup *runnerSetup) error {
	if len(cfg.EnvAllow) > maxRunnerListItems {
		return fmt.Errorf("env_allow has more than %d entries", maxRunnerListItems)
	}
	for _, name := range cfg.EnvAllow {
		if !runnerEnvNamePattern.MatchString(name) {
			return fmt.Errorf("env_allow entry %q is not a variable name", name)
		}
		if name == runnerTokenEnv {
			// A command (go test runs repository code) must never see the token.
			return fmt.Errorf("env_allow must not name %s", runnerTokenEnv)
		}
	}
	setup.envAllow = append([]string(nil), cfg.EnvAllow...)
	return nil
}

func checkRunnerCommands(cfg runnerConfig, setup *runnerSetup) error {
	if len(cfg.Commands) == 0 || len(cfg.Commands) > maxRunnerCommands {
		return fmt.Errorf("commands must list 1 to %d commands", maxRunnerCommands)
	}
	seen := map[string]bool{}
	for _, cmd := range cfg.Commands {
		if seen[cmd.ID] {
			return fmt.Errorf("duplicate command id %q", cmd.ID)
		}
		seen[cmd.ID] = true
		resolved, err := resolveRunnerCommand(cmd, setup.dir)
		if err != nil {
			return err
		}
		setup.commands = append(setup.commands, resolved)
	}
	return nil
}

// resolveRunnerCommand checks one command and resolves argv[0] once. A
// relative path with a slash is taken relative to the jail dir.
func resolveRunnerCommand(cmd runnerCommand, dir string) (runnerCommand, error) {
	if !runnerIDPattern.MatchString(cmd.ID) {
		return cmd, fmt.Errorf("command id %q must match %s", cmd.ID, runnerIDPattern)
	}
	if err := checkRunnerArgv(cmd.Argv); err != nil {
		return cmd, fmt.Errorf("command %s: %w", cmd.ID, err)
	}
	if cmd.TimeoutSec < 0 || cmd.TimeoutSec > maxRunnerTimeoutSec {
		return cmd, fmt.Errorf("command %s: timeout_sec must be 1 to %d", cmd.ID, maxRunnerTimeoutSec)
	}
	if cmd.TimeoutSec == 0 {
		cmd.TimeoutSec = defaultRunnerTimeoutSec
	}
	program := cmd.Argv[0]
	if strings.Contains(program, "/") && !filepath.IsAbs(program) {
		program = filepath.Join(dir, program)
	}
	path, err := systemLookPath(program)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		return cmd, fmt.Errorf("command %s: %s not found: %v", cmd.ID, cmd.Argv[0], err)
	}
	cmd.Argv = append([]string(nil), cmd.Argv...)
	cmd.path = path
	return cmd, nil
}

func checkRunnerArgv(argv []string) error {
	if len(argv) == 0 || len(argv) > maxRunnerArgv || argv[0] == "" {
		return fmt.Errorf("argv must hold 1 to %d elements and start with a program", maxRunnerArgv)
	}
	for _, arg := range argv {
		if len(arg) > maxRunnerArgBytes || strings.IndexByte(arg, 0) >= 0 {
			return fmt.Errorf("argv elements must be at most %d bytes without NUL", maxRunnerArgBytes)
		}
	}
	return nil
}
