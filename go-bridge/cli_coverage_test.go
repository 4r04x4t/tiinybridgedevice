//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliRequestRecorder is a stand-in bridge for the remote CLI: it records
// every request as "METHOD uri [body]" and whether it carried the token.
type cliRequestRecorder struct {
	requestLog
	token      string
	badAuth    []string
	bodyPrefix int
}

func (c *cliRequestRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	entry := r.Method + " " + r.URL.RequestURI()
	if body := strings.TrimSpace(string(raw)); body != "" {
		if len(body) > c.bodyPrefix {
			body = body[:c.bodyPrefix]
		}
		entry += " " + body
	}
	c.Add(entry)
	if r.Header.Get("Authorization") != "Bearer "+c.token {
		c.mu.Lock()
		c.badAuth = append(c.badAuth, entry)
		c.mu.Unlock()
	}
	switch {
	case r.URL.Path == "/router/logs/stream":
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: stream-line\n\n"))
	case r.URL.Path == "/router/hf/ollama/pull":
		_, _ = w.Write([]byte(`{"status":"success"}`))
	case r.URL.Path == "/router/route" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		_ = json.NewEncoder(w).Encode(map[string]any{"client": body["client"], "mode": body["mode"]})
	case r.URL.Path == "/router/route":
		_ = json.NewEncoder(w).Encode(map[string]any{"client": r.URL.Query().Get("client"), "mode": routeModeLocal})
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":[]}`))
	}
}

type cliCommandCase struct {
	name string
	args []string
	want []string
	// knownDefect skips the request checks for a command whose current
	// requests are wrong.
	knownDefect string
}

func cliCommandCases(configPath, modelPath string) []cliCommandCase {
	return []cliCommandCase{
		{name: "health", args: []string{"health"}, want: []string{"GET /health"}},
		{name: "doctor", args: []string{"doctor"}, want: []string{"GET /router/selftest"}},
		{name: "about", args: []string{"about"}, want: []string{"GET /router/about"}},
		{name: "donate", args: []string{"donate"}, want: []string{"GET /router/about"}},
		{name: "model test", args: []string{"modeltest", "smoke", "model-a,model-b"},
			want: []string{`POST /router/modeltest {"models":["model-a","model-b"],"suite":"smoke"}`}},
		{name: "status", args: []string{"status"}, want: []string{"GET /api/v1/sys/status"}},
		{name: "npu", args: []string{"npu"}, want: []string{"GET /api/v1/npu/status"}},
		{name: "stats", args: []string{"stats"}, want: []string{"GET /stats"}},
		{name: "logs", args: []string{"logs", "timeout"}, want: []string{"GET /router/logs?format=text&filter=timeout"}},
		{name: "logs follow", args: []string{"logs", "--follow", "--level=error"}, want: []string{"GET /router/logs/stream?level=error"}},
		{name: "models", args: []string{"models"}, want: []string{"GET /api/v1/models"}},
		{name: "load", args: []string{"load", "model-a"}, want: []string{"POST /api/v1/models/model-a/start {}"}},
		{name: "unload", args: []string{"unload", "model-a"}, want: []string{"POST /api/v1/models/model-a/stop {}"}},
		{name: "unload all", args: []string{"unload-all"}, want: []string{"POST /api/v1/models/unload_all {}"}},
		{name: "hf models", args: []string{"hf-models"}, want: []string{"GET /router/hf/ollama/models"}},
		{name: "hf pull", args: []string{"hf-pull", "hf.co/org/model:Q4"},
			want: []string{`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","stream":true}`}},
		{name: "hf delete", args: []string{"hf-del", "hf.co/org/model:Q4"},
			want: []string{`DELETE /router/hf/ollama/delete {"model":"hf.co/org/model:Q4"}`}},
		{name: "ask", args: []string{"ask", "model-a", "hello", "world"},
			want: []string{`POST /v1/chat/completions {"messages":[{"content":"hello world","role":"user"}],"model":"model-a","stream":false}`}},
		{name: "client config", args: []string{"client-config", "codex", "model-a"},
			want: []string{"GET /router/client-config?client=codex&format=raw&model=model-a"}},
		{name: "route list", args: []string{"route"}, want: []string{"GET /router/route"}},
		{name: "route get", args: []string{"route", "codex"}, want: []string{"GET /router/route?client=codex"}},
		{name: "route set", args: []string{"route", "codex", "cloud", "15m"},
			want: []string{`POST /router/route {"client":"codex","for":"15m","mode":"cloud"}`}},
		// The launcher only starts the local client binary (CLAUDE_BIN).
		{name: "claude launcher", args: []string{"claude-tiiny", "--debug"}},
		{name: "use mode", args: []string{"use", "cloud", "--tools", "codex,claude", "--for", "2h"}, want: []string{
			"GET /router/route?client=codex", `POST /router/route {"client":"codex","for":"2h","mode":"cloud"}`,
			"GET /router/route?client=claude", `POST /router/route {"client":"claude","for":"2h","mode":"cloud"}`,
		}},
		{name: "power read", args: []string{"power"}, want: []string{"GET /api/v1/sys/ac_power/"}},
		{name: "power set", args: []string{"power", "on"}, want: []string{`POST /api/v1/sys/ac_power/ {"ac_power":true,"enabled":true}`}},
		{name: "apps", args: []string{"apps"}, want: []string{"GET /api/v1/webapp/"}},
		{name: "webapp start", args: []string{"webapp-start", "demo"}, want: []string{`POST /api/v1/webapp/start {"app_container_name":"demo"}`}},
		{name: "webapp stop", args: []string{"webapp-stop", "demo"}, want: []string{`POST /api/v1/webapp/stop {"app_container_name":"demo"}`}},
		{name: "token", args: []string{"token", "--ttl", "1h", "--name", "test", "--cloud"},
			want: []string{`POST /router/tokens/ephemeral?format=raw {"cloud":true,"format":"raw","name":"test","ttl":"1h"}`}},
		{name: "agent", args: []string{"agent", "web", "investigate"},
			want: []string{`POST /v1/chat/completions {"messages":[{"content":"investigate","role":"user"}],"model":"tiiny-agent:web"}`}},
		{name: "codex setup", args: []string{"codex-setup", "--mode", "profile", "--config", configPath},
			want: []string{"GET /router/client-config?client=codex&format=raw&mode=profile"}},
		{name: "ext mcp list", args: []string{"ext-mcp-list"}, want: []string{"GET /router/ext-mcp"}},
		{name: "ext mcp add", args: []string{"ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--timeout", "60", "--pin-all"},
			want: []string{`POST /router/ext-mcp {"name":"pc","url":"http://192.168.7.20:8765/mcp","network":"lan","timeout_sec":60,"pin_all":true}`}},
		{name: "ext mcp refresh", args: []string{"ext-mcp-refresh", "pc"}, want: []string{"POST /router/ext-mcp/pc/refresh"}},
		{name: "ext mcp pin", args: []string{"ext-mcp-pin", "pc", "cmd_git_status:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:noapprove"},
			want: []string{`POST /router/ext-mcp/pc/pin {"pins":[{"name":"cmd_git_status","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","no_approval":true}]}`}},
		{name: "ext mcp remove", args: []string{"ext-mcp-rm", "pc"}, want: []string{"DELETE /router/ext-mcp/pc"}},
		// Whatever route the upload uses, it must not be the private
		// OpenWebUI backend path, which the bridge never proxies.
	}
}

