package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// localEnvPath is the settings file of the one-computer tiiny-bridge-local
// build. It is empty on the router, where settings live in the init script and
// the secrets file under /etc. Tests replace it.
var localEnvPath = detectLocalEnvPath()

// detectLocalEnvPath reports the local.env path when the bridge runs as
// tiiny-bridge-local, else an empty string. TIINY_LOCAL_ENV overrides it so
// tests and custom launchers can point at another file.
func detectLocalEnvPath() string {
	if p := strings.TrimSpace(os.Getenv("TIINY_LOCAL_ENV")); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != "tiiny-bridge-local" {
		return ""
	}
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "tiiny-bridge", "local.env")
}

func isEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r == '_' || (r >= 'A' && r <= 'Z'):
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// localEnvValue encodes v for local.env, which scripts/tiiny-bridge-local and
// systemd (EnvironmentFile=) read. Without quotes systemd takes a backslash
// for an escape and a quote at the start for one that may close lines later;
// any other value is the same to both and stays plain.
func localEnvValue(v string) string {
	v = strings.TrimSpace(v)
	if strings.Contains(v, `\`) || strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'") {
		return quoteEnvValue(v)
	}
	return v
}

// rewriteLocalEnvFile updates KEY=value lines in local.env and keeps every
// other line, including comments and blank lines.
func rewriteLocalEnvFile(updates map[string]string, remove []string) error {
	settingsFileMu.Lock()
	defer settingsFileMu.Unlock()
	removeSet := make(map[string]bool, len(remove))
	for _, k := range remove {
		removeSet[k] = true
	}
	var lines []string
	raw, err := os.ReadFile(localEnvPath)
	switch {
	case err == nil:
		if s := strings.TrimRight(string(raw), "\n"); s != "" {
			lines = strings.Split(s, "\n")
		}
	case !os.IsNotExist(err):
		return err
	}
	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, ln := range lines {
		key, _, hasEq := strings.Cut(ln, "=")
		if hasEq && isEnvKey(key) {
			if removeSet[key] {
				continue
			}
			if v, set := updates[key]; set {
				if !seen[key] {
					out = append(out, key+"="+localEnvValue(v))
					seen[key] = true
				}
				continue
			}
		}
		out = append(out, ln)
	}
	keys := make([]string, 0, len(updates))
	for k := range updates {
		if !seen[k] && !removeSet[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+localEnvValue(updates[k]))
	}
	return writeFileAtomic(localEnvPath, []byte(strings.Join(out, "\n")+"\n"), 0600)
}
