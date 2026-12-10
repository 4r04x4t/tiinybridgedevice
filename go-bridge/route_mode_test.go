package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newRouteTestBridge(t *testing.T, cfg Config) *Bridge {
	t.Helper()
	if cfg.routeStatePath == "" {
		cfg.routeStatePath = filepath.Join(t.TempDir(), "routes.json")
	}
	if cfg.OpenAIUpstream == "" {
		cfg.OpenAIUpstream = "http://127.0.0.1:1/v1"
	}
	if cfg.AnthropicUp == "" {
		cfg.AnthropicUp = "http://127.0.0.1:1"
	}
	if cfg.OllamaUp == "" {
		cfg.OllamaUp = "http://127.0.0.1:1"
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = time.Second
	}
	bridge, err := newBridge(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}

func setTestRouteMode(t *testing.T, bridge *Bridge, client, mode string) {
	t.Helper()
	if _, err := bridge.routes.Set(client, mode, ""); err != nil {
		t.Fatal(err)
	}
}

func routeTestRequest(bridge *Bridge, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

func TestRouteModeValidationAndAdminErrors(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})

	post := func(body string) *httptest.ResponseRecorder {
		req := lanTestRequest(http.MethodPost, "/router/route", strings.NewReader(body))
		req.RemoteAddr = "192.168.1.10:1234"
		req.Header.Set("Authorization", "Bearer admin-token")
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, req)
		return rec
	}

	invalid := post(`{"client":"codex","mode":"remote"}`)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), `"error"`) {
		t.Fatalf("invalid mode = %d %s", invalid.Code, invalid.Body.String())
	}
	invalidDuration := post(`{"client":"codex","mode":"local","for":"later"}`)
	if invalidDuration.Code != http.StatusBadRequest {
		t.Fatalf("invalid duration = %d %s", invalidDuration.Code, invalidDuration.Body.String())
	}

	methodReq := lanTestRequest(http.MethodPut, "/router/route", nil)
	methodReq.RemoteAddr = "192.168.1.10:1234"
	methodReq.Header.Set("Authorization", "Bearer admin-token")
	methodRec := httptest.NewRecorder()
	bridge.ServeHTTP(methodRec, methodReq)
	if methodRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method status = %d", methodRec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(methodRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["error"].(map[string]any); !ok {
		t.Fatalf("405 not OpenAI error shape: %s", methodRec.Body.String())
	}

	clientReq := lanTestRequest(http.MethodGet, "/router/route", nil)
	clientReq.RemoteAddr = "192.168.1.10:1234"
	clientReq.Header.Set("Authorization", "Bearer client-token")
	clientRec := httptest.NewRecorder()
	bridge.ServeHTTP(clientRec, clientReq)
	if clientRec.Code != http.StatusUnauthorized {
		t.Fatalf("admin route accepted non-admin token: %d", clientRec.Code)
	}
}

func TestRouteModeCloudStreamsWithoutForwardingClientCredential(t *testing.T) {
	var receivedAuth, receivedKey string
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		receivedKey = r.Header.Get("x-api-key")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"delta\":\"one\"}\n\n"))
	}))
	defer cloud.Close()

	bridge := newRouteTestBridge(t, Config{
		CloudAnthropicUpstream: cloud.URL,
		CloudAnthropicAPIKey:   "bridge-cloud-key",
		ClientTokens:           "claude=subscription-oauth:cloud=true",
	})
	if _, err := bridge.routes.Set("claude", routeModeCloud, ""); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/anthropic/v1/messages", strings.NewReader(`{"model":"claude","messages":[],"stream":true}`))
	req.Header.Set("X-Tiiny-Client", "claude")
	req.Header.Set("Authorization", "Bearer subscription-oauth")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "delta") {
		t.Fatalf("cloud stream = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Tiiny-Served-By"); got != "cloud:anthropic" {
		t.Fatalf("served-by = %q", got)
	}
	if receivedAuth != "" || receivedKey != "bridge-cloud-key" {
		t.Fatalf("cloud credentials leaked/wrong: auth=%q key=%q", receivedAuth, receivedKey)
	}
}

