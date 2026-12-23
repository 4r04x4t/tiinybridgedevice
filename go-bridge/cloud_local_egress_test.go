package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const localEgressClientToken = "test-client-token"

// newLocalEgressBridge serves client "codex", whose token may use the cloud,
// with one fake cloud for both providers and one fake local model server.
func newLocalEgressBridge(t *testing.T, mode string) (bridge *Bridge, cloudLog, localLog *requestLog) {
	t.Helper()
	cloudLog, localLog = &requestLog{}, &requestLog{}
	serve := func(log *requestLog) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.Add(r.Method + " " + r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"local-model"}],"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	cloudURL, localURL := serve(cloudLog), serve(localLog)
	t.Setenv("ANTHROPIC_UPSTREAM_API_KEY", "test-cloud-key")
	t.Setenv("TIINY_ANTHROPIC_CLOUD_URL", cloudURL)
	bridge = newRouteTestBridge(t, Config{
		BridgeToken:            "test-admin-token",
		ClientTokens:           "codex=" + localEgressClientToken + ":cloud=true",
		OpenAIUpstream:         localURL + "/v1",
		AnthropicUp:            localURL,
		CloudOpenAIUpstream:    cloudURL,
		CloudAnthropicUpstream: cloudURL,
		CloudOpenAIAPIKey:      "test-cloud-key",
		CloudAnthropicAPIKey:   "test-cloud-key",
		OfflineMode:            true, // no autoload calls to the local server
	})
	setTestRouteMode(t, bridge, "codex", mode)
	return bridge, cloudLog, localLog
}

