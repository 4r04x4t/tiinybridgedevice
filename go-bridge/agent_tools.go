package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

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
