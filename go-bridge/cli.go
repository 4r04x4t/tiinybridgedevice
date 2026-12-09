package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

func newCLIRequestFunc(baseURL, token string) cliRequestFunc {
	client := &http.Client{Timeout: 120 * time.Second}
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
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		return resp.StatusCode, raw, err
	}
}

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
	case "hf-upload":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: hf-upload <local_merged.gguf> <model_name>")
			return 2, true
		}
		return runCLIUploadGGUF(baseURL, token, args[0], args[1]), true
	default:
		return 0, false
	}
}

func mergeCodexConfigFile(path, snippet string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	existing, err := os.ReadFile(path)
	if err == nil {
		_ = os.WriteFile(path+".bak", existing, 0600)
		if strings.Contains(string(existing), "[profiles.tiiny]") {
			return nil
		}
		merged := strings.TrimRight(string(existing), "\n") + "\n\n" + snippet
		return os.WriteFile(path, []byte(merged), 0600)
	}
	return os.WriteFile(path, []byte(snippet), 0600)
}

func printCLIHelp() {
	fmt.Println(`tiiny-bridge --cli --url http://192.168.1.1:11435 [--token <tok>] <command> [args]
Commands:
  health | doctor | about | donate | status | npu | stats | logs [filter]
  models | load <id> | unload <id> | unload-all
  hf-models | hf-pull <hf.co/owner/repo> | hf-del <id> | hf-upload <file.gguf> <name>
  ask <model> <prompt...> | modeltest <suite> <m1,m2>
  client-config <codex|claude|opencode|mcp> [model]
  route [client [local|cloud|auto] [duration]]
  use <local|cloud|auto> --tools <name[,name...]> [--for 2h]
  local on [--for 2h] | local off | local-install | local-status | local-hook
  claude-tiiny [claude args...]
  power [on|off] | apps | webapp-start <name> | webapp-stop <name>`)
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
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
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
	sc.Buffer(make([]byte, 1024), 256*1024)
	for sc.Scan() {
		ln := sc.Text()
		if strings.HasPrefix(ln, "data:") {
			fmt.Println(strings.TrimSpace(strings.TrimPrefix(ln, "data:")))
		}
	}
	return 0
}

func runCLIUploadGGUF(baseURL, token, filePath, modelName string) int {
	f, err := os.Open(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open %s: %v\n", filePath, err)
		return 1
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash %s: %v\n", filePath, err)
		return 1
	}
	digest := "sha256:" + hex.EncodeToString(h.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		fmt.Fprintf(os.Stderr, "seek %s: %v\n", filePath, err)
		return 1
	}
	fmt.Printf("Uploading %s (%d bytes, %s)...\n", filePath, size, digest)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/webapp/9891/ollama/api/blobs/"+digest, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "request: %v\n", err)
		return 1
	}
	req.ContentLength = size
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "upload error: %v\n", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "blob upload failed: HTTP %d\n", resp.StatusCode)
		return 1
	}
	createBody, _ := json.Marshal(map[string]any{"model": modelName, "files": map[string]string{filePath: digest}})
	creq, _ := http.NewRequest(http.MethodPost, baseURL+"/webapp/9891/ollama/api/create", bytes.NewReader(createBody))
	creq.Header.Set("Content-Type", "application/json")
	if token != "" {
		creq.Header.Set("Authorization", "Bearer "+token)
	}
	cresp, err := (&http.Client{}).Do(creq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create error: %v\n", err)
		return 1
	}
	defer cresp.Body.Close()
	raw, _ := io.ReadAll(cresp.Body)
	fmt.Println(string(bytes.TrimSpace(raw)))
	if cresp.StatusCode >= 400 {
		return 1
	}
	return 0
}
