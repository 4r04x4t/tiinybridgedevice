//go:build !mips && !mipsle

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type cliResult struct {
	code int
	raw  []byte
	err  error
}

type cliRequestFunc func(string, string, any) (int, []byte, error)
type cliRunFunc func(cliRequestFunc, []string) (cliResult, int)

type cliCommand struct {
	usage string
	run   cliRunFunc
}

func runRemoteCLI(baseURL, token string, args []string) int {
	baseURL = normalizeCLIBaseURL(baseURL)
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printCLIHelp()
		return 0
	}
	cmd := args[0]
	rest := args[1:]
	if token == "" && cmd != "mcp-sync" {
		defaultToken, err := readDefaultCLIToken()
		if err != nil {
			fmt.Fprintf(os.Stderr, "token: %v\n", err)
			return 1
		}
		token = defaultToken
	}
	if code, handled := runCLISpecialCommand(baseURL, token, cmd, rest); handled {
		return code
	}

	table := cliCommandTable(baseURL, token)
	spec, ok := table[cmd]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		printCLIHelp()
		return 2
	}
	res, exitEarly := spec.run(newCLIRequestFunc(baseURL, token), rest)
	if exitEarly >= 0 {
		if spec.usage != "" {
			fmt.Fprintln(os.Stderr, "usage: "+spec.usage)
		}
		return exitEarly
	}
	if res.err != nil {
		fmt.Fprintf(os.Stderr, "request error: %v\n", res.err)
		return 1
	}
	fmt.Println(string(bytes.TrimSpace(res.raw)))
	if res.code >= 400 {
		return 1
	}
	return 0
}

func normalizeCLIBaseURL(baseURL string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return "http://127.0.0.1:11435"
	}
	return baseURL
}

// cliClientName is the name the CLI gives itself in X-Tiiny-Client. With the
// admin token (or in open mode) the bridge keys the caller's route mode on
// it, so "route cli auto" changes what the CLI itself may reach.
const cliClientName = "cli"

// cliMaxResponseBytes bounds every reply the remote CLI reads in one piece
// (4 MiB, like the local hook). A larger reply is an error, not a silent cut.
const cliMaxResponseBytes = 4 << 20

// cliMaxStreamLineBytes bounds one line of a streamed reply (logs --follow).
const cliMaxStreamLineBytes = 256 << 10

func setCLIRequestIdentity(req *http.Request, token string) {
	req.Header.Set("X-Tiiny-Client", cliClientName)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

// cliRequestTimeout bounds a whole request. A pull or a load runs for minutes
// to hours: giving up would close the connection, and the bridge would then
// cancel it too. The bridge bounds the wait itself (--hf-timeout).
func cliRequestTimeout(path string) time.Duration {
	if isLongRunningAdminRoute(path) {
		return 0
	}
	return 120 * time.Second
}

func newCLIRequestFunc(baseURL, token string) cliRequestFunc {
	return func(method, path string, body any) (int, []byte, error) {
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, baseURL+path, reader)
		if err != nil {
			return 0, nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		setCLIRequestIdentity(req, token)
		resp, err := (&http.Client{Timeout: cliRequestTimeout(path)}).Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		if path == "/router/hf/ollama/pull" && resp.StatusCode < http.StatusBadRequest {
			return readCLIPullProgress(resp.Body)
		}
		raw, err := readCLIResponseBody(resp.Body)
		return resp.StatusCode, raw, err
	}
}

// readCLIPullProgress follows a streamed pull, shows each new status on
// stderr and returns the last line. The HTTP status was sent before the
// download started, so a pull that failed later is returned as 502.
func readCLIPullProgress(body io.Reader) (int, []byte, error) {
	progress := hfPullProgress{onStatus: func(status string) { fmt.Fprintln(os.Stderr, status) }}
	_, err := io.Copy(&progress, body)
	progress.endLine()
	switch {
	case progress.failed:
		return http.StatusBadGateway, progress.last, nil
	case err != nil:
		return 0, nil, err
	case !progress.succeeded():
		return 0, nil, errors.New("the pull ended before the download was complete")
	}
	return http.StatusOK, progress.last, nil
}

// readCLIResponseBody reads a whole reply of at most cliMaxResponseBytes.
func readCLIResponseBody(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, cliMaxResponseBytes+1))
	if err == nil && len(raw) > cliMaxResponseBytes {
		return nil, fmt.Errorf("response larger than %d bytes", cliMaxResponseBytes)
	}
	return raw, err
}

