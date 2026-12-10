//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// mcpSyncHookMarker identifies the SessionStart hook mcp-sync installs, so
// install is idempotent and uninstall removes only that hook.
const mcpSyncHookMarker = "mcp-sync --quiet"

// mcpSyncHookTimeout (seconds) bounds the hook; probing alone takes at most
// mcpSyncTotalTimeout, and "|| true" keeps a failure from blocking a session.
const mcpSyncHookTimeout = 10

// mcpSyncExecutable is the binary the hook runs; tests replace it.
var mcpSyncExecutable = os.Executable

func claudeSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "settings.json")
}

func mcpSyncHookCommand() (string, error) {
	exe, err := mcpSyncExecutable()
	if err != nil {
		return "", err
	}
	return strconv.Quote(exe) + " --cli " + mcpSyncHookMarker + " >/dev/null 2>&1 || true", nil
}

func runMCPSyncHook(o mcpSyncOptions) int {
	path := claudeSettingsPath()
	settings, err := readClaudeSettings(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-sync: %v (left unchanged)\n", err)
		return 1
	}
	groups := removeMCPSyncHook(sessionStartGroups(settings))
	verb := "removed from"
	if o.installHook {
		cmd, err := mcpSyncHookCommand()
		if err != nil {
			fmt.Fprintf(os.Stderr, "mcp-sync: %v\n", err)
			return 1
		}
		groups = append(groups, map[string]any{"hooks": []any{
			map[string]any{"type": "command", "command": cmd, "timeout": mcpSyncHookTimeout},
		}})
		verb = "installed in"
	}
	setSessionStartGroups(settings, groups)
	raw, _ := json.MarshalIndent(settings, "", "  ")
	if err := writeFileAtomic(path, append(raw, '\n'), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-sync: write %s: %v\n", path, err)
		return 1
	}
	fmt.Printf("mcp-sync SessionStart hook %s %s\n", verb, path)
	return 0
}

func sessionStartGroups(settings map[string]any) []any {
	hooks, _ := settings["hooks"].(map[string]any)
	groups, _ := hooks["SessionStart"].([]any)
	return groups
}

func setSessionStartGroups(settings map[string]any, groups []any) {
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	if len(groups) == 0 {
		delete(hooks, "SessionStart")
	} else {
		hooks["SessionStart"] = groups
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
		return
	}
	settings["hooks"] = hooks
}

// removeMCPSyncHook drops our hook entries and any group left empty by that;
// every other hook stays as it was.
func removeMCPSyncHook(groups []any) []any {
	out := make([]any, 0, len(groups))
	for _, g := range groups {
		group, ok := g.(map[string]any)
		entries, isList := group["hooks"].([]any)
		if !ok || !isList {
			out = append(out, g)
			continue
		}
		kept := make([]any, 0, len(entries))
		for _, e := range entries {
			if !isMCPSyncHookEntry(e) {
				kept = append(kept, e)
			}
		}
		if len(kept) == 0 && len(entries) > 0 {
			continue
		}
		group["hooks"] = kept
		out = append(out, group)
	}
	return out
}

func isMCPSyncHookEntry(e any) bool {
	entry, _ := e.(map[string]any)
	cmd, _ := entry["command"].(string)
	return strings.Contains(cmd, mcpSyncHookMarker)
}