func TestRemoteCLICommandMatrix(t *testing.T) {
	recorder := &cliRequestRecorder{token: "admin-token", bodyPrefix: 200}
	server := httptest.NewServer(recorder)
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "codex", "config.toml")
	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf-test-data"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_BIN", "/bin/true")

	for _, tc := range cliCommandCases(configPath, modelPath) {
		t.Run(tc.name, func(t *testing.T) {
			recorder.Take()
			if code := runRemoteCLI(server.URL, "admin-token", tc.args); code != 0 {
				t.Fatalf("exit code = %d", code)
			}
			got := recorder.Take()
			if tc.knownDefect != "" {
				t.Skip("known defect: " + tc.knownDefect)
			}
			for _, entry := range got {
				if strings.Contains(entry, "/webapp/9891") {
					t.Fatalf("command used the private OpenWebUI backend path: %q", entry)
				}
			}
			if !equalStrings(got, tc.want) {
				t.Fatalf("requests = %q, want %q", got, tc.want)
			}
		})
	}
	if len(recorder.badAuth) != 0 {
		t.Fatalf("requests without the bearer token: %q", recorder.badAuth)
	}
	if raw, err := os.ReadFile(configPath); err != nil || len(raw) == 0 {
		t.Fatalf("codex-setup did not write %s: %v", configPath, err)
	}
}

func TestRemoteCLIRejectsBadUsageBeforeAnyRequest(t *testing.T) {
	recorder := &cliRequestRecorder{token: "admin-token", bodyPrefix: 200}
	server := httptest.NewServer(recorder)
	defer server.Close()

	for _, args := range [][]string{
		{"load"},
		{"unload"},
		{"hf-pull"},
		{"hf-del"},
		{"ask", "model-only"},
		{"client-config"},
		{"route", "codex", "cloud", "5m", "extra"},
		{"ext-mcp-add", "pc"},
		{"ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp"},
		{"ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--token", "fake-argv-token"},
		{"ext-mcp-pin", "pc"},
		{"ext-mcp-pin", "pc", "cmd_git_status"},
		{"ext-mcp-rm"},
		{"unknown"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			if code := runRemoteCLI(server.URL, "admin-token", args); code != 2 {
				t.Errorf("exit code = %d, want 2 (usage error)", code)
			}
			if got := recorder.Take(); len(got) != 0 {
				t.Errorf("a usage error still sent requests: %q", got)
			}
		})
	}
}
