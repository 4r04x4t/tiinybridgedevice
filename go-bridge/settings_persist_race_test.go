package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Two settings saved at the same moment (WebUI and Telegram) must both be
// there afterwards, next to what was saved before, in every settings file.
func TestConcurrentSettingsSavesLoseNothing(t *testing.T) {
	for _, mode := range []string{"secrets file", "init script", "local.env"} {
		t.Run(mode, func(t *testing.T) {
			newSettingsBridge(t)
			path, keys := secretsEnvPath, []string{"TIINY_PASSWORD", "TELEGRAM_BOT_TOKEN"}
			first := "TIINY_API_KEY"
			switch mode {
			case "init script":
				path, keys, first = initScriptPath, []string{"TIINY_DEFAULT_MODEL", "TIINY_HELPER_MODEL"}, "TIINY_WEB_TOOLS"
			case "local.env":
				previous := localEnvPath
				localEnvPath = filepath.Join(t.TempDir(), "local.env")
				t.Cleanup(func() { localEnvPath = previous })
				path = localEnvPath
			}
			for round := 0; round < 25; round++ {
				value := strings.Repeat("v", round+1)
				saveSettings(t, map[string]string{first: value})
				var wg sync.WaitGroup
				for _, key := range keys {
					wg.Add(1)
					go func(key string) {
						defer wg.Done()
						saveSettings(t, map[string]string{key: value})
					}(key)
				}
				wg.Wait()
				raw, _ := os.ReadFile(path)
				saved := strings.ReplaceAll(string(raw), `"`, "") + "\n"
				for _, key := range append([]string{first}, keys...) {
					if !strings.Contains(saved, key+"="+value+"\n") {
						t.Fatalf("round %d: %s was lost:\n%s", round, key, raw)
					}
				}
			}
		})
	}
}

func saveSettings(t *testing.T, updates map[string]string) {
	t.Helper()
	if ok, err := persistInitEnvVars(updates); !ok || err != nil {
		t.Errorf("persist = %v, %v", ok, err)
	}
}
