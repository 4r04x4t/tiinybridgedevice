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
	"sync"
	"testing"
)

// extCLIServer answers the add route with one offered tool and records the
// decoded body of every request.
type extCLIServer struct {
	mu     sync.Mutex
	bodies map[string][]map[string]any
}

func (s *extCLIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	s.bodies[r.Method+" "+r.URL.Path] = append(s.bodies[r.Method+" "+r.URL.Path], body)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"server":{"name":"pc","token_set":true,"tools":[{"name":"cmd_git_status","sha256":"` + strings.Repeat("b", 64) + `","pinned":false}]}}`))
}

func runExtCLI(t *testing.T, args ...string) (*extCLIServer, int) {
	t.Helper()
	srv := &extCLIServer{bodies: map[string][]map[string]any{}}
	server := httptest.NewServer(srv)
	t.Cleanup(server.Close)
	return srv, runRemoteCLI(server.URL, "admin-token", args)
}

func TestCLIExtMCPAddReadsTheTokenFromAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("fake-file-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	srv, code := runExtCLI(t, "ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--token-file", path)
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if got := srv.bodies["POST /router/ext-mcp"]; len(got) != 1 || got[0]["token"] != "fake-file-token" {
		t.Fatalf("add bodies = %v", got)
	}
}

func TestCLIExtMCPAddReadsTheTokenFromStdin(t *testing.T) {
	previous := cliExtMCPStdin
	cliExtMCPStdin = strings.NewReader("fake-stdin-token\n")
	t.Cleanup(func() { cliExtMCPStdin = previous })
	srv, code := runExtCLI(t, "ext-mcp-add", "pc", "https://mcp.example.com/mcp", "--network", "public", "--token-stdin")
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if got := srv.bodies["POST /router/ext-mcp"]; len(got) != 1 || got[0]["token"] != "fake-stdin-token" || got[0]["network"] != "public" {
		t.Fatalf("add bodies = %v", got)
	}
}

// --pin names tools without hashes: the CLI pins the hashes the add reply
// shows for exactly those tools, in a second request.
func TestCLIExtMCPAddPinsNamedToolsFromTheAddReply(t *testing.T) {
	srv, code := runExtCLI(t, "ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--pin", "cmd_git_status:noapprove")
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	add := srv.bodies["POST /router/ext-mcp"]
	if len(add) != 1 || add[0]["pin"] != nil || add[0]["token"] != nil {
		t.Fatalf("add bodies = %v", add)
	}
	pin := srv.bodies["POST /router/ext-mcp/pc/pin"]
	raw, _ := json.Marshal(pin)
	want := `[{"pins":[{"name":"cmd_git_status","no_approval":true,"sha256":"` + strings.Repeat("b", 64) + `"}]}]`
	if string(raw) != want {
		t.Fatalf("pin bodies = %s, want %s", raw, want)
	}
}

func TestCLIExtMCPAddFailsForAToolTheServerDoesNotOffer(t *testing.T) {
	srv, code := runExtCLI(t, "ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--pin", "cmd_missing")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if len(srv.bodies["POST /router/ext-mcp/pc/pin"]) != 0 {
		t.Fatal("pinned although the tool is not offered")
	}
}

func TestCLIExtMCPAddRefusesAnUnreadableTokenFile(t *testing.T) {
	srv, code := runExtCLI(t, "ext-mcp-add", "pc", "http://192.168.7.20:8765/mcp", "--network", "lan", "--token-file", filepath.Join(t.TempDir(), "missing"))
	if code != 1 || len(srv.bodies) != 0 {
		t.Fatalf("exit code = %d, requests %v", code, srv.bodies)
	}
}
