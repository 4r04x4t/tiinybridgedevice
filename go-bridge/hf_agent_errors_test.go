package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func hfAgentRunState(bridge *Bridge) *agentLoopState {
	target, host, authKind := bridge.resolveInferenceTarget(hfTestModel, "/v1/chat/completions")
	return &agentLoopState{model: hfTestModel, targetURL: target, hostHeader: host, authKind: authKind}
}

// An agent step on an hf.co/ model that is not pulled, or that has no tool
// support, fails with the clear message, not OpenWebUI's raw JSON.
func TestHFAgentModelErrorsAreClear(t *testing.T) {
	cases := map[string]string{
		owuiNotPulledBody:                       "hf-pull",
		`{"detail":"m does not support tools"}`: "model_no_tools",
	}
	for body, want := range cases {
		fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: body}
		bridge := newFakeHFBridge(t, fake, "", Config{})
		req := map[string]any{"model": hfTestModel, "messages": []map[string]any{{"role": "user", "content": "hi"}}}
		_, err := bridge.callAgentModel(context.Background(), hfAgentRunState(bridge), req)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), `{"detail"`) {
			t.Fatalf("error = %v, want it to mention %q without raw JSON", err, want)
		}
	}
}

func TestHFAgentUnreachableBackendIsUnavailable(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{DeviceIP: "127.0.0.1:1", OllamaPort: "1"})
	bridge.owuiSessionToken = "owui-session"
	req := map[string]any{"model": hfTestModel, "messages": []map[string]any{{"role": "user", "content": "hi"}}}
	_, err := bridge.callAgentModel(context.Background(), hfAgentRunState(bridge), req)
	if err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("error = %v, want the OpenWebUI backend named as not reachable", err)
	}
}
