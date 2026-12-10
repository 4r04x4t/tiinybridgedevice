package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type ExternalMCPServer struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

var (
	extMCPMu      sync.RWMutex
	extMCPServers = make(map[string]ExternalMCPServer)
)

func registerExternalMCP(s ExternalMCPServer) error {
	u, err := url.Parse(strings.TrimSpace(s.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid external MCP URL")
	}
	extMCPMu.Lock()
	extMCPServers[strings.ToLower(strings.TrimSpace(s.Name))] = s
	extMCPMu.Unlock()
	return nil
}

func listExternalMCP() []ExternalMCPServer {
	extMCPMu.RLock()
	defer extMCPMu.RUnlock()
	out := make([]ExternalMCPServer, 0, len(extMCPServers))
	for _, s := range extMCPServers {
		out = append(out, s)
	}
	return out
}

func executeAgentHTTPTool(ctx context.Context, def AgentDefinition, argsJSON string) string {
	if hasLocalEgress(ctx) || strings.EqualFold(def.Egress, "local") {
		return "error: http_request blocked by egress=local policy"
	}
	var args struct {
		Method string `json:"method"`
		URL    string `json:"url"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || strings.TrimSpace(args.URL) == "" {
		return "error: valid url is required"
	}
	method := strings.ToUpper(strings.TrimSpace(args.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost {
		return "error: only GET and POST methods are allowed"
	}
	u, err := validatePublicFetchURL(args.URL, false)
	if err != nil {
		return "error: " + err.Error()
	}
	host := strings.ToLower(u.Hostname())
	if !agentHTTPHostAllowed(def, host) {
		return fmt.Sprintf("error: host %q is not in agent http_hosts allowlist", host)
	}
	client := agentHTTPClientFor(host)
	var bodyReader io.Reader
	if method == http.MethodPost && args.Body != "" {
		bodyReader = bytes.NewBufferString(args.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return "error: " + err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	return fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, string(raw))
}

// executePCRunnerCommand runs ONLY exact allowlisted commands inside allowDir without a shell (off by default).
func executePCRunnerCommand(ctx context.Context, allowDir string, allowCmds []string, cmdLine string) (string, error) {
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return "", fmt.Errorf("empty command")
	}
	permitted := false
	for _, a := range allowCmds {
		if strings.TrimSpace(a) == trimmed {
			permitted = true
			break
		}
	}
	if !permitted {
		return "", fmt.Errorf("command %q is not in PC runner allowlist", trimmed)
	}
	parts := strings.Fields(trimmed)
	absDir, err := filepath.Abs(allowDir)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)
	cmd.Dir = absDir
	out, err := cmd.CombinedOutput()
	if len(out) > 16*1024 {
		out = out[:16*1024]
	}
	return string(out), err
}

func agentHTTPHostAllowed(def AgentDefinition, host string) bool {
	for _, allowed := range def.HTTPHosts {
		if strings.EqualFold(strings.TrimSpace(allowed), host) {
			return true
		}
	}
	return false
}

// agentHTTPClientFor builds the client of one http_request call. It is pinned
// to the allowlisted host of the first URL, so a redirect cannot carry the
// request to a host outside the agent's http_hosts. Tests replace it to avoid
// the public network.
var agentHTTPClientFor = func(host string) *http.Client {
	return newPinnedHostHTTPClient(20*time.Second, host, false)
}
