package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

type agentErrorCase struct {
	method, path, body string
	status             int
	allow              string // expected Allow header on a 405
}

// Every error the agent routes answer must carry the OpenAI error shape, and
// a 405 must name the methods the route accepts.
var agentErrorCases = []agentErrorCase{
	{http.MethodPatch, "/router/agents", "", http.StatusMethodNotAllowed, "GET, POST"},
	{http.MethodPost, "/router/agents", "{", http.StatusBadRequest, ""},
	{http.MethodGet, "/router/agents/nosuch", "", http.StatusNotFound, ""},
	{http.MethodPut, "/router/agents/nosuch", "{", http.StatusBadRequest, ""},
	{http.MethodDelete, "/router/agents/nosuch", "", http.StatusNotFound, ""},
	{http.MethodPatch, "/router/agents/nosuch", "", http.StatusMethodNotAllowed, "GET, PUT, DELETE"},
	{http.MethodGet, "/router/agents/runs/nosuch", "", http.StatusNotFound, ""},
	{http.MethodPut, "/router/agents/jobs", "", http.StatusMethodNotAllowed, "GET, POST"},
	{http.MethodPost, "/router/agents/jobs", "{", http.StatusBadRequest, ""},
	{http.MethodGet, "/router/agents/jobs/job_nosuch", "", http.StatusNotFound, ""},
	{http.MethodPost, "/router/agents/nosuch/run", "{}", http.StatusNotFound, ""},
	{http.MethodGet, "/router/agents/pattern", "", http.StatusMethodNotAllowed, "POST"},
	{http.MethodPost, "/router/agents/pattern", "{}", http.StatusBadRequest, ""},
	{http.MethodGet, "/router/agents/tiiny-native", "", http.StatusServiceUnavailable, ""},
	{http.MethodGet, "/a2a/tasks", "", http.StatusMethodNotAllowed, "POST"},
	{http.MethodPost, "/a2a/tasks", "{}", http.StatusBadRequest, ""},
}

func assertAgentRouteError(t *testing.T, rec *httptest.ResponseRecorder, c agentErrorCase) {
	t.Helper()
	what := c.method + " " + c.path
	if rec.Code != c.status {
		t.Fatalf("%s = %d, want %d: %s", what, rec.Code, c.status, rec.Body.String())
	}
	var reply struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Error.Message == "" || reply.Error.Type == "" || reply.Error.Code == "" {
		t.Fatalf("%s is not an OpenAI error: %q", what, rec.Body.String())
	}
	if c.allow != "" && rec.Header().Get("Allow") != c.allow {
		t.Fatalf("%s Allow = %q, want %q", what, rec.Header().Get("Allow"), c.allow)
	}
}

func TestAgentRouteErrorsUseTheOpenAIShape(t *testing.T) {
	useIsolatedAgentJobs(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	bridge.agents.Upsert(AgentDefinition{Name: "quick", Model: "m", MaxSteps: 1})
	cases := append([]agentErrorCase{
		{http.MethodPost, "/router/agents/quick/run", "{", http.StatusBadRequest, ""},
	}, agentErrorCases...)
	for _, c := range cases {
		rec := authTestRequest(bridge, c.method, c.path, c.body, "admin-token", "192.168.1.72:40000")
		assertAgentRouteError(t, rec, c)
	}
}

func TestTiinyNativeAgentsDeviceFailureUsesTheOpenAIShape(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	bridge.deviceURL, _ = url.Parse("http://127.0.0.1:1") // nothing listens: the call fails
	rec := authTestRequest(bridge, http.MethodGet, "/router/agents/tiiny-native", "", "admin-token", "192.168.1.72:40000")
	assertAgentRouteError(t, rec, agentErrorCase{http.MethodGet, "/router/agents/tiiny-native", "", http.StatusBadGateway, ""})
}
