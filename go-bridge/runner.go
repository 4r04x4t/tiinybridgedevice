//go:build !mips && !mipsle

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxRunnerBodyBytes        = 64 * 1024
	maxRunnerDescriptionBytes = 400
	runnerApprovalTimeout     = 60 * time.Second
	runnerLatestProtocol      = "2025-06-18"
	rpcRunnerMethodNotFound   = -32601
)

var runnerProtocolVersions = map[string]bool{"2025-06-18": true, "2025-03-26": true}

// runnerTTYPath is the controlling terminal the tty approver asks on.
var runnerTTYPath = "/dev/tty"

// runnerApprover asks a human whether one command may run.
type runnerApprover func(ctx context.Context, cmd runnerCommand, dir string) bool

// runnerServer is the runner's MCP-over-HTTP endpoint: plain JSON replies,
// no sessions and no SSE.
type runnerServer struct {
	setup    *runnerSetup
	approver runnerApprover
	log      io.Writer
	now      func() time.Time
	// busy lets one command (and its approval prompt) run at a time.
	busy sync.Mutex
	// root ends on shutdown, which kills a running command's process group.
	root context.Context
}

func newRunnerServer(root context.Context, setup *runnerSetup, log io.Writer) *runnerServer {
	return &runnerServer{setup: setup, approver: ttyApprove, log: log, now: time.Now, root: root}
}

func (s *runnerServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if status := s.refusal(r); status != 0 {
		writeRunnerRefusal(w, status)
		return
	}
	if r.URL.Path != "/mcp" {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "not found")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "use POST")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRunnerBodyBytes+1))
	if err != nil || len(raw) > maxRunnerBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, mcpErrorResponse(nil, rpcInvalidRequest, "Invalid Request: message is unreadable or too large"))
		return
	}
	req, invalid := parseMCPMessage(raw)
	if invalid != nil {
		writeJSON(w, http.StatusBadRequest, invalid)
		return
	}
	if req.isNotification() {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.root, cancel)()
	writeJSON(w, http.StatusOK, s.dispatch(ctx, req))
}

// refusal checks the caller in a fixed order: source IP, Host, Origin, then
// the token. It returns the status to refuse with, or 0.
func (s *runnerServer) refusal(r *http.Request) int {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !s.sourceAllowed(peer.Addr().Unmap()) {
		return http.StatusForbidden
	}
	// A browser page on the LAN could reach the runner (DNS rebinding or a
	// cross-site POST); it would carry another Host or an Origin header.
	if r.Host != s.setup.listen.String() || len(r.Header.Values("Origin")) > 0 {
		return http.StatusForbidden
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	// Hashing first makes the compare independent of the token length too.
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256(s.setup.token)
	if !ok || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		return http.StatusUnauthorized
	}
	return 0
}

func (s *runnerServer) sourceAllowed(ip netip.Addr) bool {
	if len(s.setup.allowFrom) == 0 {
		return ip.IsLoopback() // only a loopback listen may omit allow_from
	}
	for _, allowed := range s.setup.allowFrom {
		if allowed == ip {
			return true
		}
	}
	return false
}

// writeRunnerRefusal gives no detail on why a caller was refused.
func writeRunnerRefusal(w http.ResponseWriter, status int) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeOpenAIError(w, status, "authentication_error", "unauthorized", "unauthorized")
		return
	}
	writeOpenAIError(w, status, "permission_error", "forbidden", "forbidden")
}

func (s *runnerServer) dispatch(ctx context.Context, req mcpRequest) *mcpResponse {
	reply := func(result any) *mcpResponse { return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result} }
	switch req.Method {
	case "initialize":
		return reply(map[string]any{
			"protocolVersion": negotiateRunnerProtocol(req.Params),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "tiiny-bridge-runner", "version": bridgeVersion},
		})
	case "ping":
		return reply(map[string]any{})
	case "tools/list":
		return reply(map[string]any{"tools": s.toolList()})
	case "tools/call":
		return reply(s.callTool(ctx, req.Params))
	}
	return mcpErrorResponse(req.ID, rpcRunnerMethodNotFound, "Method not found: "+req.Method)
}

