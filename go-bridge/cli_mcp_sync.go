//go:build !mips && !mipsle

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// mcp-sync finds the bridge as it is plugged in right now and points Claude
// Code's "tiiny" MCP server at it. Probe order (first answering wins):
//  1. --url, else TIINY_BRIDGE_URL / the global --url (explicit)
//  2. http://127.0.0.1:11435 (a bridge on this PC)
//  3. http://tiiny-bridge.local:11435 (mDNS), http://192.168.1.1:11435 (router)
//  4. last_url from ~/.config/tiiny-bridge/mcp-sync.json (last working)
//  5. extra_candidates from that file (VPN addresses)

const (
	mcpSyncServerName   = "tiiny"
	mcpSyncProbeTimeout = 1500 * time.Millisecond
	mcpSyncTotalTimeout = 2500 * time.Millisecond
	mcpSyncStateName    = "mcp-sync.json"
	mcpSyncTokenName    = "token"
	mcpSyncDefaultURL   = "http://127.0.0.1:11435"
)

// mcpSyncBuiltinCandidates are probed after the explicit URL. Tests replace
// them with loopback servers (the network guard refuses anything else).
var mcpSyncBuiltinCandidates = []mcpSyncCandidate{
	{URL: mcpSyncDefaultURL, Kind: "this PC"},
	{URL: "http://tiiny-bridge.local:11435", Kind: "router"},
	{URL: "http://192.168.1.1:11435", Kind: "router"},
}

type mcpSyncCandidate struct {
	URL  string
	Kind string
}

// mcpSyncState is ~/.config/tiiny-bridge/mcp-sync.json. It never holds the
// token, only its SHA-256, so a change of token is noticed.
type mcpSyncState struct {
	LastURL         string   `json:"last_url,omitempty"`
	Scope           string   `json:"scope,omitempty"`
	TokenSHA256     string   `json:"token_sha256,omitempty"`
	ExtraCandidates []string `json:"extra_candidates,omitempty"`
}

type mcpSyncOptions struct {
	url, tokenFile, scope, client string
	print, showToken, quiet       bool
	force                         bool
	installHook, uninstallHook    bool
}

func parseMCPSyncArgs(args []string) (mcpSyncOptions, error) {
	var o mcpSyncOptions
	fs := flag.NewFlagSet("mcp-sync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.url, "url", "", "bridge URL to try first")
	fs.StringVar(&o.tokenFile, "token-file", "", "file holding the bridge token")
	fs.StringVar(&o.scope, "scope", "user", "Claude Code scope: user|project|local")
	fs.StringVar(&o.client, "client", "", "print this client's config from /router/client-config")
	fs.BoolVar(&o.print, "print", false, "print the MCP JSON config instead of changing Claude Code")
	fs.BoolVar(&o.showToken, "show-token", false, "print the token unmasked")
	fs.BoolVar(&o.quiet, "quiet", false, "print nothing on success")
	fs.BoolVar(&o.force, "force", false, "re-add the Claude Code entry even when unchanged")
	fs.BoolVar(&o.installHook, "install-hook", false, "add a Claude Code SessionStart hook")
	fs.BoolVar(&o.uninstallHook, "uninstall-hook", false, "remove that hook")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	switch o.scope {
	case "user", "project", "local":
	default:
		return o, fmt.Errorf("--scope must be user, project or local")
	}
	return o, nil
}

const mcpSyncUsage = "mcp-sync [--url URL] [--token-file F] [--scope user|project|local] [--print [--show-token]] [--client NAME] [--force] [--quiet] | --install-hook | --uninstall-hook"

// runMCPSync is `tiiny-bridge cli mcp-sync`. baseURL and token come from the
// global flags (TIINY_BRIDGE_URL, BRIDGE_AUTH_TOKEN, --token-file).
func runMCPSync(baseURL, token string, args []string) int {
	o, err := parseMCPSyncArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-sync: %v\nusage: %s\n", err, mcpSyncUsage)
		return 2
	}
	if o.installHook || o.uninstallHook {
		return runMCPSyncHook(o)
	}
	token, err = resolveMCPSyncToken(token, o.tokenFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-sync: %v\n", err)
		return 1
	}
	state := loadMCPSyncState()
	found, tried := probeMCPSyncCandidates(mcpSyncCandidates(o.url, baseURL, state), token)
	if found == nil {
		reportMCPSyncNone(tried, token)
		return 1
	}
	if o.print || o.client != "" {
		return printMCPSyncConfig(o, found.URL, token)
	}
	return applyMCPSyncClaude(o, *found, token, state)
}