func TestRouteModeCloudRecordsNonStreamingUsage(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "openai-key",
		ClientTokens:        "codex=cloud-token:cloud=true",
	})
	_, _ = bridge.routes.Set("codex", routeModeCloud, "")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt","stream":false}`))
	req.Header.Set("X-Tiiny-Client", "codex")
	req.Header.Set("Authorization", "Bearer cloud-token")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cloud response = %d %s", rec.Code, rec.Body.String())
	}
	stats := bridge.tokens.Snapshot()
	if stats["total_tokens"] != 5 {
		t.Fatalf("usage = %#v", stats)
	}
}

func TestCloudRouteDeniedWithoutCloudScope(t *testing.T) {
	var cloudHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		ClientTokens:        "codex=local-token:cloud=false",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
	})
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	rec := routeTestRequest(bridge, http.MethodPost, "/v1/chat/completions", `{}`, "local-token")

	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"cloud_not_allowed"`) {
		t.Fatalf("cloud scope response = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudHits.Load(); got != 0 {
		t.Fatalf("cloud hits = %d", got)
	}
}

func TestCloudRouteDeniedOverBudget(t *testing.T) {
	t.Setenv("TIINY_CLOUD_DAILY_TOKEN_BUDGET", "10")
	var cloudHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		ClientTokens:        "codex=cloud-token:cloud=true",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
	})
	bridge.tokens.RecordClientCloudUsage("", 10, 0)
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	rec := routeTestRequest(bridge, http.MethodPost, "/v1/responses", `{}`, "cloud-token")

	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"code":"cloud_budget_exceeded"`) {
		t.Fatalf("cloud budget response = %d %s", rec.Code, rec.Body.String())
	}
	if got := cloudHits.Load(); got != 0 {
		t.Fatalf("cloud hits = %d", got)
	}
}

func TestCloudRouteRecordsStreamingUsage(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":5}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer cloud.Close()
	bridge := newRouteTestBridge(t, Config{
		ClientTokens:        "codex=cloud-token:cloud=true",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
	})
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	rec := routeTestRequest(bridge, http.MethodPost, "/v1/chat/completions", `{"stream":true}`, "cloud-token")

	if rec.Code != http.StatusOK {
		t.Fatalf("cloud stream = %d %s", rec.Code, rec.Body.String())
	}
	stats := bridge.tokens.SnapshotWithClients()
	if got := stats["cloud_tokens"]; got != int64(12) {
		t.Fatalf("cloud tokens = %v", got)
	}
}

func TestCloudRouteKeepsUploadsLocal(t *testing.T) {
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream:      local.URL + "/v1",
		ClientTokens:        "codex=cloud-token:cloud=true",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
	})
	setTestRouteMode(t, bridge, "codex", routeModeCloud)

	rec := routeTestRequest(bridge, http.MethodPost, "/v1/files", "file-body", "cloud-token")

	if rec.Code != http.StatusNoContent || localHits.Load() != 1 {
		t.Fatalf("local upload = %d local_hits=%d %s", rec.Code, localHits.Load(), rec.Body.String())
	}
	if got := cloudHits.Load(); got != 0 {
		t.Fatalf("cloud upload hits = %d", got)
	}
}

func TestClientHeaderIgnoredForNonAdmin(t *testing.T) {
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"content":"local"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		// A scoped client token must not pick a name; in open mode anyone may.
		BridgeToken:         "admin-token",
		ClientTokens:        "other=other-client-token",
		OpenAIUpstream:      local.URL + "/v1",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
		DefaultModel:        "big-model",
		HelperModel:         "fast-helper",
		ResponsesMode:       "translate",
	})
	setTestRouteMode(t, bridge, "codex-laptop", routeModeCloud)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"tiiny-auto","input":"hi"}`))
	req.Header.Set("Authorization", "Bearer other-client-token")
	req.Header.Set("X-Tiiny-Client", "codex-laptop")
	rec := httptest.NewRecorder()

	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || localHits.Load() != 1 {
		t.Fatalf("non-admin request = %d local_hits=%d %s", rec.Code, localHits.Load(), rec.Body.String())
	}
	if got := cloudHits.Load(); got != 0 {
		t.Fatalf("non-admin cloud hits = %d", got)
	}
	// tiiny-auto sends this short prompt to the helper model.
	if got := rec.Header().Get("X-Tiiny-Served-By"); got != "local:fast-helper" {
		t.Fatalf("non-admin served-by = %q", got)
	}
}

func TestClientHeaderHonouredForAdmin(t *testing.T) {
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:         "admin-token",
		OpenAIUpstream:      local.URL + "/v1",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
	})
	setTestRouteMode(t, bridge, "codex-laptop", routeModeCloud)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt"}`))
	req.Header.Set("Authorization", "Bearer admin-token")
	req.Header.Set("X-Tiiny-Client", "codex-laptop")
	rec := httptest.NewRecorder()

	bridge.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || cloudHits.Load() != 1 {
		t.Fatalf("admin request = %d cloud_hits=%d %s", rec.Code, cloudHits.Load(), rec.Body.String())
	}
	if got := localHits.Load(); got != 0 {
		t.Fatalf("admin local hits = %d", got)
	}
}