func negotiateRunnerProtocol(params map[string]any) string {
	if asked, _ := params["protocolVersion"].(string); runnerProtocolVersions[asked] {
		return asked
	}
	return runnerLatestProtocol
}

func (s *runnerServer) toolList() []map[string]any {
	tools := make([]map[string]any, 0, len(s.setup.commands))
	for _, cmd := range s.setup.commands {
		tools = append(tools, map[string]any{
			"name":        "cmd_" + cmd.ID,
			"description": runnerToolDescription(cmd, s.setup.dir),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			"annotations": map[string]any{"readOnlyHint": cmd.Safe, "destructiveHint": !cmd.Safe},
		})
	}
	return tools
}

// runnerToolDescription says exactly what the tool runs, cut to at most
// maxRunnerDescriptionBytes without splitting a UTF-8 character.
func runnerToolDescription(cmd runnerCommand, dir string) string {
	desc := "runs: " + strings.Join(cmd.Argv, " ") + " in " + dir
	if len(desc) <= maxRunnerDescriptionBytes {
		return desc
	}
	cut := maxRunnerDescriptionBytes
	for cut > 0 && !utf8.RuneStart(desc[cut]) {
		cut--
	}
	return desc[:cut]
}

func (s *runnerServer) command(name string) (runnerCommand, bool) {
	for _, cmd := range s.setup.commands {
		if "cmd_"+cmd.ID == name {
			return cmd, true
		}
	}
	return runnerCommand{}, false
}

// callTool runs one configured command. The model supplies no arguments:
// the argv comes only from the runner's own config.
func (s *runnerServer) callTool(ctx context.Context, params map[string]any) map[string]any {
	name, _ := params["name"].(string)
	cmd, ok := s.command(name)
	if !ok {
		return mcpTextResult("unknown tool: "+name, true)
	}
	if args, isMap := params["arguments"].(map[string]any); params["arguments"] != nil && (!isMap || len(args) > 0) {
		return mcpTextResult(name+" takes no arguments; its argv is fixed in the runner config", true)
	}
	if !s.busy.TryLock() {
		s.logCall(cmd, "refused", -1, s.now())
		return mcpTextResult("busy: another command is running on this runner", true)
	}
	defer s.busy.Unlock()
	started := s.now()
	approvedBy := s.approve(ctx, cmd)
	if approvedBy == "refused" {
		s.logCall(cmd, approvedBy, -1, started)
		return mcpTextResult("refused: "+name+" was not approved on the runner (--approve="+s.setup.approve+")", true)
	}
	text, code, err := runRunnerCommand(ctx, cmd, s.setup.dir, runnerEnv(s.setup.envAllow), maxRunnerOutputBytes)
	s.logCall(cmd, approvedBy, code, started)
	return mcpTextResult(describeRunnerResult(text, cmd, err), err != nil || code != 0)
}

func describeRunnerResult(text string, cmd runnerCommand, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return text + "\n(timed out after " + strconv.Itoa(cmd.TimeoutSec) + " s; the process group was killed)"
	case errors.Is(err, context.Canceled):
		return text + "\n(cancelled: the request ended or the runner is shutting down)"
	case err != nil && text == "":
		return "error: the command could not start: " + err.Error()
	case err != nil:
		return text + "\nerror: " + err.Error()
	}
	return text
}

// approve returns who allowed the command: safe, tty or bridge, or refused.
func (s *runnerServer) approve(ctx context.Context, cmd runnerCommand) string {
	switch {
	case cmd.Safe:
		return "safe"
	case s.setup.approve == "bridge":
		return "bridge"
	case s.setup.approve == "tty" && s.approver(ctx, cmd, s.setup.dir):
		return "tty"
	}
	return "refused"
}

