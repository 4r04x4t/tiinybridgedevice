package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMCPHFToolsListedAsAdminSideEffects(t *testing.T) {
	for _, name := range []string{"tiiny_hf_pull", "tiiny_hf_delete"} {
		found := false
		for _, tool := range mcpToolList() {
			if tool["name"] == name {
				found = true
				ann, _ := tool["annotations"].(map[string]any)
				if ann["readOnlyHint"] != false {
					t.Errorf("%s readOnlyHint = %v", name, ann["readOnlyHint"])
				}
			}
		}
		if !found || !mcpToolNeedsAdmin(name, nil) || !mcpAuditedTools[name] {
			t.Errorf("%s: listed=%v admin=%v audited=%v", name, found, mcpToolNeedsAdmin(name, nil), mcpAuditedTools[name])
		}
	}
}

func TestMCPHFToolsForwardToRoutes(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	for _, name := range []string{"tiiny_hf_pull", "tiiny_hf_delete"} {
		res := bridge.executeMCPTool(context.Background(), name, map[string]any{})
		if res["isError"] != true || !strings.Contains(mcpHFToolText(res), "Missing required argument: model") {
			t.Errorf("%s without model: %v", name, res)
		}
		res = bridge.executeMCPTool(context.Background(), name, map[string]any{"model": "hf.co/org/repo:Q4_K_M", "skip_preflight": true})
		if text := mcpHFToolText(res); strings.Contains(text, "Unknown tool") || text == "" {
			t.Errorf("%s did not reach its route: %q", name, text)
		}
	}
}

// newHFPullStreamBridge builds a bridge whose Tiiny answers every pull with
// status 200 and the NDJSON text progress, as Ollama does for a streamed pull.
func newHFPullStreamBridge(t *testing.T, progress string) *Bridge {
	t.Helper()
	fake := &fakeHFDevice{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ollama/api/pull" {
			fake.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(progress))
	}))
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	return newRouteTestBridge(t, Config{DeviceIP: base.Host, OllamaPort: base.Port(), OfflineMode: true,
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: fakeHFSignInSecret})
}

const hfPullLayerLine = `{"status":"pulling dde5aa3fc5ff","digest":"sha256:dde5aa3fc5ff","total":20193773760,"completed":2419700000}` + "\n"

// Ollama answers a streamed pull with 200 before the download starts, so a
// failed one shows only in its last line. The tool must say that it failed.
func TestMCPHFPullReportsAFailedPull(t *testing.T) {
	cases := map[string]struct{ progress, want string }{
		"error line": {`{"status":"pulling manifest"}` + "\n" + `{"error":"pull model manifest: 400: The specified tag is not available"}` + "\n",
			"The specified tag is not available"},
		"cut off": {`{"status":"pulling manifest"}` + "\n" + hfPullLayerLine, "ended before the download was complete"},
		"empty":   {"", "ended before the download was complete"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			bridge := newHFPullStreamBridge(t, tc.progress)
			text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_hf_pull", map[string]any{"model": hfTestModel}))
			if !isError || !strings.Contains(text, tc.want) {
				t.Fatalf("isError=%v text=%q, want an error with %q", isError, text, tc.want)
			}
		})
	}
}

// The tool result of a long download is its outcome and the preflight note,
// not the progress log, which grows to many MB in the router's RAM.
func TestMCPHFPullResultLeavesOutTheProgressLog(t *testing.T) {
	bridge := newHFPullStreamBridge(t, strings.Repeat(hfPullLayerLine, 5000)+`{"status":"success"}`)
	text, isError := hfToolText(t, callMCPTool(t, bridge, "", "tiiny_hf_pull", map[string]any{"model": hfTestModel}))
	if isError || !strings.Contains(text, `{"status":"success"}`) || !strings.Contains(text, preflightSkippedOfflineMode) {
		t.Fatalf("isError=%v text=%.300q", isError, text)
	}
	if len(text) > 1024 {
		t.Fatalf("the tool result holds %d bytes of progress", len(text))
	}
}

// A line without an end must not grow in RAM either.
func TestHFPullProgressBoundsOneLine(t *testing.T) {
	var progress hfPullProgress
	for i := 0; i < 8; i++ {
		_, _ = progress.Write([]byte(strings.Repeat("x", maxHFPullLineBytes/2)))
	}
	if len(progress.line) != maxHFPullLineBytes {
		t.Fatalf("held %d bytes of one line, want at most %d", len(progress.line), maxHFPullLineBytes)
	}
	if _, _ = progress.Write([]byte("\n" + `{"status":"success"}` + "\n")); !progress.succeeded() {
		t.Fatalf("the line after an oversized one was lost: %q", progress.last)
	}
}

func mcpHFToolText(result map[string]any) string {
	content, _ := result["content"].([]map[string]any)
	if len(content) == 0 {
		return ""
	}
	text, _ := content[0]["text"].(string)
	return text
}
