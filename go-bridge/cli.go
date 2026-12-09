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

type cliCommand struct {
	usage string
	run   func(doReq func(string, string, any) (int, []byte, error), rest []string) (cliResult, int)
}

func runRemoteCLI(baseURL, token string, args []string) int {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:11435"
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printCLIHelp()
		return 0
	}

	client := &http.Client{Timeout: 120 * time.Second}
	doReq := func(method, path string, body any) (int, []byte, error) {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, baseURL+path, rdr)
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

	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "local-hook":
		return runLocalHookCommand(baseURL, os.Stdin, os.Stdout)
	case "local-install":
		return runLocalInstall()
	case "local-status":
		return runLocalStatus()
	case "local-session-start":
		return runLocalSessionStart(os.Stdout)
	case "local":
		return runLocalControl(rest)
	}
	if cmd == "hf-upload" {
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: hf-upload <local_merged.gguf> <model_name>")
			return 2
		}
		return runCLIUploadGGUF(baseURL, token, rest[0], rest[1])
	}

	table := map[string]cliCommand{
		"health": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/health", nil)
			return cliResult{c, b, e}, -1
		}},
		"doctor": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/router/selftest", nil)
			return cliResult{c, b, e}, -1
		}},
		"about": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/router/about", nil)
			return cliResult{c, b, e}, -1
		}},
		"donate": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/router/about", nil)
			return cliResult{c, b, e}, -1
		}},
		"modeltest": {usage: "modeltest <smoke|multilingual|coding|reasoning> <model1,model2,...>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 2 {
				return cliResult{}, 2
			}
			models := strings.Split(r[1], ",")
			c, b, e := do(http.MethodPost, "/router/modeltest", map[string]any{"suite": r[0], "models": models})
			return cliResult{c, b, e}, -1
		}},
		"status": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/api/v1/sys/status", nil)
			return cliResult{c, b, e}, -1
		}},
		"npu": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/api/v1/npu/status", nil)
			return cliResult{c, b, e}, -1
		}},
		"stats": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/stats", nil)
			return cliResult{c, b, e}, -1
		}},
		"logs": {run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			follow := false
			level := ""
			var terms []string
			for _, arg := range r {
				switch {
				case arg == "--follow" || arg == "-f":
					follow = true
				case strings.HasPrefix(arg, "--level="):
					level = strings.TrimPrefix(arg, "--level=")
				default:
					terms = append(terms, arg)
				}
			}
			if follow {
				q := "?"
				if level != "" {
					q += "level=" + url.QueryEscape(level)
				}
				return cliResult{code: followSSELogs(baseURL+"/router/logs/stream"+q, token)}, 0
			}
			q := "?format=text"
			if level != "" {
				q += "&level=" + url.QueryEscape(level)
			}
			if len(terms) > 0 {
				q += "&filter=" + url.QueryEscape(strings.Join(terms, " "))
			}
			c, b, e := do(http.MethodGet, "/router/logs"+q, nil)
			return cliResult{c, b, e}, -1
		}},
		"models": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/api/v1/models", nil)
			return cliResult{c, b, e}, -1
		}},
		"load": {usage: "load <model_id>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/api/v1/models/"+r[0]+"/start", map[string]any{})
			return cliResult{c, b, e}, -1
		}},
		"unload": {usage: "unload <model_id>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/api/v1/models/"+r[0]+"/stop", map[string]any{})
			return cliResult{c, b, e}, -1
		}},
		"unload-all": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodPost, "/api/v1/models/unload_all", map[string]any{})
			return cliResult{c, b, e}, -1
		}},
		"hf-models": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/router/hf/ollama/models", nil)
			return cliResult{c, b, e}, -1
		}},
		"hf-pull": {usage: "hf-pull <hf.co/owner/repo[:quant]>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/router/hf/ollama/pull", map[string]any{"model": r[0], "stream": false})
			return cliResult{c, b, e}, -1
		}},
		"hf-del": {usage: "hf-del <hf.co/owner/repo:tag>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodDelete, "/router/hf/ollama/delete", map[string]any{"name": r[0]})
			return cliResult{c, b, e}, -1
		}},
		"ask": {usage: "ask <model> <prompt...>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 2 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/v1/chat/completions", map[string]any{
				"model":    r[0],
				"messages": []map[string]string{{"role": "user", "content": strings.Join(r[1:], " ")}},
				"stream":   false,
			})
			return cliResult{c, b, e}, -1
		}},
		"client-config": {usage: "client-config <codex|claude|opencode|mcp> [model]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			q := "?client=" + url.QueryEscape(r[0]) + "&format=raw"
			if len(r) > 1 {
				q += "&model=" + url.QueryEscape(r[1])
			}
			c, b, e := do(http.MethodGet, "/router/client-config"+q, nil)
			return cliResult{c, b, e}, -1
		}},
		"route": {usage: "route [client [local|cloud|auto] [duration]]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) == 0 {
				c, b, e := do(http.MethodGet, "/router/route", nil)
				return cliResult{c, b, e}, -1
			}
			if len(r) == 1 {
				c, b, e := do(http.MethodGet, "/router/route?client="+url.QueryEscape(r[0]), nil)
				return cliResult{c, b, e}, -1
			}
			if len(r) > 3 {
				return cliResult{}, 2
			}
			mode, err := normalizeRouteMode(r[1])
			if err != nil {
				return cliResult{code: http.StatusBadRequest, raw: []byte(err.Error())}, -1
			}
			body := map[string]any{"client": r[0], "mode": mode}
			if len(r) == 3 {
				body["for"] = r[2]
			}
			c, b, e := do(http.MethodPost, "/router/route", body)
			return cliResult{c, b, e}, -1
		}},
		"claude-tiiny": {usage: "claude-tiiny [claude args...]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			command, err := buildClaudeTiinyCommand(baseURL, token, r)
			if err != nil {
				return cliResult{code: 2, raw: []byte(err.Error()), err: err}, -1
			}
			command.Stdin = os.Stdin
			command.Stdout = os.Stdout
			command.Stderr = os.Stderr
			err = command.Run()
			if err == nil {
				return cliResult{code: 0}, -1
			}
			exitCode := 1
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			}
			return cliResult{code: exitCode, err: err}, -1
		}},
		"use": {usage: "use <local|cloud|auto> --tools <name[,name...]> [--for 2h]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			mode, clients, duration, err := parseCLIUseArgs(r)
			if err != nil {
				return cliResult{code: http.StatusBadRequest, raw: []byte(err.Error())}, 2
			}
			return runCLIUseSwitch(do, mode, clients, duration), -1
		}},
		"power": {run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) == 0 {
				c, b, e := do(http.MethodGet, "/api/v1/sys/ac_power/", nil)
				return cliResult{c, b, e}, -1
			}
			on := strings.EqualFold(r[0], "on") || r[0] == "true"
			c, b, e := do(http.MethodPost, "/api/v1/sys/ac_power/", map[string]bool{"ac_power": on, "enabled": on})
			return cliResult{c, b, e}, -1
		}},
		"apps": {run: func(do func(string, string, any) (int, []byte, error), _ []string) (cliResult, int) {
			c, b, e := do(http.MethodGet, "/api/v1/webapp/", nil)
			return cliResult{c, b, e}, -1
		}},
		"webapp-start": {usage: "webapp-start <app_container_name>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/api/v1/webapp/start", map[string]string{"app_container_name": r[0]})
			return cliResult{c, b, e}, -1
		}},
		"webapp-stop": {usage: "webapp-stop <app_container_name>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 1 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/api/v1/webapp/stop", map[string]string{"app_container_name": r[0]})
			return cliResult{c, b, e}, -1
		}},
		"token": {usage: "token [--ttl 1h] [--name claude-laptop] [--cloud]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			ttl := "1h"
			name := "cli-ephemeral"
			cloud := false
			for i := 0; i < len(r); i++ {
				switch r[i] {
				case "--ttl":
					if i+1 < len(r) {
						ttl = r[i+1]
						i++
					}
				case "--name":
					if i+1 < len(r) {
						name = r[i+1]
						i++
					}
				case "--cloud":
					cloud = true
				}
			}
			c, b, e := do(http.MethodPost, "/router/tokens/ephemeral?format=raw", map[string]any{"name": name, "ttl": ttl, "cloud": cloud, "format": "raw"})
			return cliResult{c, b, e}, -1
		}},
		"agent": {usage: "agent <name> <task...>", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			if len(r) < 2 {
				return cliResult{}, 2
			}
			c, b, e := do(http.MethodPost, "/v1/chat/completions", map[string]any{
				"model":    "tiiny-agent:" + r[0],
				"messages": []map[string]string{{"role": "user", "content": strings.Join(r[1:], " ")}},
			})
			return cliResult{c, b, e}, -1
		}},
		"codex-setup": {usage: "codex-setup [--mode profile|default] [--config ~/.codex/config.toml]", run: func(do func(string, string, any) (int, []byte, error), r []string) (cliResult, int) {
			mode := "profile"
			cfgPath := ""
			for i := 0; i < len(r); i++ {
				if r[i] == "--mode" && i+1 < len(r) {
					mode = r[i+1]
					i++
				} else if r[i] == "--config" && i+1 < len(r) {
					cfgPath = r[i+1]
					i++
				}
			}
			c, b, e := do(http.MethodGet, "/router/client-config?client=codex&format=raw&mode="+url.QueryEscape(mode), nil)
			if e != nil || c >= 400 {
				return cliResult{c, b, e}, -1
			}
			if cfgPath == "" {
				if home, err := os.UserHomeDir(); err == nil {
					cfgPath = filepath.Join(home, ".codex", "config.toml")
				}
			}
			if err := mergeCodexConfigFile(cfgPath, string(b)); err != nil {
				return cliResult{500, nil, err}, 1
			}
			return cliResult{200, []byte(fmt.Sprintf("Merged Codex %s config into %s (backup: %s.bak)\n", mode, cfgPath, cfgPath)), nil}, 0
		}},
	}

	spec, ok := table[cmd]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		printCLIHelp()
		return 2
	}
	res, exitEarly := spec.run(doReq, rest)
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
