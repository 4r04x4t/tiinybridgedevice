package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// GET /router/hf/memory shows the RAM, what is loaded and running, and what
// each make-room mode could free; it frees nothing.
func TestHFMemoryOverview(t *testing.T) {
	fake := newRoomFake()
	bridge := newRoomBridge(t, fake, "")
	rec := serveLAN(bridge, http.MethodGet, "/router/hf/memory", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got hfMemoryOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TiinyRAM.Total != 33342300160 || got.TiinyRAM.Free != 3342300160 {
		t.Fatalf("ram = %+v", got.TiinyRAM)
	}
	if len(got.OllamaLoaded) != 2 || got.OllamaLoaded[0].Name != "hf.co/b/early:Q4" {
		t.Fatalf("ollama = %+v", got.OllamaLoaded)
	}
	if strings.Join(got.NPURunning, ",") != "Qwen-native" || got.MakeRoomMode != hfMakeRoomOllama {
		t.Fatalf("npu %v mode %q", got.NPURunning, got.MakeRoomMode)
	}
	all, _ := got.CouldFree["all"].(map[string]any)
	if apps, _ := all["webapps"].([]any); len(apps) != 1 || apps[0] != "wa-comfy" {
		t.Fatalf("could_free.all = %v", all)
	}
	if fake.callList() != "" {
		t.Fatalf("the overview freed something: %q", fake.callList())
	}
	text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_memory", nil))
	if isError || !strings.Contains(text, "could_free") || !mcpToolNeedsAdmin("tiiny_memory", nil) {
		t.Fatalf("tiiny_memory: isError=%v %q", isError, text)
	}
}
