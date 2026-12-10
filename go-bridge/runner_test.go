//go:build !mips && !mipsle

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	runnerTestListen = "10.9.8.7:9895"
	runnerTestPeer   = "10.9.8.1:40000"
)

type runnerTestServer struct {
	*runnerServer
	env  runnerTestEnv
	logs *lockedBuffer
}

// lockedBuffer is the runner's stderr in tests; calls may log concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newTestRunnerServer prepares a runner with the stub "go" program and an
// approver that must not be asked unless the test sets one.
func newTestRunnerServer(t *testing.T, approve string) *runnerTestServer {
	t.Helper()
	env := newRunnerTestEnv(t)
	setup, err := prepareRunner(env.config(), approve)
	if err != nil {
		t.Fatalf("prepareRunner: %v", err)
	}
	logs := &lockedBuffer{}
	server := newRunnerServer(context.Background(), setup, logs)
	server.approver = func(context.Context, runnerCommand, string) bool {
		t.Error("the approver was asked unexpectedly")
		return false
	}
	return &runnerTestServer{runnerServer: server, env: env, logs: logs}
}

func runnerTestRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, "http://"+runnerTestListen+path, strings.NewReader(body))
	req.RemoteAddr = runnerTestPeer
	req.Header.Set("Authorization", "Bearer "+testRunnerToken)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func (s *runnerTestServer) serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// rpc sends one JSON-RPC request and returns its result, failing on an error.
func (s *runnerTestServer) rpc(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	rec := s.serve(runnerTestRequest(http.MethodPost, "/mcp", string(body)))
	var reply struct {
		Result map[string]any `json:"result"`
		Error  any            `json:"error"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Error != nil {
		t.Fatalf("%s: status %d body %s", method, rec.Code, rec.Body.String())
	}
	return reply.Result
}

// call runs tools/call and returns the text and isError.
func (s *runnerTestServer) call(t *testing.T, name string, args any) (string, bool) {
	t.Helper()
	return parseRunnerCall(t, s.rpc(t, "tools/call", map[string]any{"name": name, "arguments": args}))
}

func parseRunnerCall(t *testing.T, result map[string]any) (string, bool) {
	t.Helper()
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content = %v, want one text item", result)
	}
	item, _ := content[0].(map[string]any)
	text, _ := item["text"].(string)
	isError, _ := result["isError"].(bool)
	return text, isError
}

func TestRunnerHTTPGuards(t *testing.T) {
	s := newTestRunnerServer(t, "deny")
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	cases := []struct {
		name   string
		modify func(*http.Request)
		want   int
	}{
		{"accepted", func(*http.Request) {}, http.StatusOK},
		{"wrong token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testRunnerToken+"x") }, http.StatusUnauthorized},
		{"no token", func(r *http.Request) { r.Header.Del("Authorization") }, http.StatusUnauthorized},
		{"source not allowed", func(r *http.Request) { r.RemoteAddr = "10.9.8.2:40000" }, http.StatusForbidden},
		{"loopback source not allowed", func(r *http.Request) { r.RemoteAddr = "127.0.0.1:40000" }, http.StatusForbidden},
		{"origin header", func(r *http.Request) { r.Header.Set("Origin", "http://10.9.8.7:9895") }, http.StatusForbidden},
		{"host mismatch", func(r *http.Request) { r.Host = "pc.lan:9895" }, http.StatusForbidden},
	}
	for _, tc := range cases {
		req := runnerTestRequest(http.MethodPost, "/mcp", ping)
		tc.modify(req)
		rec := s.serve(req)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
		if rec.Code >= 400 {
			assertOpenAIErrorBody(t, rec.Body.Bytes(), "")
			if strings.Contains(rec.Body.String(), "allow_from") || strings.Contains(rec.Body.String(), "Host") {
				t.Errorf("%s: the refusal explains itself: %s", tc.name, rec.Body.String())
			}
		}
	}
	if rec := s.serve(runnerTestRequest(http.MethodGet, "/mcp", "")); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp: status = %d, want 405", rec.Code)
	}
	if rec := s.serve(runnerTestRequest(http.MethodPost, "/other", ping)); rec.Code != http.StatusNotFound {
		t.Errorf("POST /other: status = %d, want 404", rec.Code)
	}
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", maxRunnerBodyBytes) + `"}}`
	if rec := s.serve(runnerTestRequest(http.MethodPost, "/mcp", big)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body: status = %d, want 413", rec.Code)
	}
	if rec := s.serve(runnerTestRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)); rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Errorf("notification: status = %d body %q, want 202 and no body", rec.Code, rec.Body.String())
	}
}