func TestLocalServedByAndSmartModelResolution(t *testing.T) {
	var receivedModel string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		receivedModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: local.URL + "/v1",
		DefaultModel:   "Qwen/local",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"tiiny-auto"}`))
	req.Header.Set("X-Tiiny-Client", "codex")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || receivedModel != "Qwen/local" {
		t.Fatalf("local response = %d model=%q", rec.Code, receivedModel)
	}
	if got := rec.Header().Get("X-Tiiny-Served-By"); got != "local:Qwen/local" {
		t.Fatalf("served-by = %q", got)
	}
}

func TestLongestModelAliasPrefixWins(t *testing.T) {
	payload := map[string]any{"model": "org/special/model"}
	changed := rewriteModelInMap(payload, "org/*=generic,org/special/*=specific,*=fallback", "")
	if !changed || payload["model"] != "specific" {
		t.Fatalf("alias result = changed=%v model=%v", changed, payload["model"])
	}
}

func TestMCPRouteSetRejectsInvalidInput(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	result := bridge.executeMCPTool(context.Background(), "route_set", map[string]any{
		"client": "codex",
		"mode":   "cloudish",
		"for":    "1h",
	})
	if result["isError"] != true {
		t.Fatalf("invalid MCP route was accepted: %s", fmt.Sprint(result))
	}
	result = bridge.executeMCPTool(context.Background(), "route_set", map[string]any{
		"client": "codex",
		"mode":   "cloud",
		"for":    "eventually",
	})
	if result["isError"] != true {
		t.Fatalf("invalid MCP duration was accepted: %s", fmt.Sprint(result))
	}
}

func TestMCPClientTokenCannotSetRoute(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
	})
	call := func(token string) mcpResponse {
		request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{
			"jsonrpc":"2.0","id":7,"method":"tools/call",
			"params":{"name":"route_set","arguments":{"client":"codex","mode":"cloud","for":"5m"}}
		}`))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		bridge.ServeHTTP(recorder, request)
		var response mcpResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode MCP response: %v: %s", err, recorder.Body.String())
		}

		return response
	}

	denied := call("client-token")
	result, ok := denied.Result.(map[string]any)
	if !ok || result["isError"] != true {
		t.Fatalf("client token route result = %#v", denied.Result)
	}
	content, _ := result["content"].([]any)
	text, _ := content[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "permission_error") {
		t.Fatalf("permission error missing: %q", text)
	}
	if route := bridge.routes.Get("codex"); route.Mode != routeModeLocal {
		t.Fatalf("denied route changed to %s", route.Mode)
	}

	allowed := call("admin-token")
	adminResult, ok := allowed.Result.(map[string]any)
	if !ok || adminResult["isError"] == true {
		t.Fatalf("admin token route result = %#v", allowed.Result)
	}
	if route := bridge.routes.Get("codex"); route.Mode != routeModeCloud {
		t.Fatalf("admin route mode = %s", route.Mode)
	}
}

