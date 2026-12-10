package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentToolCallsNeedTheCallersPrivilege(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
	def := AgentDefinition{Name: "router-helper", Tools: []string{"route_set", "local_extract", "tiiny_stats"}}
	routeArgs := `{"client":"codex","mode":"auto"}`

	out := bridge.executeAgentTool(context.Background(), def, "route_set", routeArgs)
	if !strings.Contains(out, "permission_error") || bridge.routes.Get("codex").Mode != routeModeLocal {
		t.Fatalf("an agent run without admin privilege changed a route: %s", out)
	}
	out = bridge.executeAgentTool(context.Background(), def, "local_extract", `{"path":"/proc/self/environ","json_schema":"{}"}`)
	if !strings.Contains(out, "permission_error") {
		t.Fatalf("an agent run without admin privilege used a host file tool: %s", out)
	}
	out = bridge.executeAgentTool(context.Background(), def, "tiiny_stats", `{}`)
	if strings.Contains(out, "permission_error") {
		t.Fatalf("a read-only tool was refused: %s", out)
	}

	out = bridge.executeAgentTool(withAgentAdmin(context.Background()), def, "route_set", routeArgs)
	if strings.Contains(out, "permission_error") || bridge.routes.Get("codex").Mode != routeModeAuto {
		t.Fatalf("an admin agent run could not change the route: %s", out)
	}
}

func TestAgentApprovalsAreEnforcedOnEveryToolCall(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	def := AgentDefinition{Name: "gated", Tools: []string{"tiiny_stats", "web_search"}, Approvals: []string{"tiiny_stats", "web_search"}}
	admin := withAgentAdmin(context.Background())

	for _, tool := range []string{"tiiny_stats", "web_search"} {
		if out := bridge.executeAgentTool(admin, def, tool, `{}`); !strings.Contains(out, "approval_required") {
			t.Fatalf("%s ran without an approved job: %s", tool, out)
		}
	}
	approved := withAgentPrivilege(context.Background(), agentPrivilege{admin: true, approved: true})
	if out := bridge.executeAgentTool(approved, def, "tiiny_stats", `{}`); strings.Contains(out, "approval_required") {
		t.Fatalf("approved job was still refused: %s", out)
	}
}

func TestRequestPrivilegeFollowsTheToken(t *testing.T) {
	cases := []struct {
		name  string
		cfg   Config
		token string
		want  bool
	}{
		{"admin token", Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}, "admin-token", true},
		{"client token", Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"}, "client-token", false},
		{"client token without a bridge token", Config{ClientTokens: "codex=client-token"}, "client-token", false},
		{"open mode", Config{}, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newRouteTestBridge(t, tc.cfg)
			req := httptest.NewRequest(http.MethodPost, "/a2a/tasks", strings.NewReader(`{}`))
			req.RemoteAddr = "192.168.1.96:40000"
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if handled := bridge.handleBridgeAuthentication(httptest.NewRecorder(), req); handled {
				t.Fatalf("request was rejected")
			}
			if got := agentPrivilegeFrom(req.Context()).admin; got != tc.want {
				t.Fatalf("admin privilege = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDeniedJobCannotBeApprovedAfterwards(t *testing.T) {
	previousDir := agentJobsDir
	agentJobsDir = t.TempDir()
	t.Cleanup(func() { agentJobsDir = previousDir })
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"done"}}],"usage":{"total_tokens":2}}`))
	}))
	defer model.Close()
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", OpenAIUpstream: model.URL + "/v1", DefaultModel: "m"})
	if bridge.agents == nil {
		bridge.agents = newAgentStore()
	}
	bridge.agents.Upsert(AgentDefinition{Name: "gated-job", Model: "m", Tools: []string{"tiiny_stats"}, Approvals: []string{"tiiny_stats"}, MaxSteps: 2})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return authTestRequest(bridge, method, path, body, "admin-token", "192.168.1.97:40000")
	}
	created := call(http.MethodPost, "/router/agents/jobs", `{"agent":"gated-job","task":"report stats"}`)
	var job AgentJob
	if err := json.Unmarshal(created.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("create job: %d %s", created.Code, created.Body.String())
	}
	waitForStatus := func(want string) string {
		deadline := time.Now().Add(3 * time.Second)
		status := ""
		for time.Now().Before(deadline) {
			if j, ok := loadAgentJobCheckpoint(job.ID); ok {
				j.mu.Lock()
				status = j.Status
				j.mu.Unlock()
				if status == want {
					return status
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		return status
	}
	if got := waitForStatus("waiting_approval"); got != "waiting_approval" {
		t.Fatalf("job status = %q, want waiting_approval", got)
	}
	if rec := call(http.MethodPost, "/router/agents/jobs/"+job.ID+"/deny", ""); rec.Code != http.StatusOK {
		t.Fatalf("deny = %d", rec.Code)
	}
	rec := call(http.MethodPost, "/router/agents/jobs/"+job.ID+"/approve", "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "job_not_waiting") {
		t.Fatalf("approving a denied job = %d %s", rec.Code, rec.Body.String())
	}
	time.Sleep(100 * time.Millisecond)
	if got := waitForStatus("cancelled"); got != "cancelled" {
		t.Fatalf("a denied job ran after a later approve: status %q", got)
	}
}