// A runner on loopback without allow_from accepts loopback callers only.
func TestRunnerLoopbackListenAcceptsOnlyLoopbackPeers(t *testing.T) {
	env := newRunnerTestEnv(t)
	cfg := env.config()
	cfg.Listen, cfg.AllowFrom = "127.0.0.1:9895", nil
	setup, err := prepareRunner(cfg, "deny")
	if err != nil {
		t.Fatal(err)
	}
	s := &runnerTestServer{runnerServer: newRunnerServer(context.Background(), setup, io.Discard)}
	for peer, want := range map[string]int{"127.0.0.1:5000": http.StatusOK, runnerTestPeer: http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9895/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.RemoteAddr = peer
		req.Header.Set("Authorization", "Bearer "+testRunnerToken)
		if rec := s.serve(req); rec.Code != want {
			t.Errorf("peer %s: status = %d, want %d", peer, rec.Code, want)
		}
	}
}

func TestRunnerInitializeNegotiatesTheProtocolVersion(t *testing.T) {
	s := newTestRunnerServer(t, "deny")
	for asked, want := range map[string]string{"2025-06-18": "2025-06-18", "2025-03-26": "2025-03-26", "2024-11-05": "2025-06-18", "": "2025-06-18"} {
		result := s.rpc(t, "initialize", map[string]any{"protocolVersion": asked})
		if result["protocolVersion"] != want {
			t.Errorf("asked %q: protocolVersion = %v, want %s", asked, result["protocolVersion"], want)
		}
		info, _ := result["serverInfo"].(map[string]any)
		caps, _ := result["capabilities"].(map[string]any)
		if info["name"] != "tiiny-bridge-runner" || info["version"] != bridgeVersion || caps["tools"] == nil {
			t.Errorf("initialize result = %v", result)
		}
	}
	if result := s.rpc(t, "ping", nil); len(result) != 0 {
		t.Errorf("ping result = %v, want {}", result)
	}
}

func TestRunnerListsOneToolPerCommand(t *testing.T) {
	s := newTestRunnerServer(t, "deny")
	tools, _ := s.rpc(t, "tools/list", nil)["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools = %v, want two", tools)
	}
	first, _ := tools[0].(map[string]any)
	schema, _ := json.Marshal(first["inputSchema"])
	annotations, _ := first["annotations"].(map[string]any)
	wantDesc := "runs: go test ./... in " + s.setup.dir
	if first["name"] != "cmd_go_test" || first["description"] != wantDesc || string(schema) != `{"additionalProperties":false,"properties":{},"type":"object"}` {
		t.Fatalf("tool = %v schema %s", first, schema)
	}
	if annotations["readOnlyHint"] != false || annotations["destructiveHint"] != true {
		t.Fatalf("annotations of an unsafe command = %v", annotations)
	}
	second, _ := tools[1].(map[string]any)
	annotations, _ = second["annotations"].(map[string]any)
	if second["name"] != "cmd_go_version" || annotations["readOnlyHint"] != true || annotations["destructiveHint"] != false {
		t.Fatalf("safe tool = %v", second)
	}
}

func TestRunnerToolDescriptionIsCapped(t *testing.T) {
	cmd := runnerCommand{ID: "x", Argv: []string{"go", strings.Repeat("é", 400)}}
	desc := runnerToolDescription(cmd, "/p")
	if len(desc) > maxRunnerDescriptionBytes || !strings.HasPrefix(desc, "runs: go ") || !json.Valid([]byte(`"`+desc+`"`)) {
		t.Fatalf("description = %d bytes, want at most %d valid bytes", len(desc), maxRunnerDescriptionBytes)
	}
}

