package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// local_* tools in --mcp-stdio --mcp-url mode chat through the remote
// bridge's /v1/chat/completions; its error comes back as code and message,
// not as a raw JSON body.
func TestHFRemoteLocalToolErrorIsClear(t *testing.T) {
	fake := &fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	remote := httptest.NewServer(bridge)
	t.Cleanup(remote.Close)
	_, err := runRemoteChatCompletions(context.Background(), remote.Client(), remote.URL+"/mcp", "", hfTestModel, "", "hi", 0)
	if err == nil || !strings.HasPrefix(err.Error(), "model_not_found: ") || !strings.Contains(err.Error(), "hf-pull") ||
		strings.Contains(err.Error(), `{"error"`) {
		t.Fatalf("error = %v, want model_not_found with the pull hint and no raw JSON", err)
	}

	fake.mu.Lock()
	fake.chatStatus = 0
	fake.mu.Unlock()
	reply, err := runRemoteChatCompletions(context.Background(), remote.Client(), remote.URL+"/mcp", "", hfTestModel, "", "hi", 0)
	if err != nil || reply != "HFOK" {
		t.Fatalf("reply = %q, err = %v", reply, err)
	}
}