func TestMCPSideEffectPermissionsAreTableDriven(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token",
	})
	call := func(token, tool string, args map[string]any) map[string]any {
		requestBody, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(requestBody))
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		bridge.ServeHTTP(recorder, request)
		var response struct {
			Result map[string]any `json:"result"`
		}
		_ = json.Unmarshal(recorder.Body.Bytes(), &response)
		return response.Result
	}
	cases := []struct {
		name string
		args map[string]any
	}{
		{"route_set", map[string]any{"client": "codex", "mode": "cloud"}},
		{"tiiny_webapp_control", map[string]any{"action": "start", "name": "app"}},
		{"agent_run", map[string]any{"task": "test"}},
		{"local_agent_task", map[string]any{"task": "summarise", "paths": []any{"main.go"}}},
	}
	for _, test := range cases {
		clientResult := call("client-token", test.name, test.args)
		content, _ := clientResult["content"].([]any)
		text, _ := content[0].(map[string]any)["text"].(string)
		if clientResult["isError"] != true || !strings.Contains(text, "permission_error") {
			t.Fatalf("%s client result = %#v", test.name, clientResult)
		}
		adminResult := call("admin-token", test.name, test.args)
		adminContent, _ := adminResult["content"].([]any)
		adminText, _ := adminContent[0].(map[string]any)["text"].(string)
		if strings.Contains(adminText, "permission_error") {
			t.Fatalf("%s admin request was permission denied: %#v", test.name, adminResult)
		}
	}
	readOnly := call("client-token", "tiiny_stats", map[string]any{})
	if readOnly["isError"] == true {
		t.Fatalf("client read-only MCP tool denied: %#v", readOnly)
	}
}

func TestTelegramRouteRejectsInvalidMode(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGAllowedUsers: "42"})
	bridge.handleTGRouteCommand(context.Background(), bridge.httpClient, 42, "/route codex sideways")
	if got := bridge.routes.Get("telegram").Mode; got != routeModeLocal {
		t.Fatalf("invalid Telegram mode changed route: %s", got)
	}
	bridge.handleTGRouteCommand(context.Background(), bridge.httpClient, 42, "/route codex cloud 15m")
	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("cloud route changed before confirmation: %s", got)
	}
	bridge.tgExecuteConfirmed(context.Background(), bridge.httpClient, 42, "/route codex auto 5m")
	if got := bridge.routes.Get("codex").Mode; got != routeModeAuto {
		t.Fatalf("confirmed route mode = %s", got)
	}
}

func TestTelegramRouteRequiresAdminChatAndUsesExplicitClient(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{TGAllowedUsers: "7"})
	tgConfirmMu.Lock()
	beforeApprovals := len(tgConfirmStore)
	tgConfirmMu.Unlock()
	bridge.handleTGRouteCommand(context.Background(), bridge.httpClient, 42, "/route codex cloud 5m")
	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("non-admin changed route to %s", got)
	}
	tgConfirmMu.Lock()
	approvals := len(tgConfirmStore)
	tgConfirmMu.Unlock()
	if approvals != beforeApprovals {
		t.Fatalf("non-admin created %d route confirmations", approvals-beforeApprovals)
	}
}

func TestAnonymousClientTokenNameIsDistinct(t *testing.T) {
	// Only a request with an unnamed credential is named by its address: with
	// the admin token it is "admin", in open mode "local".
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	first := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	first.RemoteAddr = "192.168.1.10:1000"
	first.Header.Set("User-Agent", "curl/8.0")
	second := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	second.RemoteAddr = "192.168.1.11:1000"
	second.Header.Set("User-Agent", "curl/8.0")
	firstName := bridge.clientTokenName(first)
	secondName := bridge.clientTokenName(second)
	if firstName == "default" || firstName == secondName || !strings.HasPrefix(firstName, "anonymous-") {
		t.Fatalf("anonymous names = %q, %q", firstName, secondName)
	}
}

func TestRouteModeExpiryUsesInjectedClock(t *testing.T) {
	store := newClientRouteStore()
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	route, err := store.Set("codex", routeModeCloud, "15m")
	if err != nil {
		t.Fatal(err)
	}
	now = route.ExpiresAt.Add(-time.Nanosecond)
	if got := store.Get("codex").Mode; got != routeModeCloud {
		t.Fatalf("route expired early: %s", got)
	}
	now = route.ExpiresAt
	if got := store.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("route did not revert at expiry: %s", got)
	}
	if routes := store.List(); len(routes) != 0 {
		t.Fatalf("expired route remained in list: %#v", routes)
	}
}

