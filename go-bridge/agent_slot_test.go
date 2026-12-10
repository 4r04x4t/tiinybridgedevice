package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// slotScript is one agent turn that calls tiiny_chat (which runs inference
// itself and so needs the inference slot), the nested chat answer, and the
// agent's final answer.
func slotScript() []string {
	return []string{
		toolCallReply("tiiny_chat", `{"prompt":"sub question","model":"m"}`),
		`{"choices":[{"message":{"content":"sub answer"}}],"usage":{"total_tokens":1}}`,
		`{"choices":[{"message":{"content":"final answer"}}],"usage":{"total_tokens":1}}`,
	}
}

var slotAgent = AgentDefinition{Name: "delegator", Model: "m", Tools: []string{"tiiny_chat"}, MaxSteps: 3, TimeoutSec: 2}

func assertNestedInferenceRan(t *testing.T, steps []AgentStep, result string) {
	t.Helper()
	if result != "final answer" {
		t.Fatalf("result = %q, want the final answer", result)
	}
	for _, step := range steps {
		if step.Tool == "tiiny_chat" && strings.Contains(step.Output, "sub answer") {
			return
		}
	}
	t.Fatalf("the nested inference call did not get the slot: %+v", steps)
}

func TestDurableJobDoesNotHoldTheInferenceSlotAcrossTools(t *testing.T) {
	previousDir := agentJobsDir
	agentJobsDir = t.TempDir()
	t.Cleanup(func() { agentJobsDir = previousDir })
	bridge, _ := newScriptedAgentBridge(t, Config{}, slotScript()...)
	bridge.agents.Upsert(slotAgent)
	job := bridge.startDurableAgentJob(context.Background(), "delegator", "delegate it", "")
	deadline := time.Now().Add(5 * time.Second)
	status := ""
	for time.Now().Before(deadline) && status != "completed" && status != "failed" {
		time.Sleep(10 * time.Millisecond)
		job.mu.Lock()
		status = job.Status
		job.mu.Unlock()
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if status != "completed" {
		t.Fatalf("job status = %q (%s)", status, job.Error)
	}
	assertNestedInferenceRan(t, job.Steps, job.Result)
}

func TestTiinyAgentChatDoesNotHoldTheInferenceSlotAcrossTools(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"}, slotScript()...)
	bridge.agents.Upsert(slotAgent)
	body := `{"model":"tiiny-agent:delegator","messages":[{"role":"user","content":"delegate it"}]}`
	rec := authTestRequest(bridge, http.MethodPost, "/v1/chat/completions", body, "admin-token", "192.168.1.90:40000")
	if rec.Code != http.StatusOK {
		t.Fatalf("chat = %d %s", rec.Code, rec.Body.String())
	}
	traces := bridge.agents.ListTraces()
	if len(traces) != 1 {
		t.Fatalf("traces = %d, want 1", len(traces))
	}
	assertNestedInferenceRan(t, traces[0].Steps, traces[0].Result)
	select {
	case bridge.npuSem <- struct{}{}:
		<-bridge.npuSem
	default:
		t.Fatal("the inference slot is still held after the request")
	}
}

func TestAgentModelCallQueuesForTheInferenceSlot(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{})
	bridge.agents.Upsert(AgentDefinition{Name: "waiter", Model: "m", Tools: []string{"tiiny_stats"}, TimeoutSec: 1})
	bridge.npuSem <- struct{}{} // another request is using the NPU
	started := time.Now()
	trace, _ := bridge.runAgentLoop(context.Background(), "waiter", "wait", "", "", nil)
	<-bridge.npuSem
	if model.requestBodies() != "" {
		t.Fatal("the agent called the model while another request held the inference slot")
	}
	if trace.Status != "failed" || !strings.Contains(trace.Error, "inference slot") {
		t.Fatalf("trace = %s %q, want a failed run that names the inference slot", trace.Status, trace.Error)
	}
	if waited := time.Since(started); waited > 3*time.Second {
		t.Fatalf("the wait for the slot ignored the run deadline: %s", waited)
	}
}

func TestInferenceSlotIsNotGivenToACancelledCaller(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if release, ok := bridge.acquireInferenceSlot(ctx); ok {
		release()
		t.Fatal("a cancelled caller took the inference slot")
	}
}