// mcpSyncCandidates builds the probe list in the documented order, without
// duplicates. The global URL counts as explicit only when it is not the
// default, which is probed second anyway.
func mcpSyncCandidates(flagURL, baseURL string, state mcpSyncState) []mcpSyncCandidate {
	var out []mcpSyncCandidate
	seen := map[string]bool{}
	add := func(raw, kind string) {
		u := normalizeCLIBaseURL(raw)
		if strings.TrimSpace(raw) == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, mcpSyncCandidate{URL: u, Kind: kind})
	}
	if flagURL != "" {
		add(flagURL, mcpSyncKind(flagURL, ""))
	}
	if normalizeCLIBaseURL(baseURL) != mcpSyncDefaultURL {
		add(baseURL, mcpSyncKind(baseURL, ""))
	}
	for _, c := range mcpSyncBuiltinCandidates {
		add(c.URL, c.Kind)
	}
	add(state.LastURL, mcpSyncKind(state.LastURL, ""))
	for _, extra := range state.ExtraCandidates {
		add(extra, mcpSyncKind(extra, "VPN"))
	}
	return out
}

// mcpSyncKind names where a URL points: this PC, VPN or the router.
func mcpSyncKind(raw, fallback string) string {
	u, err := url.Parse(normalizeCLIBaseURL(raw))
	if err != nil {
		return "bridge"
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return "this PC"
		}
		if _, cgnat, _ := net.ParseCIDR("100.64.0.0/10"); cgnat.Contains(ip) {
			return "VPN"
		}
	}
	if host == "localhost" {
		return "this PC"
	}
	if strings.HasSuffix(host, ".ts.net") {
		return "VPN"
	}
	if fallback != "" {
		return fallback
	}
	return "router"
}

type mcpSyncProbeResult struct {
	cand   mcpSyncCandidate
	reason string // empty when the candidate works
}

// probeMCPSyncCandidates probes all candidates in parallel and returns the
// first working one in list order, plus every result for the error report.
func probeMCPSyncCandidates(cands []mcpSyncCandidate, token string) (*mcpSyncCandidate, []mcpSyncProbeResult) {
	ctx, cancel := context.WithTimeout(context.Background(), mcpSyncTotalTimeout)
	defer cancel()
	results := make([]mcpSyncProbeResult, len(cands))
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		go func(i int, c mcpSyncCandidate) {
			defer wg.Done()
			results[i] = mcpSyncProbeResult{cand: c, reason: probeMCPSyncBridge(ctx, c.URL, token)}
		}(i, c)
	}
	wg.Wait()
	for i := range results {
		if results[i].reason == "" {
			c := results[i].cand
			return &c, results
		}
	}
	return nil, results
}

var mcpSyncHTTPClient = &http.Client{Timeout: mcpSyncProbeTimeout}

// probeMCPSyncBridge returns "" when base answers GET /health as a
// tiiny-bridge and accepts an authenticated MCP initialize.
func probeMCPSyncBridge(ctx context.Context, base, token string) string {
	code, raw, err := mcpSyncDo(ctx, http.MethodGet, base+"/health", "", nil)
	if err != nil {
		return "unreachable"
	}
	var health struct {
		Status  string `json:"status"`
		RepoURL string `json:"repo_url"`
	}
	if code != http.StatusOK || json.Unmarshal(raw, &health) != nil || health.Status != "ok" || health.RepoURL == "" {
		return "not a tiiny-bridge"
	}
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tiiny-bridge-mcp-sync","version":"1"}}}`)
	code, raw, err = mcpSyncDo(ctx, http.MethodPost, base+"/mcp", token, body)
	switch {
	case err != nil:
		return "unreachable"
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return "token rejected"
	case code != http.StatusOK:
		return fmt.Sprintf("MCP initialize failed (HTTP %d)", code)
	}
	var reply struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Result) == 0 {
		return "MCP initialize failed"
	}
	return ""
}

func mcpSyncDo(ctx context.Context, method, target, token string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	setCLIRequestIdentity(req, token)
	resp, err := mcpSyncHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := readCLIResponseBody(resp.Body)
	return resp.StatusCode, raw, err
}

func reportMCPSyncNone(tried []mcpSyncProbeResult, token string) {
	parts := make([]string, 0, len(tried))
	rejected := false
	for _, r := range tried {
		parts = append(parts, r.cand.URL+" ("+r.reason+")")
		rejected = rejected || r.reason == "token rejected"
	}
	fmt.Fprintf(os.Stderr, "mcp-sync: no tiiny-bridge reachable; tried: %s\n", strings.Join(parts, ", "))
	if token == "" && rejected {
		fmt.Fprintln(os.Stderr, mcpSyncTokenHint())
	}
}

// mcpSyncTokenHint reads the token as the init script does, by sourcing the
// file, so an escaped character comes out as typed. docs/pc-setup.md,
// mcp-setup.md, docs/hf-models-openwebui.md and install-pc.sh do the same.
func mcpSyncTokenHint() string {
	return "mcp-sync: no token. For the router, save it once with:\n" +
		"  mkdir -p ~/.config/tiiny-bridge && ssh root@192.168.1.1 '. /etc/tiiny-bridge/secrets.env && printf \"%s\\n\" \"$BRIDGE_AUTH_TOKEN\"' > ~/.config/tiiny-bridge/token && chmod 600 ~/.config/tiiny-bridge/token"
}

