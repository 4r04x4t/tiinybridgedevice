package main

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramAgentReplyNamesUnavailableTools(t *testing.T) {
	bridge, _ := newScriptedAgentBridge(t, Config{OfflineMode: true})
	bridge.agents.Upsert(AgentDefinition{Name: "gated", Model: "m", MaxSteps: 2,
		Tools: []string{"web_search", "tiiny_stats"}, Approvals: []string{"tiiny_stats"}})
	bridge.agents.Upsert(AgentDefinition{Name: "plain", Model: "m", MaxSteps: 2, Tools: []string{"tiiny_health"}})

	reply := bridge.handleTGAgentCommand(context.Background(), "gated look it up")
	lines := strings.Split(reply, "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "Tools unavailable in this run: ") ||
		!strings.Contains(last, "web_search (egress: the bridge runs in offline mode)") ||
		!strings.Contains(last, "tiiny_stats (approval: ") {
		t.Fatalf("agent reply does not end with the unavailable tools: %q", reply)
	}

	hu := tgLangContext(context.Background(), &tgUser{LanguageCode: "hu"})
	if reply := bridge.handleTGAgentCommand(hu, "gated look it up"); !strings.Contains(reply, "Ebben a futásban nem elérhető eszközök: ") {
		t.Fatalf("hungarian agent reply = %q", reply)
	}

	if reply := bridge.handleTGAgentCommand(context.Background(), "plain check"); strings.Contains(reply, "unavailable") {
		t.Fatalf("a run with all its tools names unavailable tools: %q", reply)
	}
}