// hfUploadUnavailableMessage replaces the hf-upload command. It posted the file
// to /webapp/9891 on the bridge, a path the bridge refuses because OpenWebUI
// is a private backend, so it could only fail, and only after hashing a
// multi-gigabyte file.
const hfUploadUnavailableMessage = "hf-upload is not available: the bridge has no upload path for local GGUF files. " +
	"Pull a single-file GGUF repository with: hf-pull hf.co/<owner>/<repo>[:<quant>]"

func runCLISpecialCommand(baseURL, token, command string, args []string) (int, bool) {
	switch command {
	case "local-hook":
		return runLocalHookCommand(baseURL, os.Stdin, os.Stdout), true
	case "local-install":
		return runLocalInstall(), true
	case "local-status":
		return runLocalStatus(), true
	case "local-session-start":
		return runLocalSessionStart(os.Stdout), true
	case "local":
		return runLocalControl(args), true
	case "runner":
		return runRunnerCLI(args), true
	case "mcp-sync":
		return runMCPSync(baseURL, token, args), true
	case "hf-upload":
		fmt.Fprintln(os.Stderr, hfUploadUnavailableMessage)
		return 1, true
	default:
		return 0, false
	}
}

// errCodexConfigUpToDate is what mergeCodexConfigFile returns when the config
// already has a [profiles.tiiny] table: nothing was written, not even a
// backup. Only the table's presence is checked, not its contents.
var errCodexConfigUpToDate = errors.New("codex config already has the tiiny profile")

// mergeCodexConfigFile writes the snippet into the config at path. created
// reports that the file did not exist before, so no backup was written. kept
// lists the headers of the snippet's tables that the file already had: those
// stay as they are.
func mergeCodexConfigFile(path, snippet string) (created bool, kept []string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, nil, err
	}
	existing, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return true, nil, os.WriteFile(path, []byte(snippet), 0600)
	}
	if err != nil {
		return false, nil, err
	}
	if strings.Contains(string(existing), "[profiles.tiiny]") {
		return false, nil, errCodexConfigUpToDate
	}
	snippet, kept, err = withoutDefinedTables(snippet, string(existing))
	if err != nil {
		return false, nil, err
	}
	// The backup comes first: without it the config is not touched.
	if err := os.WriteFile(path+".bak", existing, 0600); err != nil {
		return false, nil, fmt.Errorf("write backup %s.bak: %w", path, err)
	}
	return false, kept, os.WriteFile(path, []byte(mergeCodexConfig(string(existing), snippet)), 0600)
}

