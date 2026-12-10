package main

import (
	"strings"
	"testing"
)

// Every tool that runs a chat model says in its schema that an hf.co/ model
// can be named, so an MCP client knows it may pick one.
func TestHFMCPToolSchemasMentionHFModels(t *testing.T) {
	tools := append(mcpToolList(), mcpLocalTokenToolDefs()...)
	checked := 0
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		schema, _ := tool["inputSchema"].(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		prop, _ := props["model"].(map[string]any)
		if name == "tiiny_model_test" {
			prop, _ = props["models"].(map[string]any)
		}
		if !hfSchemaTool(name) {
			continue
		}
		checked++
		if desc, _ := prop["description"].(string); !strings.Contains(desc, "hf.co/") {
			t.Errorf("%s: model description %q does not mention hf.co/ models", name, desc)
		}
	}
	if checked < 9 {
		t.Fatalf("checked %d chat tools, want at least 9", checked)
	}
}

func hfSchemaTool(name string) bool {
	switch name {
	case "tiiny_chat", "agent_run", "tiiny_model_test":
		return true
	}
	return strings.HasPrefix(name, "local_") && name != "local_agent_task"
}
