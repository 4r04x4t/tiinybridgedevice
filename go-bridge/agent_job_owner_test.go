package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const jobOwnerLAN = "192.168.1.73:40000"

// createJobAsAdmin posts to an admin job route and returns the new job.
func createJobAsAdmin(t *testing.T, bridge *Bridge, path, body string) *AgentJob {
	t.Helper()
	rec := authTestRequest(bridge, http.MethodPost, path, body, "admin-token", jobOwnerLAN)
	var job AgentJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil || rec.Code != http.StatusAccepted || job.ID == "" {
		t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body.String())
	}
	return &job
}

func clientCanReadJob(t *testing.T, bridge *Bridge, token, id string) bool {
	t.Helper()
	for _, tool := range []string{"job_status", "job_result"} {
		result := callMCPTool(t, bridge, token, tool, map[string]any{"job_id": id})
		if result["isError"] == true {
			return false
		}
	}
	return true
}

func TestAdminCreatesAJobForANamedClient(t *testing.T) {
	bridge, _ := newJobPrivacyBridge(t)
	routes := map[string]string{
		"/router/agents/jobs":      `{"agent":"quick","task":"for codex","client":" Codex "}`,
		"/router/agents/quick/run": `{"task":"for codex","async":true,"client":"codex"}`,
	}
	for path, body := range routes {
		job := createJobAsAdmin(t, bridge, path, body)
		if job.Client != "codex" {
			t.Fatalf("%s: job owner = %q, want codex", path, job.Client)
		}
		if !clientCanReadJob(t, bridge, "client-token-a", job.ID) {
			t.Fatalf("%s: the named client cannot poll its own job", path)
		}
		if clientCanReadJob(t, bridge, "client-token-b", job.ID) {
			t.Fatalf("%s: another client can read the job", path)
		}
		if !clientCanReadJob(t, bridge, "admin-token", job.ID) {
			t.Fatalf("%s: the admin cannot read the job", path)
		}
	}
	agentJobsRunning.Wait()
}

func TestJobWithoutAnOwnerStaysAdminOnly(t *testing.T) {
	bridge, _ := newJobPrivacyBridge(t)
	job := createJobAsAdmin(t, bridge, "/router/agents/jobs", `{"agent":"quick","task":"admin only"}`)
	if job.Client != "" {
		t.Fatalf("job owner = %q, want none", job.Client)
	}
	for _, token := range []string{"client-token-a", "client-token-b"} {
		if clientCanReadJob(t, bridge, token, job.ID) {
			t.Fatalf("a client read a job that has no owner")
		}
	}
	agentJobsRunning.Wait()
}

func TestJobOwnerNameIsValidated(t *testing.T) {
	bridge, _ := newJobPrivacyBridge(t)
	for _, owner := range []string{strings.Repeat("c", 65), "two words", "line\nbreak"} {
		body, _ := json.Marshal(map[string]any{"agent": "quick", "task": "run", "client": owner})
		rec := authTestRequest(bridge, http.MethodPost, "/router/agents/jobs", string(body), "admin-token", jobOwnerLAN)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_client") {
			t.Fatalf("owner %q was accepted: %d %s", owner, rec.Code, rec.Body.String())
		}
	}
	agentJobsMu.RLock()
	created := len(agentJobsMap)
	agentJobsMu.RUnlock()
	if created != 0 {
		t.Fatalf("%d jobs were created for invalid owners", created)
	}
}
