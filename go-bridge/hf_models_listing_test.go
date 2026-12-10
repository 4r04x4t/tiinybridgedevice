package main

import (
	"net/http"
	"strings"
	"testing"
)

// When the OpenWebUI listing fails, /v1/models says why the hf.co/ models
// are missing, and the failure is not cached: they come back at once.
func TestHFModelsListingFailureIsReported(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Qwen-native") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Tiiny-OpenWebUI-Error"); !strings.Contains(got, "openwebui_auth_failed") {
		t.Fatalf("X-Tiiny-OpenWebUI-Error = %q", got)
	}
	text, _ := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_list_models", map[string]any{}))
	if !strings.Contains(text, "openwebui_auth_failed") {
		t.Fatalf("tiiny_list_models does not say why hf.co/ models are missing: %q", text)
	}

	fake.mu.Lock()
	fake.signInStatus = 0
	fake.mu.Unlock()
	rec = serveBridge(bridge, http.MethodGet, "/v1/models", "")
	if !strings.Contains(rec.Body.String(), hfTestModel) {
		t.Fatalf("hf.co/ model still missing after OpenWebUI recovered: %s", rec.Body.String())
	}
}
