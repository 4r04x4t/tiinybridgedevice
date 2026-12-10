package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The old in-memory external MCP registry was never wired to anything. It is
// gone, so the real registry (ext_mcp_*.go) cannot be confused with it.
func TestDeadExternalMCPRegistryStubsAreGone(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	dead := []string{"registerExternalMCP", "listExternalMCP", "extMCPServers", "ExternalMCPServer struct"}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range dead {
			if strings.Contains(string(raw), name) {
				t.Errorf("%s still defines or uses the dead stub %s", file, name)
			}
		}
	}
}
