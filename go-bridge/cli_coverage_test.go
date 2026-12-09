package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoteCLICommandMatrix(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/router/logs/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: stream-line\n\n"))
			return
		case "/router/route":
			if r.Method == http.MethodPost {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"client": body["client"],
					"mode":   body["mode"],
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client": r.URL.Query().Get("client"),
				"mode":   routeModeLocal,
			})
			return
		default:
			_, _ = io.Copy(io.Discard, r.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":[]}`))
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "codex", "config.toml")
	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf-test-data"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_BIN", "/bin/true")

	commands := []struct {
		name string
		args []string
	}{
		{"health", []string{"health"}},
		{"doctor", []string{"doctor"}},
		{"about", []string{"about"}},
		{"donate", []string{"donate"}},
		{"model test", []string{"modeltest", "smoke", "model-a,model-b"}},
		{"status", []string{"status"}},
		{"npu", []string{"npu"}},
		{"stats", []string{"stats"}},
		{"logs", []string{"logs", "timeout"}},
		{"logs follow", []string{"logs", "--follow", "--level=error"}},
		{"models", []string{"models"}},
		{"load", []string{"load", "model-a"}},
		{"unload", []string{"unload", "model-a"}},
		{"unload all", []string{"unload-all"}},
		{"hf models", []string{"hf-models"}},
		{"hf pull", []string{"hf-pull", "hf.co/org/model:Q4"}},
		{"hf delete", []string{"hf-del", "hf.co/org/model:Q4"}},
		{"ask", []string{"ask", "model-a", "hello", "world"}},
		{"client config", []string{"client-config", "codex", "model-a"}},
		{"route list", []string{"route"}},
		{"route get", []string{"route", "codex"}},
		{"route set", []string{"route", "codex", "cloud", "15m"}},
		{"claude launcher", []string{"claude-tiiny", "--debug"}},
		{"use mode", []string{"use", "cloud", "--tools", "codex,claude", "--for", "2h"}},
		{"power read", []string{"power"}},
		{"power set", []string{"power", "on"}},
		{"apps", []string{"apps"}},
		{"webapp start", []string{"webapp-start", "demo"}},
		{"webapp stop", []string{"webapp-stop", "demo"}},
		{"token", []string{"token", "--ttl", "1h", "--name", "test", "--cloud"}},
		{"agent", []string{"agent", "web", "investigate"}},
		{"codex setup", []string{"codex-setup", "--mode", "profile", "--config", configPath}},
		{"hf upload", []string{"hf-upload", modelPath, "hf.co/org/model:Q4"}},
	}
	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			if code := runRemoteCLI(server.URL, "admin-token", command.args); code != 0 {
				t.Fatalf("exit code = %d", code)
			}
		})
	}

	for _, args := range [][]string{
		{"load"},
		{"unload"},
		{"hf-pull"},
		{"hf-del"},
		{"ask", "model-only"},
		{"client-config"},
		{"route", "codex", "cloud", "5m", "extra"},
		{"unknown"},
	} {
		if code := runRemoteCLI(server.URL, "admin-token", args); code == 0 {
			t.Fatalf("invalid command %q succeeded", args)
		}
	}
}