func TestRouteStorePersistsAndDropsExpired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.json")
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	store := newClientRouteStore()
	store.now = func() time.Time { return now }
	if err := store.load(path); err != nil {
		t.Fatal(err)
	}
	route, err := store.Set("codex", routeModeCloud, "15m")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Set("claude", routeModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAliases("codex", map[string]string{
		"fast/*": "helper-model",
		"vision": "vision-model",
	}); err != nil {
		t.Fatal(err)
	}
	store.DeleteAlias("codex", "vision")

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("route state permissions = %o", got)
	}

	restored := newClientRouteStore()
	now = route.ExpiresAt.Add(-time.Nanosecond)
	restored.now = func() time.Time { return now }
	if err := restored.load(path); err != nil {
		t.Fatal(err)
	}
	if got := restored.Get("codex").Mode; got != routeModeCloud {
		t.Fatalf("restored codex mode = %s", got)
	}
	if got := restored.Get("claude").Mode; got != routeModeAuto {
		t.Fatalf("restored claude mode = %s", got)
	}
	if resolved, ok := restored.ResolveAlias("codex", "fast/model"); !ok || resolved != "helper-model" {
		t.Fatalf("restored alias = %q, %v", resolved, ok)
	}

	afterExpiry := newClientRouteStore()
	now = route.ExpiresAt
	afterExpiry.now = func() time.Time { return now }
	if err := afterExpiry.load(path); err != nil {
		t.Fatal(err)
	}
	if got := afterExpiry.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("expired persisted route = %s", got)
	}
	if got := afterExpiry.Get("claude").Mode; got != routeModeAuto {
		t.Fatalf("non-expiring persisted route = %s", got)
	}

	oversized := clientRouteState{
		Routes:  make([]ClientRoute, 0, maxRouteClients+20),
		Aliases: map[string]map[string]string{"codex": {}},
	}
	for i := 0; i < maxRouteClients+20; i++ {
		oversized.Routes = append(oversized.Routes, ClientRoute{
			Client: fmt.Sprintf("client-%03d", i), Mode: routeModeLocal,
		})
	}
	oversized.Routes = append([]ClientRoute{{Client: "codex", Mode: routeModeAuto}}, oversized.Routes...)
	for i := 0; i < maxRouteAliases+20; i++ {
		oversized.Aliases["codex"][fmt.Sprintf("alias-%03d", i)] = "model"
	}
	raw, err := json.Marshal(oversized)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	capped := newClientRouteStore()
	capped.now = func() time.Time { return now }
	if err := capped.load(path); err != nil {
		t.Fatal(err)
	}
	if got := len(capped.List()); got > maxRouteClients {
		t.Fatalf("loaded route clients = %d", got)
	}
	if got := len(capped.Aliases("codex")); got > maxRouteAliases {
		t.Fatalf("loaded aliases = %d", got)
	}
}

func TestCloudRouteExpiresBeforeServingRequest(t *testing.T) {
	var cloudHits, localHits atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer local.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream:      local.URL + "/v1",
		CloudOpenAIUpstream: cloud.URL,
		CloudOpenAIAPIKey:   "cloud-key",
		ClientTokens:        "codex=cloud-token:cloud=true",
	})
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	bridge.routes.now = func() time.Time { return now }
	route, err := bridge.routes.Set("codex", routeModeCloud, "5m")
	if err != nil {
		t.Fatal(err)
	}

	first := routeTestRequest(bridge, http.MethodPost, "/v1/chat/completions", `{"model":"gpt"}`, "cloud-token")
	if first.Code != http.StatusOK || cloudHits.Load() != 1 || localHits.Load() != 0 {
		t.Fatalf("pre-expiry route = %d cloud=%d local=%d", first.Code, cloudHits.Load(), localHits.Load())
	}

	now = route.ExpiresAt.Add(time.Nanosecond)
	second := routeTestRequest(bridge, http.MethodPost, "/v1/chat/completions", `{"model":"gpt"}`, "cloud-token")
	if second.Code != http.StatusOK || cloudHits.Load() != 1 || localHits.Load() != 1 {
		t.Fatalf("expired route = %d cloud=%d local=%d", second.Code, cloudHits.Load(), localHits.Load())
	}
	if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
		t.Fatalf("expired persisted mode = %s", got)
	}
}

