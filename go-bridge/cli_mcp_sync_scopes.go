//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// claudeConfigMaxBytes bounds the read of ~/.claude.json and .mcp.json.
const claudeConfigMaxBytes = 16 << 20

// claudeMCPEntryScopes reports in which Claude Code scopes a "tiiny" MCP
// server is configured for the current directory: user (top-level
// mcpServers in ~/.claude.json), local (projects[<cwd>].mcpServers there)
// and project (.mcp.json in the current directory). Read only.
func claudeMCPEntryScopes() map[string]bool {
	found := map[string]bool{}
	cwd, _ := os.Getwd()
	var project struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if readBoundedJSON(filepath.Join(cwd, ".mcp.json"), &project) {
		_, found["project"] = project.MCPServers[mcpSyncServerName]
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return found
	}
	var user struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
		Projects   map[string]struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		} `json:"projects"`
	}
	if readBoundedJSON(filepath.Join(home, ".claude.json"), &user) {
		_, found["user"] = user.MCPServers[mcpSyncServerName]
		_, found["local"] = user.Projects[cwd].MCPServers[mcpSyncServerName]
	}
	return found
}

func readBoundedJSON(path string, v any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, claudeConfigMaxBytes+1))
	if err != nil || len(raw) > claudeConfigMaxBytes {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

// mcpSyncShadowScopes lists the other scopes holding a "tiiny" entry; Claude
// Code prefers a local or project entry over the user one, so they go.
func mcpSyncShadowScopes(target string, present map[string]bool) []string {
	var out []string
	for _, s := range []string{"local", "project", "user"} {
		if s != target && present[s] {
			out = append(out, s)
		}
	}
	return out
}

// readDefaultCLIToken reads ~/.config/tiiny-bridge/token, the token every
// --cli command uses when neither BRIDGE_AUTH_TOKEN nor --token-file (nor
// --token) gave one. A missing file is no token; a file group or others can
// read is refused.
func readDefaultCLIToken() (string, error) {
	dir := mcpSyncConfigDir()
	if dir == "" {
		return "", nil
	}
	path := filepath.Join(dir, mcpSyncTokenName)
	info, err := os.Stat(path)
	if err != nil {
		return "", nil
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by others; run: chmod 600 %s", path, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(trimTokenBytes(raw)), nil
}

func trimTokenBytes(raw []byte) []byte {
	for len(raw) > 0 && (raw[len(raw)-1] == '\n' || raw[len(raw)-1] == '\r' || raw[len(raw)-1] == ' ') {
		raw = raw[:len(raw)-1]
	}
	return raw
}
