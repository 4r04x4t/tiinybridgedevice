package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func newJobPrivacyBridge(t *testing.T, replies ...string) (*Bridge, *scriptedModel) {
	t.Helper()
	useIsolatedAgentJobs(t)
	bridge, model := newScriptedAgentBridge(t, Config{
		BridgeToken:  "admin-token",
		ClientTokens: "codex=client-token-a,cursor=client-token-b",
	}, replies...)
	bridge.agents.Upsert(AgentDefinition{Name: "quick", Model: "m", Tools: []string{"tiiny_stats"}, MaxSteps: 2})
	return bridge, model
}

func asClient(name string) context.Context {
	return context.WithValue(context.Background(), requestClientNameKey{}, name)
}

func TestJobIDsCannotBeGuessed(t *testing.T) {
	bridge, _ := newJobPrivacyBridge(t)
	first := bridge.startDurableAgentJob(context.Background(), "quick", "run", "")
	second := bridge.startDurableAgentJob(context.Background(), "quick", "run", "")
	random := regexp.MustCompile(`^job_[0-9a-f]{24}$`)
	if !random.MatchString(first.ID) || !random.MatchString(second.ID) || first.ID == second.ID {
		t.Fatalf("job ids are not random: %q %q", first.ID, second.ID)
	}
}

func TestJobToolsOnlyShowACallerItsOwnJobs(t *testing.T) {
	bridge, _ := newJobPrivacyBridge(t)
	own := bridge.startDurableAgentJob(asClient("codex"), "quick", "codex task", "")
	system := bridge.startDurableAgentJob(context.Background(), "quick", "scheduled task", "")
	waitForJobEnd(t, own)
	waitForJobEnd(t, system)
	if own.Client != "codex" {
		t.Fatalf("job client = %q, want the creating client", own.Client)
	}
	read := func(token, tool, id string) (string, bool) {
		result := callMCPTool(t, bridge, token, tool, map[string]any{"job_id": id})
		return mcpResultText(t, result), result["isError"] != true
	}
	for _, tool := range []string{"job_status", "job_result"} {
		if text, ok := read("client-token-b", tool, own.ID); ok || strings.Contains(text, "codex task") {
			t.Fatalf("%s showed another client's job: %s", tool, text)
		}
		if text, ok := read("client-token-a", tool, system.ID); ok || strings.Contains(text, "scheduled task") {
			t.Fatalf("%s showed a system job to a client: %s", tool, text)
		}
		if text, ok := read("client-token-a", tool, own.ID); !ok || !strings.Contains(text, "codex task") {
			t.Fatalf("%s hid a job from its creator: %s", tool, text)
		}
		for _, id := range []string{own.ID, system.ID} {
			if text, ok := read("admin-token", tool, id); !ok {
				t.Fatalf("%s hid job %s from the admin: %s", tool, id, text)
			}
		}
	}
}

func TestSecretRedactionCoversCommonKeyNames(t *testing.T) {
	const value = "placeholder-value-1234"
	for _, sample := range []string{
		`{"x-api-key":"` + value + `"}`,
		`{"Authorization":"Bearer ` + value + `"}`,
		`Authorization: Bearer ` + value,
		`Cookie: session=` + value + `; theme=dark`,
		`passwd=` + value,
		`password: "` + value + `"`,
		`client_secret=` + value + `&grant=x`,
		`{"access_token":"` + value + `","n":1}`,
		`ssh key = ` + value,
		`curl -H "x-api-key: ` + value + `"`,
		`bearer ` + value,
	} {
		if got := redactSecretText(sample); strings.Contains(got, value) || !strings.Contains(got, "[REDACTED]") {
			t.Fatalf("secret survived redaction: %q -> %q", sample, got)
		}
		if got := redactToolArgs(sample); got != "[REDACTED]" {
			t.Fatalf("tool arguments with a secret were recorded: %q -> %q", sample, got)
		}
	}
	for _, plain := range []string{"Summarise the release notes", "read docs/setup.md and list the steps"} {
		if got := redactSecretText(plain); got != plain {
			t.Fatalf("plain text was altered: %q -> %q", plain, got)
		}
	}
}

func TestStoredJobAndTraceRecordsAreRedacted(t *testing.T) {
	const value = "placeholder-value-1234"
	bridge, model := newJobPrivacyBridge(t,
		toolCallReply("unknown_tool", `{"note":"x"}`),
		contentReply("done"),
	)
	bridge.agents.Upsert(AgentDefinition{Name: "gated", Model: "m", Tools: []string{"tiiny_stats"}, Approvals: []string{"tiiny_stats"}, MaxSteps: 2})
	task := "log in with password=" + value + " then report"

	waiting := bridge.startDurableAgentJob(asClient("codex"), "gated", task, "")
	agentJobsRunning.Wait()
	raw, err := os.ReadFile(filepath.Join(agentJobsDir, waiting.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), value) {
		t.Fatalf("a job waiting for approval stores the secret on flash: %s", raw)
	}
	var stored AgentJob
	if json.Unmarshal(raw, &stored) != nil || !strings.Contains(stored.PendingArgs, "[REDACTED]") {
		t.Fatalf("pending arguments are not redacted: %q", stored.PendingArgs)
	}

	if code, body := approveJob(bridge, waiting.ID); code != http.StatusOK {
		t.Fatalf("approve = %d %s", code, body)
	}
	agentJobsRunning.Wait()
	if bodies := model.requestBodies(); !strings.Contains(bodies, value) {
		t.Fatalf("the approved job did not run its original task: %.200s", bodies)
	}
	for _, trace := range bridge.agents.ListTraces() {
		record, _ := json.Marshal(trace)
		if strings.Contains(string(record), value) {
			t.Fatalf("a trace stores the secret: %s", record)
		}
	}
	text := mcpResultText(t, callMCPTool(t, bridge, "admin-token", "job_result", map[string]any{"job_id": waiting.ID}))
	if strings.Contains(text, value) {
		t.Fatalf("job_result returns the secret: %s", text)
	}
}

func TestRecordedErrorsAndToolOutputsAreRedacted(t *testing.T) {
	const value = "placeholder-value-1234"
	trace := AgentRunTrace{}
	recordAgentStep(&trace, AgentStep{Kind: "tool", Tool: "http_request", Output: `HTTP 200 {"api_key":"` + value + `"}`}, nil)
	if strings.Contains(trace.Steps[0].Output, value) {
		t.Fatalf("a recorded tool output keeps the secret: %q", trace.Steps[0].Output)
	}
	if got := redactForRecord("HTTP 401: token="+value+" rejected", maxAgentErrorBytes); strings.Contains(got, value) {
		t.Fatalf("a recorded error keeps the secret: %q", got)
	}
}
