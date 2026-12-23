package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type rpcReply struct {
	ID    json.RawMessage `json:"id"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Result json.RawMessage `json:"result"`
}

func decodeRPCReply(t *testing.T, raw []byte) rpcReply {
	t.Helper()
	var reply rpcReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("reply is not JSON-RPC: %q", raw)
	}
	return reply
}

func postMCP(bridge *Bridge, body string) *httptest.ResponseRecorder {
	return authTestRequest(bridge, http.MethodPost, "/mcp", body, "admin-token", "192.168.1.94:40000")
}

func TestMCPNotificationsGetNoReply(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	for _, method := range []string{"notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed", "tools/list"} {
		rec := postMCP(bridge, `{"jsonrpc":"2.0","method":"`+method+`","params":{}}`)
		if rec.Code != http.StatusAccepted || strings.TrimSpace(rec.Body.String()) != "" {
			t.Fatalf("notification %s was answered: %d %s", method, rec.Code, rec.Body.String())
		}
	}
	rec := postMCP(bridge, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if reply := decodeRPCReply(t, rec.Body.Bytes()); string(reply.ID) != "3" || reply.Error != nil {
		t.Fatalf("a request was not answered: %s", rec.Body.String())
	}
}

func TestMCPParseAndBatchErrorsCarryANullID(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	cases := []struct {
		body string
		code int
		hint string
	}{
		{`{not json`, -32700, "Parse error"},
		{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, -32600, "batch"},
	}
	for _, tc := range cases {
		rec := postMCP(bridge, tc.body)
		if !strings.Contains(rec.Body.String(), `"id":null`) {
			t.Fatalf("error reply to %q has no null id: %s", tc.body, rec.Body.String())
		}
		reply := decodeRPCReply(t, rec.Body.Bytes())
		if reply.Error == nil || reply.Error.Code != tc.code || !strings.Contains(reply.Error.Message, tc.hint) {
			t.Fatalf("reply to %q = %s, want code %d", tc.body, rec.Body.String(), tc.code)
		}
	}
}

func TestMCPStdioProxyAlwaysAnswersWithTheRequestID(t *testing.T) {
	var mu sync.Mutex
	status, body := http.StatusUnauthorized, `{"error":{"message":"Invalid or missing bridge token","type":"authentication_error","code":"unauthorized"}}`
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	proxy := &mcpStdioProxy{client: &http.Client{Timeout: 2 * time.Second}, remoteURL: remote.URL}
	request := []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`)
	expectError := func(why, hint string) {
		t.Helper()
		reply := decodeRPCReply(t, proxy.handleLine(request))
		if string(reply.ID) != "7" || reply.Error == nil || !strings.Contains(reply.Error.Message, hint) {
			t.Fatalf("%s: the client got no JSON-RPC error for its request: %+v", why, reply)
		}
	}
	expectError("HTTP 401", "401")
	mu.Lock()
	status, body = http.StatusTooManyRequests, "slow down"
	mu.Unlock()
	expectError("HTTP 429", "429")
	if out := proxy.handleLine([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); out != nil {
		t.Fatalf("a failed notification was answered: %s", out)
	}
	mu.Lock()
	status, body = http.StatusOK, `{"jsonrpc":"2.0","id":7,"result":{"tools":[]}}`
	mu.Unlock()
	if reply := decodeRPCReply(t, proxy.handleLine(request)); string(reply.ID) != "7" || reply.Error != nil || len(reply.Result) == 0 {
		t.Fatalf("a valid reply was not passed through: %+v", reply)
	}
	remote.Close()
	expectError("transport error", "")
	if reply := decodeRPCReply(t, proxy.handleLine([]byte(`{broken`))); string(reply.ID) != "null" || reply.Error == nil || reply.Error.Code != -32700 {
		t.Fatalf("a broken line got %+v", reply)
	}
}

// fakeDevice answers the Tiiny control plane and records what it was asked.
type fakeDevice struct {
	mu     sync.Mutex
	status int
	paths  []string
}

func (d *fakeDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.paths = append(d.paths, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	status := d.status
	d.mu.Unlock()
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"detail":"device says ` + http.StatusText(status) + `"}`))
}

func (d *fakeDevice) setStatus(status int) {
	d.mu.Lock()
	d.status = status
	d.mu.Unlock()
}

func newFakeDeviceBridge(t *testing.T) (*Bridge, *fakeDevice) {
	t.Helper()
	device := &fakeDevice{status: http.StatusOK}
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://"), OpenAIUpstream: server.URL + "/v1"})
	return bridge, device
}

func TestMCPDeviceToolsReportFailuresAsErrors(t *testing.T) {
	bridge, device := newFakeDeviceBridge(t)
	ctx := withAgentAdmin(context.Background())
	calls := map[string]map[string]any{
		"tiiny_model_control": {"action": "start", "model_id": "some-model"},
		"tiiny_sys_status":    {},
	}
	for name, args := range calls {
		if result := bridge.executeMCPTool(ctx, name, args); result["isError"] != false {
			t.Fatalf("%s reported a working device as an error: %v", name, result)
		}
	}
	if result := bridge.executeMCPTool(ctx, "tiiny_model_control", map[string]any{"action": "interrupt_all"}); result["isError"] != false {
		t.Fatalf("interrupt_all reported a working device as an error: %v", result)
	}
	device.setStatus(http.StatusInternalServerError)
	calls["tiiny_model_control interrupt"] = map[string]any{"action": "interrupt_all"}
	for name, args := range calls {
		tool := strings.Fields(name)[0]
		if result := bridge.executeMCPTool(ctx, tool, args); result["isError"] != true {
			t.Fatalf("%s hid a device failure: %v", name, result)
		}
	}
	if result := bridge.executeMCPTool(ctx, "tiiny_model_control", map[string]any{"action": "start", "model_id": "../../etc"}); result["isError"] != true {
		t.Fatalf("a model id with path separators was accepted: %v", result)
	}
}

func TestMCPVaultQuerySendsARealQueryString(t *testing.T) {
	bridge, device := newFakeDeviceBridge(t)
	result := bridge.executeMCPTool(context.Background(), "tiiny_vault_query", map[string]any{"question": "what is the plan & why?"})
	if result["isError"] != false {
		t.Fatalf("vault query failed: %v", result)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	want := "GET /kb/query?question=what+is+the+plan+%26+why%3F"
	for _, got := range device.paths {
		if got == want {
			return
		}
	}
	t.Fatalf("the device was asked %q, want %q", device.paths, want)
}

// The tool argument is called "name", but the device's WebAppStartRequest and
// WebAppStopRequest only know app_container_name.
func TestMCPWebAppControlSendsTheContainerName(t *testing.T) {
	asked := make(chan string, 2)
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked <- r.Method + " " + r.URL.Path + " " + string(body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(device.Close)
	bridge := newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(device.URL, "http://")})
	for _, action := range []string{"start", "stop"} {
		args := map[string]any{"action": action, "name": " wa-demo "}
		if result := bridge.executeMCPTool(withAgentAdmin(context.Background()), "tiiny_webapp_control", args); result["isError"] != false {
			t.Fatalf("%s failed: %v", action, result)
		}
		want := "POST /api/v1/webapp/" + action + ` {"app_container_name":"wa-demo"}`
		if got := <-asked; got != want {
			t.Errorf("%s: the device was asked %q, want %q", action, got, want)
		}
	}
}