// mergeCodexConfig adds the generated snippet to an existing config.toml.
// Tables are appended. Top-level keys of the snippet (mode "default") must
// not be appended: after the file's last table TOML reads them as keys of
// that table. They replace the same keys in the file's top-level part.
func mergeCodexConfig(existing, snippet string) string {
	newTop, newTables := splitTOMLTopLevel(snippet)
	replaced := map[string]bool{}
	for _, statement := range newTop {
		if statement.key != "" {
			replaced[statement.key] = true
		}
	}
	if len(replaced) == 0 {
		return strings.TrimRight(existing, "\n") + "\n\n" + snippet
	}
	oldTop, oldTables := splitTOMLTopLevel(existing)
	var top strings.Builder
	for _, statement := range oldTop {
		if !replaced[statement.key] {
			top.WriteString(statement.text)
		}
	}
	for _, statement := range newTop {
		top.WriteString(statement.text)
	}
	parts := []string{}
	for _, part := range []string{top.String(), oldTables, newTables} {
		if part = strings.Trim(part, "\n"); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// tomlStatement is one item of a TOML document's top-level part: a
// key/value pair with all its lines, a comment or a blank line.
type tomlStatement struct {
	text string // with line breaks
	key  string // text before "=", empty for comments and blank lines
}

// splitTOMLTopLevel separates the statements before the first table header
// from the rest of the document. A "[" that opens a multi-line array or
// sits inside a string is not a table header.
func splitTOMLTopLevel(doc string) (top []tomlStatement, tables string) {
	offset, multi, depth := 0, "", 0
	var current *tomlStatement
	for offset < len(doc) {
		line := doc[offset:]
		if end := strings.IndexByte(line, '\n'); end >= 0 {
			line = line[:end+1]
		}
		if current == nil {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") {
				return top, doc[offset:]
			}
			top = append(top, tomlStatement{})
			current = &top[len(top)-1]
			if name, _, isPair := strings.Cut(trimmed, "="); isPair && !strings.HasPrefix(trimmed, "#") {
				current.key = strings.TrimSpace(name)
			}
		}
		current.text += line
		offset += len(line)
		if multi, depth = scanTOMLLine(line, multi, depth); multi == "" && depth <= 0 {
			current, depth = nil, 0
		}
	}
	return top, ""
}

// scanTOMLLine follows strings, comments and brackets through one line. It
// returns the delimiter of a multi-line string that is still open, and how
// many "[" are still open.
func scanTOMLLine(line, multi string, depth int) (string, int) {
	for i := 0; i < len(line); i++ {
		rest := line[i:]
		switch {
		case multi != "":
			if strings.HasPrefix(rest, multi) {
				multi, i = "", i+2
			} else if rest[0] == '\\' && multi == `"""` {
				i++
			}
		case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, `'''`):
			multi, i = rest[:3], i+2
		case rest[0] == '"':
			i += tomlBasicStringEnd(rest)
		case rest[0] == '\'':
			if end := strings.IndexByte(rest[1:], '\''); end >= 0 {
				i += end + 1
			}
		case rest[0] == '#':
			return multi, depth
		case rest[0] == '[':
			depth++
		case rest[0] == ']':
			depth--
		}
	}
	return multi, depth
}

// tomlBasicStringEnd returns the index of the quote that closes the basic
// string starting at s[0], or the last index of s when it is not closed.
func tomlBasicStringEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return len(s) - 1
}

func printCLIHelp() {
	fmt.Println(`tiiny-bridge --cli --url http://192.168.1.1:11435 [--token <tok>] <command> [args]
Commands:
  health | doctor | about | donate | status | npu | stats [--days N] | logs [filter]
  models | load <id> | unload <id> | unload-all
  hf-models | hf-pull [--skip-preflight] <hf.co/owner/repo[:quant]> | hf-del <id>
  hf-ps | hf-mem | hf-load <id> [keep_alive] | hf-unload <id|--all>
  ask <model> <prompt...> | modeltest <suite> <m1,m2>
  client-config <codex|claude|opencode|mcp> [model]
  route [client [local|cloud|auto] [duration]]
  use <local|cloud|auto> --tools <name[,name...]> [--for 2h]
  local on [--for 2h] | local off | local-install | local-status | local-hook
  claude-tiiny [claude args...]
  mcp-sync [--url URL] [--scope user|project|local] [--print [--show-token]] [--client NAME] [--force] [--quiet] | --install-hook | --uninstall-hook   (PC only)
  power [on|off] | apps | webapp-start <name> | webapp-stop <name>
  ext-mcp-list | ext-mcp-add <name> <url> --network lan|public [--timeout N] [--pin-all | --pin tool[:noapprove],...] [--token-file f | --token-stdin] | ext-mcp-refresh <name> | ext-mcp-pin <name> tool:sha256[:noapprove]... | ext-mcp-rm <name>
  runner --config <file> [--listen ip:port] [--allow-from ips] [--token-file f] [--approve tty|deny|bridge]   (PC only)`)
}

