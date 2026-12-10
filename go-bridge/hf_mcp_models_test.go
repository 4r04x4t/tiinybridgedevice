package main

import (
	"strings"
	"testing"
)

// tiiny_list_models shows the pulled hf.co/ models next to the native ones,
// so an MCP client can pick one, over HTTP /mcp and local --mcp-stdio.
func TestHFMCPListModelsShowsHFModels(t *testing.T) {
	for via, call := range hfMCPCallers {
		fake := &fakeHFDevice{}
		bridge := newFakeHFBridge(t, fake, "", Config{})
		text, isError := hfToolText(t, call(t, bridge, "tiiny_list_models", map[string]any{}))
		if isError || !strings.Contains(text, hfTestModel) || !strings.Contains(text, "Qwen-native") {
			t.Fatalf("%s: isError=%v text=%q", via, isError, text)
		}
		if leak := fake.deviceTokenLeak(); leak != "" {
			t.Fatalf("%s: OpenWebUI path %s received the device token", via, leak)
		}
	}
}
