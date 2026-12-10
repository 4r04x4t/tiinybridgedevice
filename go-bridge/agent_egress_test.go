package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedModel answers each chat request with the next reply and records the
// request bodies, so a test can see which tools an agent was offered.
type scriptedModel struct {
	mu      sync.Mutex
	replies []string
	bodies  []string
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.bodies = append(m.bodies, string(raw))
	reply := `{"choices":[{"message":{"content":"done"}}],"usage":{"total_tokens":1}}`
	if len(m.replies) > 0 {
		reply, m.replies = m.replies[0], m.replies[1:]
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(reply))
}

func (m *scriptedModel) requestBodies() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.bodies, "\n")
}

func toolCallReply(name, args string) string {
	raw, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{
			"content": "",
			"tool_calls": []map[string]any{{
				"id": "call_1", "type": "function",
				"function": map[string]any{"name": name, "arguments": args},
			}},
		}}},
		"usage": map[string]any{"total_tokens": 1},
	})
	return string(raw)
}

func newScriptedAgentBridge(t *testing.T, cfg Config, replies ...string) (*Bridge, *scriptedModel) {
	t.Helper()
	model := &scriptedModel{replies: replies}
	server := httptest.NewServer(model)
	t.Cleanup(server.Close)
	cfg.OpenAIUpstream = server.URL + "/v1"
	cfg.DefaultModel = "m"
	return newRouteTestBridge(t, cfg), model
}

var webEgressAgent = AgentDefinition{Name: "fetcher", Tools: []string{"http_request", "web_search", "web_fetch"}, Egress: "web"}

const egressProbeArgs = `{"url":"http://allowed.example/"}`

func assertEgressBlocked(t *testing.T, bridge *Bridge, ctx context.Context, why string) {
	t.Helper()
	out := bridge.executeAgentTool(ctx, webEgressAgent, "http_request", egressProbeArgs)
	if !strings.Contains(out, "egress policy") {
		t.Fatalf("%s: a web tool was not blocked: %s", why, out)
	}
}

func TestGlobalOfflineModeBlocksAgentWebTools(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{OfflineMode: true})
	assertEgressBlocked(t, bridge, context.Background(), "--offline")
	for _, schema := range bridge.buildAgentToolSchemas(webEgressAgent) {
		raw, _ := json.Marshal(schema)
		t.Fatalf("offline mode still offers a web tool to the model: %s", raw)
	}
}

func TestRequestPinnedToLocalBlocksAgentWebTools(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
	if _, err := bridge.routes.Set("codex", "local", ""); err != nil {
		t.Fatal(err)
	}
	authenticated := func(token, egressHeader string) context.Context {
		req := httptest.NewRequest(http.MethodPost, "/a2a/tasks", strings.NewReader(`{}`))
		req.RemoteAddr = "192.168.1.98:40000"
		req.Header.Set("Authorization", "Bearer "+token)
		if egressHeader != "" {
			req.Header.Set("X-EGRESS", egressHeader)
		}
		if handled := bridge.handleBridgeAuthentication(httptest.NewRecorder(), req); handled {
			t.Fatal("request was rejected")
		}
		return req.Context()
	}
	assertEgressBlocked(t, bridge, authenticated("client-token", ""), "client in local route mode")
	if _, err := bridge.routes.Set("codex", "auto", ""); err != nil {
		t.Fatal(err)
	}
	out := bridge.executeAgentTool(authenticated("client-token", ""), webEgressAgent, "http_request", egressProbeArgs)
	if strings.Contains(out, "egress policy") {
		t.Fatalf("a client in auto route mode lost its web tools: %s", out)
	}
	assertEgressBlocked(t, bridge, authenticated("client-token", "local"), "X-EGRESS: local")
}

func TestNestedAgentRunInheritsTheParentsLocalEgress(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{},
		toolCallReply("agent_run", `{"agent":"fetcher","task":"fetch it"}`),
		toolCallReply("http_request", egressProbeArgs),
	)
	bridge.agents.Upsert(AgentDefinition{Name: "parent", Tools: []string{"agent_run"}, Egress: "local", MaxSteps: 2})
	bridge.agents.Upsert(webEgressAgent)
	if _, err := bridge.runAgentLoop(withAgentAdmin(context.Background()), "parent", "delegate", "", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, trace := range bridge.agents.ListTraces() {
		if trace.Agent != "fetcher" {
			continue
		}
		// The first step is the notice that lists the removed tools; the tool
		// call itself must still be refused.
		for _, step := range trace.Steps {
			if step.Kind == "tool" && strings.Contains(step.Output, "egress policy") {
				return
			}
		}
		t.Fatalf("the nested agent reached the web under a local parent: %+v", trace.Steps)
	}
	t.Fatal("the nested agent did not run")
}

func TestAgentPatternInheritsTheRequestsLocalEgress(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	req := httptest.NewRequest(http.MethodPost, "/router/agents/pattern", strings.NewReader(`{"pattern":"debate_verify","task":"compare"}`))
	req.RemoteAddr = "192.168.1.99:40000"
	req.Header.Set("Authorization", "Bearer admin-token")
	req.Header.Set("X-EGRESS", "local")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pattern = %d %s", rec.Code, rec.Body.String())
	}
	if bodies := model.requestBodies(); bodies == "" || strings.Contains(bodies, `"web_search"`) {
		t.Fatalf("a pattern under X-EGRESS: local offered web tools to its agents: %.300s", bodies)
	}
}

func TestDurableJobKeepsTheCreatorsLocalEgress(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge, model := newScriptedAgentBridge(t, Config{})
	job := bridge.startDurableAgentJob(withLocalEgress(context.Background()), "research", "look it up", "")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && model.requestBodies() == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if job.Egress != "local" {
		t.Fatalf("job egress = %q, want local", job.Egress)
	}
	if bodies := model.requestBodies(); bodies == "" || strings.Contains(bodies, `"web_search"`) {
		t.Fatalf("a job created under local egress offered web tools: %.300s", bodies)
	}
}

func TestAgentHTTPRequestChecksEveryRedirectHop(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "allowed.example" {
			http.Redirect(w, r, "http://other.example/secret", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("LEAKED from " + r.Host))
	}))
	defer target.Close()
	previous := agentHTTPClientFor
	t.Cleanup(func() { agentHTTPClientFor = previous })
	agentHTTPClientFor = func(host string) *http.Client {
		client := previous(host)
		// Keep the production redirect policy; only send every dial to the
		// local test server instead of the public internet.
		client.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		}}
		return client
	}
	def := AgentDefinition{Name: "fetcher", Tools: []string{"http_request"}, Egress: "web", HTTPHosts: []string{"allowed.example"}}
	out := executeAgentHTTPTool(context.Background(), def, `{"url":"http://allowed.example/start"}`)
	if strings.Contains(out, "LEAKED") || !strings.Contains(out, "redirect outside allowed.example is blocked") {
		t.Fatalf("a redirect left the http_hosts allowlist: %s", out)
	}
}