// mcpSyncConfigDir is ~/.config/tiiny-bridge (XDG_CONFIG_HOME respected).
func mcpSyncConfigDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "tiiny-bridge")
}

// resolveMCPSyncToken: the global token (BRIDGE_AUTH_TOKEN, --token-file)
// wins, then mcp-sync --token-file, then ~/.config/tiiny-bridge/token, which
// must not be readable by group or others.
func resolveMCPSyncToken(token, tokenFile string) (string, error) {
	if token != "" {
		return token, nil
	}
	if tokenFile != "" {
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return "", fmt.Errorf("read --token-file: %v", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	return readDefaultCLIToken()
}

func loadMCPSyncState() mcpSyncState {
	var s mcpSyncState
	raw, err := os.ReadFile(filepath.Join(mcpSyncConfigDir(), mcpSyncStateName))
	if err == nil && len(raw) <= cliMaxResponseBytes {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func saveMCPSyncState(s mcpSyncState) error {
	dir := mcpSyncConfigDir()
	if dir == "" {
		return errors.New("no config directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(s, "", "  ")
	return writeFileAtomic(filepath.Join(dir, mcpSyncStateName), append(raw, '\n'), 0o600)
}

func mcpSyncTokenHash(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// applyMCPSyncClaude re-adds the Claude Code entry only when the URL, token or
// scope changed since the last successful run (or with --force).
func applyMCPSyncClaude(o mcpSyncOptions, found mcpSyncCandidate, token string, state mcpSyncState) int {
	want := state
	want.LastURL, want.Scope, want.TokenSHA256 = found.URL, o.scope, mcpSyncTokenHash(token)
	present := claudeMCPEntryScopes()
	shadows := mcpSyncShadowScopes(o.scope, present)
	changed := want.LastURL != state.LastURL || want.Scope != state.Scope || want.TokenSHA256 != state.TokenSHA256
	verdict := "unchanged"
	if o.force || changed || !present[o.scope] || len(shadows) > 0 {
		if err := runClaudeMCPAdd(o.scope, found.URL, token, shadows); err != nil {
			fmt.Fprintf(os.Stderr, "mcp-sync: found %s at %s, but updating Claude Code failed: %v\n", found.Kind, found.URL, err)
			return 1
		}
		verdict = "updated"
		if len(shadows) > 0 {
			verdict += " (removed the " + strings.Join(shadows, "/") + "-scope entry)"
		}
	}
	if err := saveMCPSyncState(want); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-sync: could not save state: %v\n", err)
	}
	if !o.quiet {
		fmt.Printf("tiiny-bridge found (%s) at %s; Claude Code MCP %q (%s scope) %s\n", found.Kind, found.URL, mcpSyncServerName, o.scope, verdict)
	}
	return 0
}

// runClaudeMCPAdd runs `claude mcp remove` (its failure is ignored: the entry
// may not exist) and `claude mcp add` through the systemCommand seam.
func runClaudeMCPAdd(scope, base, token string, shadows []string) error {
	if _, err := systemLookPath("claude"); err != nil {
		return fmt.Errorf("the claude program is not on PATH")
	}
	for _, s := range append(shadows, scope) {
		_ = systemCommand("claude", "mcp", "remove", mcpSyncServerName, "-s", s).Run()
	}
	args := []string{"mcp", "add", "--transport", "http", "--scope", scope, mcpSyncServerName, base + "/mcp"}
	if token != "" {
		args = append(args, "--header", "Authorization: Bearer "+token)
	}
	cmd := systemCommand("claude", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if token != "" {
			msg = strings.ReplaceAll(msg, token, "***")
		}
		return fmt.Errorf("claude mcp add: %v %s", err, msg)
	}
	return nil
}

// printMCPSyncConfig prints a JSON MCP config (or the bridge's own
// /router/client-config output for --client) with the token masked.
func printMCPSyncConfig(o mcpSyncOptions, base, token string) int {
	shown := token
	if !o.showToken && token != "" {
		shown = "***"
	}
	if o.client == "" {
		server := map[string]any{"type": "http", "url": base + "/mcp"}
		if token != "" {
			server["headers"] = map[string]string{"Authorization": "Bearer " + shown}
		}
		raw, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{mcpSyncServerName: server}}, "", "  ")
		fmt.Println(string(raw))
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	target := base + "/router/client-config?format=raw&client=" + url.QueryEscape(o.client)
	code, raw, err := mcpSyncDo(ctx, http.MethodGet, target, token, nil)
	if err != nil || code != http.StatusOK {
		fmt.Fprintf(os.Stderr, "mcp-sync: client-config %s failed: HTTP %d %v %s\n", o.client, code, err, bytes.TrimSpace(raw))
		return 1
	}
	out := string(raw)
	if token != "" {
		out = strings.ReplaceAll(out, token, shown)
	}
	fmt.Println(strings.TrimSpace(out))
	return 0
}