// logCall writes the runner's own audit line. It never holds the output,
// arguments or the token.
func (s *runnerServer) logCall(cmd runnerCommand, approvedBy string, code int, started time.Time) {
	now := s.now()
	fmt.Fprintf(s.log, "%s runner call id=%s approved_by=%s exit=%d duration_ms=%d\n",
		now.UTC().Format(time.RFC3339), cmd.ID, approvedBy, code, now.Sub(started).Milliseconds())
}

// readRunnerApproval waits for one answer line. Only "y" or "yes" approves;
// EOF, any other answer, the timeout or the end of ctx refuses.
func readRunnerApproval(ctx context.Context, r io.Reader, timeout time.Duration) bool {
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(io.LimitReader(r, 64)).ReadString('\n')
		answer <- line
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case line := <-answer:
		reply := strings.ToLower(strings.TrimSpace(line))
		return reply == "y" || reply == "yes"
	case <-timer.C:
	case <-ctx.Done():
	}
	return false
}

func quoteRunnerArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = strconv.Quote(arg)
	}
	return strings.Join(quoted, " ")
}

// runnerFlags are the command-line overrides of runner.json.
type runnerFlags struct {
	config, listen, allowFrom, tokenFile, approve string
	set                                           map[string]bool
}

func parseRunnerFlags(args []string, stderr io.Writer) (runnerFlags, error) {
	f := runnerFlags{set: map[string]bool{}}
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "~/.config/tiiny-bridge/runner.json", "runner config file (0600)")
	fs.StringVar(&f.listen, "listen", "", "LAN IP:port to listen on (overrides listen)")
	fs.StringVar(&f.allowFrom, "allow-from", "", "comma-separated caller IPs (overrides allow_from)")
	fs.StringVar(&f.tokenFile, "token-file", "", "token file, 0600 (overrides token_file; or set "+runnerTokenEnv+")")
	fs.StringVar(&f.approve, "approve", "tty", "commands not marked safe: tty (ask here), deny, or bridge (trust the bridge's gates)")
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if fs.NArg() > 0 {
		return f, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	return f, nil
}

func (f runnerFlags) apply(cfg *runnerConfig) {
	if f.set["listen"] {
		cfg.Listen = f.listen
	}
	if f.set["allow-from"] {
		cfg.AllowFrom = nil
		for _, ip := range strings.Split(f.allowFrom, ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				cfg.AllowFrom = append(cfg.AllowFrom, ip)
			}
		}
	}
	if f.set["token-file"] {
		cfg.TokenFile = f.tokenFile
	}
}

// runRunnerCLI is `tiiny-bridge cli runner`. Every refused start exits 2.
func runRunnerCLI(args []string) int {
	flags, err := parseRunnerFlags(args, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "runner:", err)
		return 2
	}
	cfg, err := readRunnerConfig(flags.config)
	if err == nil {
		flags.apply(&cfg)
		var setup *runnerSetup
		if setup, err = prepareRunner(cfg, flags.approve); err == nil {
			return serveRunner(setup, os.Stderr)
		}
	}
	fmt.Fprintln(os.Stderr, "runner: refusing to start:", err)
	return 2
}

// serveRunner serves until SIGINT or SIGTERM. Shutdown ends the root
// context first, which kills a running command's process group.
func serveRunner(setup *runnerSetup, logw io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", setup.listen.String())
	if err != nil {
		fmt.Fprintln(logw, "runner:", err)
		return 1
	}
	srv := &http.Server{
		Handler:           newRunnerServer(ctx, setup, logw),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	fmt.Fprintf(logw, "runner: listening on http://%s/mcp, %d commands, approve=%s\n", setup.listen, len(setup.commands), setup.approve)
	select {
	case err := <-served:
		fmt.Fprintln(logw, "runner:", err)
		return 1
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	fmt.Fprintln(logw, "runner: stopped")
	return 0
}