func TestRunnerRefusesArgumentsAndUnknownTools(t *testing.T) {
	s := newTestRunnerServer(t, "bridge")
	log := useRunnerStubs(t, s.env.stubs)
	for _, args := range []any{map[string]any{"extra": "--run=x"}, []any{"x"}, "x"} {
		if text, isErr := s.call(t, "cmd_go_version", args); !isErr || !strings.Contains(text, "no arguments") {
			t.Errorf("arguments %v: text %q isError %v", args, text, isErr)
		}
	}
	if text, isErr := s.call(t, "cmd_rm", nil); !isErr || !strings.Contains(text, "unknown tool") {
		t.Errorf("unknown tool: text %q isError %v", text, isErr)
	}
	if calls := log.calls(); len(calls) != 0 {
		t.Fatalf("a refused call started %q", calls)
	}
	if text, isErr := s.call(t, "cmd_go_version", map[string]any{}); isErr || text != "go-stub\n\nexit: 0" {
		t.Fatalf("empty arguments: text %q isError %v", text, isErr)
	}
}

func TestRunnerApprovalModes(t *testing.T) {
	cases := []struct {
		approve, tool string
		answer        *bool
		wantRun       bool
		wantBy        string
	}{
		{"deny", "cmd_go_test", nil, false, "refused"},
		{"deny", "cmd_go_version", nil, true, "safe"},
		{"tty", "cmd_go_test", boolRef(true), true, "tty"},
		{"tty", "cmd_go_test", boolRef(false), false, "refused"},
		{"tty", "cmd_go_version", nil, true, "safe"},
		{"bridge", "cmd_go_test", nil, true, "bridge"},
	}
	for _, tc := range cases {
		s := newTestRunnerServer(t, tc.approve)
		log := useRunnerStubs(t, s.env.stubs)
		if tc.answer != nil {
			answer := *tc.answer
			s.approver = func(_ context.Context, cmd runnerCommand, dir string) bool {
				if strings.Join(cmd.Argv, " ") != "go test ./..." || dir != s.setup.dir {
					t.Errorf("approver saw argv %q in %q", cmd.Argv, dir)
				}
				return answer
			}
		}
		text, isErr := s.call(t, tc.tool, nil)
		ran := len(log.calls()) == 1
		if ran != tc.wantRun || isErr == tc.wantRun || (!ran && !strings.Contains(text, "refused")) {
			t.Errorf("%s %s: ran %v text %q isError %v", tc.approve, tc.tool, ran, text, isErr)
		}
		line := s.logs.String()
		if !strings.Contains(line, " approved_by="+tc.wantBy+" ") || strings.Contains(line, "go-stub") {
			t.Errorf("%s %s: log line %q, want approved_by=%s and no output", tc.approve, tc.tool, line, tc.wantBy)
		}
	}
}

func boolRef(v bool) *bool { return &v }

func TestRunnerLogLineHasNoOutputOrToken(t *testing.T) {
	s := newTestRunnerServer(t, "deny")
	useRunnerStubs(t, s.env.stubs)
	s.now = func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }
	s.call(t, "cmd_go_version", nil)
	line := s.logs.String()
	want := "2026-12-10T08:00:00Z runner call id=go_version approved_by=safe exit=0 duration_ms=0\n"
	if line != want {
		t.Fatalf("log = %q, want %q", line, want)
	}
}

