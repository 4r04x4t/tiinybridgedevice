package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localWrapperEnv starts scripts/tiiny-bridge-local with a stand-in for the
// bridge binary and returns the variables it was given.
func localWrapperEnv(t *testing.T, keys ...string) []string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bridge")
	script := "#!/bin/sh\n"
	for _, key := range keys {
		script += `printf '%s\n' "$` + key + "\"\n"
	}
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("sh", filepath.Join("..", "scripts", "tiiny-bridge-local"), "--mock-model")
	run.Env = append(os.Environ(), "TIINY_BRIDGE_LOCAL_BIN="+bin, "XDG_CONFIG_HOME="+filepath.Dir(filepath.Dir(localEnvPath)))
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("wrapper: %v\n%s", err, out)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// systemdEnvValue reads one KEY=value line as systemd does for
// EnvironmentFile= (systemd.exec(5)): a quote opens only at the start of a
// value and may span lines, a backslash escapes, in double quotes only the
// characters "\$` and backtick.
func systemdEnvValue(t *testing.T, line string) string {
	t.Helper()
	_, s, _ := strings.Cut(line, "=")
	s = strings.Trim(s, " \t")
	quote := byte(0)
	if s != "" && (s[0] == '"' || s[0] == '\'') {
		quote, s = s[0], s[1:]
	}
	var value strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case quote != 0 && s[i] == quote:
			return value.String()
		case s[i] == '\\' && quote != '\'' && i+1 < len(s):
			i++
			if quote == '"' && !strings.ContainsRune("\"\\$`", rune(s[i])) {
				value.WriteByte('\\')
			}
			value.WriteByte(s[i])
		case s[i] == '\\' && quote == 0: // joins the next line
		default:
			value.WriteByte(s[i])
		}
	}
	if quote != 0 {
		t.Errorf("systemd reads the lines after this one as part of the value: %s", line)
	}
	return value.String()
}

func useLocalEnv(t *testing.T, content string) {
	t.Helper()
	previous := localEnvPath
	localEnvPath = filepath.Join(t.TempDir(), "tiiny-bridge", "local.env")
	t.Cleanup(func() { localEnvPath = previous })
	if err := os.MkdirAll(filepath.Dir(localEnvPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localEnvPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// A value saved in local mode must be the same one after the restart,
// whether the wrapper or the systemd user service starts the bridge.
func TestLocalEnvKeepsShellCharacters(t *testing.T) {
	for _, value := range shellSpecialValues {
		t.Run(value, func(t *testing.T) {
			useLocalEnv(t, "# mine\nTIINY_PASSWORD=old\n")
			for _, updates := range []map[string]string{{"TIINY_PASSWORD": value}, {"TIINY_WEB_TOOLS": "true"}} {
				if ok, err := persistInitEnvVars(updates); !ok || err != nil {
					t.Fatalf("persist = %v, %v", ok, err)
				}
			}
			if got := localWrapperEnv(t, "TIINY_PASSWORD", "TIINY_WEB_TOOLS"); len(got) != 2 || got[0] != value || got[1] != "true" {
				t.Errorf("wrapper: %q, want %q and true", got, value)
			}
			raw, err := os.ReadFile(localEnvPath)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(string(raw), "\n")
			if got := systemdEnvValue(t, lines[1]); got != value {
				t.Errorf("systemd: %q, want %q", got, value)
			}
		})
	}
}

// Lines written by an older bridge or by hand still load.
func TestLocalWrapperReadsOlderLines(t *testing.T) {
	useLocalEnv(t, "BRIDGE_LISTEN=\"127.0.0.1:12000\"\nTIINY_DEFAULT_MODEL='tis4season\nTIINY_API_KEY=a=b \"c\" d\nTIINY_LANG=\n")
	want := []string{"127.0.0.1:12000", "'tis4season", `a=b "c" d`, ""}
	if got := localWrapperEnv(t, "BRIDGE_LISTEN", "TIINY_DEFAULT_MODEL", "TIINY_API_KEY", "TIINY_LANG"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrapper: %q, want %q", got, want)
	}
	run := exec.Command("sh", filepath.Join("..", "scripts", "tiiny-bridge-local"), "url")
	run.Env = append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Dir(filepath.Dir(localEnvPath)))
	if out, err := run.CombinedOutput(); err != nil || string(out) != "http://127.0.0.1:12000/\n" {
		t.Errorf("url = %q, %v", out, err)
	}
}