func TestSwitchSafetyAndAliases(t *testing.T) {
	var seenModel, seenEgress string
	var sawTools bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/running":
			_, _ = w.Write([]byte(`{"running":["local-model","fast-helper","big-model"]}`))
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenModel, _ = body["model"].(string)
			_, sawTools = body["tools"]
			seenEgress = r.Header.Get("X-EGRESS")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	bridge, err := newBridge(Config{
		DeviceIP:       strings.TrimPrefix(upstream.URL, "http://"),
		OpenAIUpstream: upstream.URL + "/v1",
		AnthropicUp:    upstream.URL,
		OllamaUp:       upstream.URL,
		BridgeToken:    "admin-token",
		DefaultModel:   "big-model",
		HelperModel:    "fast-helper",
		WebTools:       true,
		Timeout:        time.Second,
		routeStatePath: filepath.Join(t.TempDir(), "routes.json"),
	})
	if err != nil {
		t.Fatal(err)
	}

	aliasBody := strings.NewReader(`{"client":"codex","aliases":{"gpt-*":"local-model"}}`)
	aliasReq := lanTestRequest(http.MethodPost, "/router/route/aliases", aliasBody)
	aliasReq.RemoteAddr = "127.0.0.1:1234"
	aliasReq.Header.Set("Authorization", "Bearer admin-token")
	aliasRec := httptest.NewRecorder()
	bridge.ServeHTTP(aliasRec, aliasReq)
	if aliasRec.Code != http.StatusOK {
		t.Fatalf("alias update = %d %s", aliasRec.Code, aliasRec.Body.String())
	}
	_, _ = bridge.routes.Set("codex", routeModeLocal, "")
	localReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-mini","messages":[{"role":"user","content":"hello"}]}`))
	localReq.Header.Set("X-Tiiny-Client", "codex")
	localReq.Header.Set("Authorization", "Bearer admin-token")
	localRec := httptest.NewRecorder()
	bridge.ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusOK || seenModel != "local-model" || sawTools || seenEgress != "local" {
		t.Fatalf("local route model=%q tools=%v egress=%q code=%d", seenModel, sawTools, seenEgress, localRec.Code)
	}

	bridge.cfg.WebTools = false
	_, _ = bridge.routes.Set("codex", routeModeAuto, "")
	autoReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"tiiny-auto","messages":[{"role":"user","content":"hi"}]}`))
	autoReq.Header.Set("X-Tiiny-Client", "codex")
	autoReq.Header.Set("Authorization", "Bearer admin-token")
	guarded := httptest.NewRecorder()
	bridge.ServeHTTP(guarded, autoReq)
	if seenModel != "big-model" || guarded.Header().Get("X-Tiiny-Quality-Guard") != "default-model" {
		t.Fatalf("unverified helper selected: model=%q quality=%q", seenModel, guarded.Header().Get("X-Tiiny-Quality-Guard"))
	}

	modelTestMu.Lock()
	const runID = "switch-quality-test"
	modelTestRuns[runID] = &ModelTestRun{
		ID:     runID,
		Suite:  "coding-agent",
		Status: "completed",
		Results: []ModelTestResult{{
			Model: "fast-helper", PromptName: "agent", Passed: true, Status: http.StatusOK,
		}},
	}
	modelTestOrder = append(modelTestOrder, runID)
	modelTestMu.Unlock()
	t.Cleanup(func() {
		modelTestMu.Lock()
		delete(modelTestRuns, runID)
		for i, id := range modelTestOrder {
			if id == runID {
				modelTestOrder = append(modelTestOrder[:i], modelTestOrder[i+1:]...)
				break
			}
		}
		modelTestMu.Unlock()
	})
	passed := httptest.NewRecorder()
	passedReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"tiiny-auto","messages":[{"role":"user","content":"hi"}]}`))
	passedReq.Header.Set("X-Tiiny-Client", "codex")
	passedReq.Header.Set("Authorization", "Bearer admin-token")
	bridge.ServeHTTP(passed, passedReq)
	if seenModel != "fast-helper" {
		t.Fatalf("quality-passed helper not selected: %q", seenModel)
	}
}