func TestReadRunnerApproval(t *testing.T) {
	for input, want := range map[string]bool{"y\n": true, "Y\n": true, "yes\n": true, "n\n": false, "\n": false, "": false, "yy\n": false} {
		if got := readRunnerApproval(context.Background(), strings.NewReader(input), time.Second); got != want {
			t.Errorf("answer %q: approved = %v, want %v", input, got, want)
		}
	}
	reader, writer := io.Pipe()
	defer writer.Close()
	started := time.Now()
	if readRunnerApproval(context.Background(), reader, 50*time.Millisecond) {
		t.Fatal("no answer within the timeout approved the command")
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("the approval wait ignored its timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if readRunnerApproval(ctx, reader, time.Minute) {
		t.Fatal("a cancelled request approved the command")
	}
}

func TestRunnerTTYApproverRefusesWithoutATerminal(t *testing.T) {
	old := runnerTTYPath
	runnerTTYPath = filepath.Join(t.TempDir(), "no-tty")
	t.Cleanup(func() { runnerTTYPath = old })
	if ttyApprove(context.Background(), runnerCommand{Argv: []string{"go"}}, "/p") {
		t.Fatal("the TTY approver approved without a terminal")
	}
}

// One command runs at a time; a second call answers busy at once.
func TestRunnerRunsOneCommandAtATime(t *testing.T) {
	s := newTestRunnerServer(t, "tty")
	useRunnerStubs(t, s.env.stubs)
	asked, release := make(chan struct{}), make(chan struct{})
	s.approver = func(context.Context, runnerCommand, string) bool {
		close(asked)
		<-release
		return true
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- s.serve(runnerTestRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"cmd_go_test"}}`))
	}()
	<-asked
	if text, isErr := s.call(t, "cmd_go_version", nil); !isErr || !strings.Contains(text, "busy") {
		t.Errorf("second call: text %q isError %v, want busy", text, isErr)
	}
	close(release)
	var first struct {
		Result map[string]any `json:"result"`
	}
	rec := <-done
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("first call: %v: %s", err, rec.Body.String())
	}
	if text, isErr := parseRunnerCall(t, first.Result); isErr || text != "go-stub\n\nexit: 0" {
		t.Fatalf("first call: text %q isError %v", text, isErr)
	}
}

// Shutting the runner down kills a running command.
func TestRunnerShutdownKillsARunningCommand(t *testing.T) {
	env := newRunnerTestEnv(t)
	writeStubProgram(t, env.stubs, "go", "while :; do :; done")
	setup, err := prepareRunner(env.config(), "bridge")
	if err != nil {
		t.Fatal(err)
	}
	root, shutdown := context.WithCancel(context.Background())
	s := &runnerTestServer{runnerServer: newRunnerServer(root, setup, io.Discard), env: env}
	time.AfterFunc(100*time.Millisecond, shutdown)
	started := time.Now()
	text, isErr := s.call(t, "cmd_go_test", nil)
	if !isErr || !strings.Contains(text, "cancelled") || time.Since(started) > 5*time.Second {
		t.Fatalf("text %q isError %v after %v", text, isErr, time.Since(started))
	}
}

func TestRunnerCLIRefusesABadStart(t *testing.T) {
	env := newRunnerTestEnv(t)
	if code, handled := runCLISpecialCommand("", "", "runner", []string{"--config", filepath.Join(env.home, "missing.json")}); !handled || code != 2 {
		t.Fatalf("missing config: code %d handled %v, want 2", code, handled)
	}
	if code := runRunnerCLI([]string{"--no-such-flag"}); code != 2 {
		t.Fatalf("unknown flag: code %d, want 2", code)
	}
	path := filepath.Join(env.home, "runner.json")
	writeRunnerFile(t, path, `{"listen":"10.9.8.7:9895","token_file":"~/runner.token","dir":"~/proj","commands":[{"id":"v","argv":["go"]}]}`, 0600)
	if code := runRunnerCLI([]string{"--config", path, "--listen", "0.0.0.0:9895"}); code != 2 {
		t.Fatalf("wildcard --listen: code %d, want 2", code)
	}
	if code := runRunnerCLI([]string{"--config", path}); code != 2 {
		t.Fatalf("LAN listen without allow_from: code %d, want 2", code)
	}
	if code := runRunnerCLI([]string{"--config", path, "--allow-from", "10.9.8.1", "--approve", "sometimes"}); code != 2 {
		t.Fatalf("bad --approve: code %d, want 2", code)
	}
}

func TestRunnerFlagsOverrideTheConfig(t *testing.T) {
	flags, err := parseRunnerFlags([]string{"--listen", "10.0.0.2:9895", "--allow-from", "10.0.0.1, 10.0.0.3", "--token-file", "/t", "--approve", "deny"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg := runnerConfig{Listen: "10.0.0.9:1", AllowFrom: []string{"10.0.0.8"}, TokenFile: "/old", Dir: "/keep"}
	flags.apply(&cfg)
	if cfg.Listen != "10.0.0.2:9895" || strings.Join(cfg.AllowFrom, ",") != "10.0.0.1,10.0.0.3" || cfg.TokenFile != "/t" || cfg.Dir != "/keep" || flags.approve != "deny" {
		t.Fatalf("cfg = %+v approve %q", cfg, flags.approve)
	}
	defaults, _ := parseRunnerFlags(nil, io.Discard)
	if defaults.approve != "tty" || defaults.config != "~/.config/tiiny-bridge/runner.json" {
		t.Fatalf("defaults = %+v", defaults)
	}
}