func localEgressRequest(bridge *Bridge, method, host, path, body, egress string) *httptest.ResponseRecorder {
	req := lanTestRequest(method, path, strings.NewReader(body))
	if host != "" {
		req.Host = host
	}
	req.Header.Set("Authorization", "Bearer "+localEgressClientToken)
	req.Header.Set("Content-Type", "application/json")
	if egress != "" {
		req.Header.Set("X-EGRESS", egress)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

// "A request with X-EGRESS: local ... never leaves the bridge": the header
// must win over the client's cloud route mode on every path that mode covers.
func TestLocalEgressHeaderWinsOverCloudMode(t *testing.T) {
	const body = `{"model":"local-model","max_tokens":8,"input":"private","prompt":"private","messages":[{"role":"user","content":"private"}]}`
	for path := range cloudAllowedPaths {
		t.Run(path, func(t *testing.T) {
			method := http.MethodPost
			if strings.HasSuffix(path, "/models") {
				method = http.MethodGet
			}
			bridge, cloudLog, _ := newLocalEgressBridge(t, routeModeCloud)
			if rec := localEgressRequest(bridge, method, "", path, body, ""); len(cloudLog.Take()) != 1 {
				t.Fatalf("control: without the header the cloud got nothing: %d %s", rec.Code, rec.Body.String())
			}
			for _, egress := range []string{"local", " Local "} {
				rec := localEgressRequest(bridge, method, "", path, body, egress)
				if hits := cloudLog.Take(); len(hits) != 0 {
					t.Fatalf("X-EGRESS: %q went to the cloud: %q (status %d)", egress, hits, rec.Code)
				}
				if rec.Code != http.StatusOK || strings.HasPrefix(rec.Header().Get("X-Tiiny-Served-By"), "cloud:") {
					t.Fatalf("X-EGRESS: %q = %d %q %s, want a local reply", egress, rec.Code, rec.Header().Get("X-Tiiny-Served-By"), rec.Body.String())
				}
			}
		})
	}
}

// A claude-* model exists only in the cloud. A request that must stay local is
// refused, and the reply and the audit log name the header, not the route
// mode, as the reason.
func TestLocalEgressHeaderRefusesClaudeModels(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-5","max_tokens":8,"messages":[{"role":"user","content":"private"}]}`
	for _, mode := range []string{routeModeAuto, routeModeCloud} {
		for _, target := range []struct{ host, path string }{{"", "/anthropic/v1/messages"}, {"anthropic.tiiny.lan", "/v1/messages"}} {
			t.Run(mode+" "+target.host+target.path, func(t *testing.T) {
				useEmptyAuditTrail(t)
				bridge, cloudLog, localLog := newLocalEgressBridge(t, mode)
				rec := localEgressRequest(bridge, http.MethodPost, target.host, target.path, body, "local")
				if hits := cloudLog.Take(); len(hits) != 0 {
					t.Fatalf("the request went to the cloud: %q (status %d)", hits, rec.Code)
				}
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"type":"permission_error"`) || !strings.Contains(rec.Body.String(), "X-EGRESS") {
					t.Fatalf("reply = %d %s, want 403 naming the header", rec.Code, rec.Body.String())
				}
				if hits := localLog.Take(); len(hits) != 0 {
					t.Fatalf("a local model answered for the claude model: %q", hits)
				}
				if recs := auditRecordsWith("cloud_route"); len(recs) != 1 || recs[0].Reason != "local_egress:codex" {
					t.Fatalf("audit records = %+v", recs)
				}
			})
		}
	}
}

// Features that call the chat route in-process act as a client of their own,
// here in cloud mode; the outer request's X-EGRESS: local must hold for them.
func TestLocalEgressHeaderHoldsForInProcessModelCalls(t *testing.T) {
	const step = `{"steps":[{"kind":"llm","prompt":"private"}]}`
	const modelTest = `{"models":["model-a"],"prompts":[{"name":"p","prompt":"private","expect":"text"}]}`
	cases := []struct{ name, path, body string }{
		{"pipeline step", "/router/pipelines", step},
		{"model test", "/router/modeltest", modelTest},
		{"model test over MCP", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tiiny_model_test","arguments":{"models":["model-a"],"suite":"smoke"}}}`},
		{"Telegram chat command", "/router/telegram/command", `{"chat_id":7001,"text":"private"}`},
		{"fill in the middle", "/v1/fim/completions", `{"model":"model-a","prefix":"private","suffix":""}`},
		{"batch item", "/v1/batch", `{"model":"model-a","messages":[{"role":"user","content":"private"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, fakes := newResearchEgressBridge(t, Config{TGModel: "model-a"})
			setTestRouteMode(t, bridge, clientNameAdmin, routeModeCloud)
			setTestRouteMode(t, bridge, "telegram", routeModeCloud)
			post := func(egress string) *httptest.ResponseRecorder {
				req := lanTestRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Authorization", "Bearer "+researchEgressToken)
				if egress != "" {
					req.Header.Set("X-EGRESS", egress)
				}
				rec := httptest.NewRecorder()
				bridge.ServeHTTP(rec, req)
				waitFor(t, "the model test to end", func() bool {
					modelTestMu.Lock()
					defer modelTestMu.Unlock()
					return !modelTestActive
				})
				return rec
			}
			// A batch answers before its items run.
			modelCalled := func() bool { return fakes.local.Load()+fakes.cloud.Load() > 0 }
			control := post("")
			waitFor(t, "a model call without the header", modelCalled)
			if fakes.cloud.Load() == 0 {
				t.Fatalf("control: without the header the cloud got nothing: %d %s", control.Code, control.Body.String())
			}
			fakes.cloud.Store(0)
			fakes.local.Store(0)
			rec := post("local")
			waitFor(t, "a model call with the header", modelCalled)
			if hits := fakes.cloud.Load(); hits != 0 {
				t.Fatalf("X-EGRESS: local reached the cloud %d time(s): %d %s", hits, rec.Code, rec.Body.String())
			}
			if fakes.local.Load() == 0 {
				t.Fatalf("no local model was asked either: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// The caller's own local route mode, the default for every client, must hold
// as well: the WebUI names itself "webui", but these calls run as "admin".
func TestLocalRouteModeHoldsForInProcessModelCalls(t *testing.T) {
	for path, body := range map[string]string{
		"/router/pipelines": `{"steps":[{"kind":"llm","prompt":"private"}]}`,
		"/router/modeltest": `{"models":["model-a"],"prompts":[{"name":"p","prompt":"private","expect":"text"}]}`,
	} {
		t.Run(path, func(t *testing.T) {
			bridge, fakes := newResearchEgressBridge(t, Config{})
			setTestRouteMode(t, bridge, clientNameAdmin, routeModeCloud)
			req := lanTestRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+researchEgressToken)
			req.Header.Set("X-Tiiny-Client", "webui")
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, req)
			waitFor(t, "a model call", func() bool { return fakes.local.Load()+fakes.cloud.Load() > 0 })
			if fakes.cloud.Load() != 0 {
				t.Fatalf("a caller in local route mode reached the cloud: %d %s", rec.Code, rec.Body.String())
			}
			waitFor(t, "the model test to end", func() bool {
				modelTestMu.Lock()
				defer modelTestMu.Unlock()
				return !modelTestActive
			})
		})
	}
}

// Route mode cloud keeps a streamed body out of memory, so it may be larger
// than the configured cap. A pinned request is held in memory: the cap holds.
func TestLocalEgressRequestKeepsTheConfiguredBodyCap(t *testing.T) {
	fixture := newCloudCapFixture(t, 1024)
	req := lanTestRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(cloudChatBody(4096)))
	req.Header.Set("Authorization", "Bearer claude-token")
	req.Header.Set("X-EGRESS", "local")
	rec := httptest.NewRecorder()
	fixture.bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || fixture.received.Load() != 0 {
		t.Fatalf("a body over the cap = %d (cloud got %d bytes): %s", rec.Code, fixture.received.Load(), rec.Body.String())
	}
}

// A chat sent through the command API belongs to the telegram client: the
// local route mode of the admin caller, the default for every client, must
// not pin it.
func TestTelegramChatCommandFollowsTheTelegramRouteMode(t *testing.T) {
	bridge, fakes := newResearchEgressBridge(t, Config{TGModel: "model-a"})
	setTestRouteMode(t, bridge, clientNameAdmin, routeModeLocal)
	setTestRouteMode(t, bridge, "telegram", routeModeCloud)
	rec := authTestRequest(bridge, http.MethodPost, "/router/telegram/command", `{"chat_id":7002,"text":"hello"}`, researchEgressToken, lanTestRemoteAddr)
	if rec.Code != http.StatusOK || fakes.cloud.Load() != 1 || fakes.local.Load() != 0 {
		t.Fatalf("reply = %d %s; cloud=%d local=%d, want one cloud call", rec.Code, rec.Body.String(), fakes.cloud.Load(), fakes.local.Load())
	}
}
