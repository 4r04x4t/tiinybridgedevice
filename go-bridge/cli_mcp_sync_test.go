//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const mcpSyncTestToken = "fake-sync-tok"

// newMCPSyncFakeBridge answers /health like a tiiny-bridge and accepts an MCP
// initialize only with the given token.
func newMCPSyncFakeBridge(t *testing.T, token string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed := r.Header.Get("Authorization") == "Bearer "+token
		switch r.URL.Path {
		case "/health":
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "repo_url": projectRepoURL})
		case "/mcp":
			if !authed {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"tiiny-bridge"}}}`))
		case "/router/client-config":
			if !authed {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte("client=" + r.URL.Query().Get("client") + " url=http://" + r.Host + "/mcp token=" + token))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// useMCPSyncTestEnv isolates HOME and the config dir, puts a stub claude on
// the systemCommand seam and replaces the built-in candidates.
func useMCPSyncTestEnv(t *testing.T, builtins ...string) (*systemCommandLog, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	stubs := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubs, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := useStubPrograms(t, stubs)
	saved := mcpSyncBuiltinCandidates
	mcpSyncBuiltinCandidates = nil
	for _, u := range builtins {
		mcpSyncBuiltinCandidates = append(mcpSyncBuiltinCandidates, mcpSyncCandidate{URL: u, Kind: "router"})
	}
	t.Cleanup(func() { mcpSyncBuiltinCandidates = saved })
	return log, home
}

const mcpSyncDeadURL = "http://127.0.0.1:1"

func TestMCPSyncCandidateOrder(t *testing.T) {
	state := mcpSyncState{LastURL: "http://10.0.0.5:11435/", ExtraCandidates: []string{"http://100.70.1.2:11435", "http://10.0.0.5:11435"}}
	got := mcpSyncCandidates("http://192.0.2.7:11435", "http://127.0.0.1:11435", state)
	var urls []string
	for _, c := range got {
		urls = append(urls, c.URL+"="+c.Kind)
	}
	want := "http://192.0.2.7:11435=router|http://127.0.0.1:11435=this PC|http://tiiny-bridge.local:11435=router|" +
		"http://192.168.1.1:11435=router|http://10.0.0.5:11435=router|http://100.70.1.2:11435=VPN"
	if strings.Join(urls, "|") != want {
		t.Fatalf("candidates = %q\nwant %q", strings.Join(urls, "|"), want)
	}
}

func TestMCPSyncUpdatesClaudeOnlyWhenChanged(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	log, home := useMCPSyncTestEnv(t, mcpSyncDeadURL, bridge.URL)
	code, out, errOut := captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, nil) })
	if code != 0 || !strings.Contains(out, bridge.URL) || !strings.Contains(out, "updated") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	calls := strings.Join(log.Calls(), "\n")
	if !strings.Contains(calls, "mcp remove tiiny -s user") ||
		!strings.Contains(calls, "mcp add --transport http --scope user tiiny "+bridge.URL+"/mcp --header Authorization: Bearer "+mcpSyncTestToken) {
		t.Fatalf("claude calls = %q", calls)
	}
	if strings.Contains(out+errOut, mcpSyncTestToken) {
		t.Fatal("the token was printed")
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".config", "tiiny-bridge", "mcp-sync.json"))
	if strings.Contains(string(raw), mcpSyncTestToken) || !strings.Contains(string(raw), bridge.URL) {
		t.Fatalf("state = %s", raw)
	}

	// The stub claude writes nothing; record the user entry it would have added.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"tiiny":{}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, nil) })
	if code != 0 || !strings.Contains(out, "unchanged") || len(log.Calls()) != 0 {
		t.Fatalf("second run: code=%d out=%q", code, out)
	}
	code, _, _ = captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, []string{"--scope", "project"}) })
	if calls := strings.Join(log.Calls(), "\n"); code != 0 || !strings.Contains(calls, "--scope project") {
		t.Fatalf("scope change did not re-add: %q", calls)
	}
}

func TestMCPSyncQuietPrintsNothing(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	useMCPSyncTestEnv(t, bridge.URL)
	code, out, errOut := captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, []string{"--quiet"}) })
	if code != 0 || out != "" || errOut != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestMCPSyncNoBridgeListsTriedAndHintsToken(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	log, _ := useMCPSyncTestEnv(t, mcpSyncDeadURL, bridge.URL)
	code, _, errOut := captureCLIOutput(t, func() int { return runMCPSync("", "", nil) })
	if code != 1 || !strings.Contains(errOut, mcpSyncDeadURL+" (unreachable)") ||
		!strings.Contains(errOut, bridge.URL+" (token rejected)") || !strings.Contains(errOut, "ssh root@192.168.1.1") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if calls := log.Calls(); len(calls) != 0 {
		t.Fatalf("claude ran without a bridge: %q", calls)
	}
}

func TestMCPSyncPrintMasksToken(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	log, _ := useMCPSyncTestEnv(t, bridge.URL)
	code, out, _ := captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, []string{"--print"}) })
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &cfg) != nil || cfg.MCPServers["tiiny"].URL != bridge.URL+"/mcp" {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if strings.Contains(out, mcpSyncTestToken) || cfg.MCPServers["tiiny"].Headers["Authorization"] != "Bearer ***" {
		t.Fatalf("token not masked: %q", out)
	}
	_, out, _ = captureCLIOutput(t, func() int {
		return runMCPSync("", mcpSyncTestToken, []string{"--print", "--show-token"})
	})
	if !strings.Contains(out, mcpSyncTestToken) {
		t.Fatalf("--show-token hid the token: %q", out)
	}
	_, out, _ = captureCLIOutput(t, func() int { return runMCPSync("", mcpSyncTestToken, []string{"--client", "cursor"}) })
	if !strings.Contains(out, "client=cursor") || strings.Contains(out, mcpSyncTestToken) {
		t.Fatalf("--client output = %q", out)
	}
	if calls := log.Calls(); len(calls) != 0 {
		t.Fatalf("--print changed Claude Code: %q", calls)
	}
}

func TestMCPSyncTokenFileFromConfigDir(t *testing.T) {
	bridge := newMCPSyncFakeBridge(t, mcpSyncTestToken)
	_, home := useMCPSyncTestEnv(t, bridge.URL)
	dir := filepath.Join(home, ".config", "tiiny-bridge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(mcpSyncTestToken+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := captureCLIOutput(t, func() int { return runMCPSync("", "", nil) })
	if code != 1 || !strings.Contains(errOut, "chmod 600") {
		t.Fatalf("readable token file accepted: code=%d err=%q", code, errOut)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := captureCLIOutput(t, func() int { return runMCPSync("", "", nil) }); code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestMCPSyncUsageErrors(t *testing.T) {
	useMCPSyncTestEnv(t)
	for _, args := range [][]string{{"--scope", "global"}, {"extra"}, {"--nope"}} {
		if code, _, _ := captureCLIOutput(t, func() int { return runMCPSync("", "", args) }); code != 2 {
			t.Errorf("args %q: code %d, want 2", args, code)
		}
	}
}

func TestMCPSyncKind(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:11435": "this PC", "http://localhost:11435": "this PC",
		"http://100.101.1.1:11435": "VPN", "http://box.tail1.ts.net:11435": "VPN",
		"http://192.168.1.1:11435": "router",
	}
	for raw, want := range cases {
		if got := mcpSyncKind(raw, ""); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

// The commands that copy the bridge token to the PC must give the token that
// was saved, also when it holds characters the secrets file escapes.
func TestTokenCopyCommandsReadTheSavedToken(t *testing.T) {
	const typed = `Placeholder$ecret-token\with"quotes`
	bridge := newTelegramSettingsBridge(t)
	body, _ := json.Marshal(map[string]any{"allowed_users": "7,8", "bridge_token": typed})
	rec := authTestRequest(bridge, http.MethodPost, "/router/telegram", string(body), "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("save = %d %s", rec.Code, rec.Body.String())
	}

	// ssh runs the command in the router's shell; the stub uses this one.
	home, stubs := t.TempDir(), t.TempDir()
	stub := "#!/bin/sh\nprintf '%s\\n' \"$2\" | sed \"s|/etc/tiiny-bridge/secrets.env|$SECRETS|\" | sh\n"
	if err := os.WriteFile(filepath.Join(stubs, "ssh"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	_, command, _ := strings.Cut(mcpSyncTokenHint(), "\n")
	run := exec.Command("sh", "-c", command)
	run.Env = append(os.Environ(), "HOME="+home, "SECRETS="+secretsEnvPath, "PATH="+stubs+":"+os.Getenv("PATH"))
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	token, err := os.ReadFile(filepath.Join(home, ".config", "tiiny-bridge", "token"))
	if err != nil || strings.TrimSpace(string(token)) != typed {
		t.Fatalf("copied token = %q, %v; want %q", token, err, typed)
	}

	// The docs and the PC installer give the same command.
	_, remote, _ := strings.Cut(command, "ssh root@192.168.1.1 ")
	remote, _, _ = strings.Cut(remote, " > ")
	remote = strings.Trim(remote, `'"`)
	for _, file := range []string{"mcp-setup.md", "../docs/pc-setup.md", "../docs/hf-models-openwebui.md", "../scripts/install-pc.sh"} {
		if raw, err := os.ReadFile(file); err != nil || !strings.Contains(string(raw), remote) {
			t.Errorf("%s does not read the token with %s (%v)", file, remote, err)
		}
	}
}