func parseCLIUseArgs(args []string) (mode string, clients []string, duration string, err error) {
	if len(args) == 0 {
		return "", nil, "", fmt.Errorf("usage: use <local|cloud|auto> --tools <name[,name...]> [--for 2h]")
	}
	mode, err = normalizeRouteMode(args[0])
	if err != nil {
		return "", nil, "", err
	}
	for index := 1; index < len(args); index++ {
		switch {
		case args[index] == "--tools" && index+1 < len(args):
			index++
			clients = append(clients, splitCommaList(args[index])...)
		case strings.HasPrefix(args[index], "--tools="):
			clients = append(clients, splitCommaList(strings.TrimPrefix(args[index], "--tools="))...)
		case args[index] == "--for" && index+1 < len(args):
			index++
			duration = args[index]
		case strings.HasPrefix(args[index], "--for="):
			duration = strings.TrimPrefix(args[index], "--for=")
		default:
			return "", nil, "", fmt.Errorf("unknown use option %q", args[index])
		}
	}
	clients = uniqueNonEmptyStrings(clients)
	if len(clients) == 0 {
		return "", nil, "", fmt.Errorf("--tools is required")
	}
	if _, err := parseRouteExpiry(duration); err != nil && duration != "" {
		return "", nil, "", err
	}
	return mode, clients, duration, nil
}

func splitCommaList(value string) []string {
	return strings.Split(strings.TrimSpace(value), ",")
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(strings.ToLower(value))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func runCLIUseSwitch(do func(string, string, any) (int, []byte, error), mode string, clients []string, duration string) cliResult {
	changes := make([]map[string]any, 0, len(clients))
	for _, client := range clients {
		code, raw, err := do(http.MethodGet, "/router/route?client="+url.QueryEscape(client), nil)
		if err != nil || code >= http.StatusBadRequest {
			return cliResult{code: code, raw: raw, err: err}
		}

		var previous ClientRoute
		_ = json.Unmarshal(raw, &previous)
		payload := map[string]any{"client": client, "mode": mode}
		if duration != "" {
			payload["for"] = duration
		}
		code, raw, err = do(http.MethodPost, "/router/route", payload)
		if err != nil || code >= http.StatusBadRequest {
			return cliResult{code: code, raw: raw, err: err}
		}
		var current ClientRoute
		_ = json.Unmarshal(raw, &current)
		changes = append(changes, map[string]any{
			"client":       client,
			"previous":     previous.Mode,
			"current":      current.Mode,
			"expires_at":   current.ExpiresAt,
			"undo_command": "tiiny-bridge cli use " + previous.Mode + " --tools " + client,
		})
	}
	raw, _ := json.MarshalIndent(map[string]any{
		"changes": changes,
		"note":    "Undo commands restore the previous mode without restoring a previous temporary TTL.",
	}, "", "  ")
	return cliResult{code: http.StatusOK, raw: raw}
}

func buildClaudeTiinyCommand(baseURL, token string, args []string) (*exec.Cmd, error) {
	if strings.HasPrefix(strings.TrimSpace(token), "sk-ant-oat") {
		return nil, fmt.Errorf("Claude subscription OAuth tokens are not accepted by claude-tiiny")
	}
	binary := strings.TrimSpace(os.Getenv("CLAUDE_BIN"))
	if binary == "" {
		binary = "claude"
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, fmt.Errorf("Claude CLI not found (%s): %w", binary, err)
	}
	command := exec.Command(path, args...)
	environment := os.Environ()
	remove := map[string]bool{
		"ANTHROPIC_BASE_URL": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_API_KEY": true,
		"CLAUDE_CODE_USE_BEDROCK": true, "CLAUDE_CODE_USE_VERTEX": true, "CLAUDE_CODE_USE_FOUNDRY": true,
	}
	filtered := environment[:0]
	for _, entry := range environment {
		key := strings.SplitN(entry, "=", 2)[0]
		if !remove[key] {
			filtered = append(filtered, entry)
		}
	}
	command.Env = append(filtered,
		"ANTHROPIC_BASE_URL="+strings.TrimRight(baseURL, "/")+"/anthropic",
		"ANTHROPIC_AUTH_TOKEN="+token,
	)
	return command, nil
}

func followSSELogs(streamURL, token string) int {
	req, err := http.NewRequest(http.MethodGet, streamURL, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "request: %v\n", err)
		return 1
	}
	setCLIRequestIdentity(req, token)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stream error: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "stream HTTP %d\n", resp.StatusCode)
		return 1
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1024), cliMaxStreamLineBytes)
	for sc.Scan() {
		ln := sc.Text()
		if strings.HasPrefix(ln, "data:") {
			fmt.Println(strings.TrimSpace(strings.TrimPrefix(ln, "data:")))
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "stream error: %v\n", err)
		return 1
	}
	return 0
}
