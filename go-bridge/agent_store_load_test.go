package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useAgentStateDir(t *testing.T) string {
	t.Helper()
	previous := openWebUICredDir
	openWebUICredDir = t.TempDir()
	t.Cleanup(func() { openWebUICredDir = previous })
	return openWebUICredDir
}

func TestAdminDefinedAgentsSurviveARestart(t *testing.T) {
	dir := useAgentStateDir(t)
	first := newAgentStore()
	first.Upsert(AgentDefinition{Name: "Reviewer", Description: "reviews diffs", Tools: []string{"tiiny_stats"}, Egress: "web"})
	first.Upsert(AgentDefinition{Name: "web", Description: "edited by the admin", Tools: []string{"web_search"}})
	if _, err := os.Stat(filepath.Join(dir, "agents.json")); err != nil {
		t.Fatalf("agents.json was not written: %v", err)
	}

	restarted := newAgentStore()
	reviewer, ok := restarted.Get("reviewer")
	if !ok || reviewer.Description != "reviews diffs" || reviewer.Egress != "web" {
		t.Fatalf("an admin-defined agent was lost on restart: %+v", reviewer)
	}
	if web, _ := restarted.Get("web"); web.Description != "edited by the admin" {
		t.Fatalf("an edited built-in agent was reset on restart: %+v", web)
	}
	if research, ok := restarted.Get("research"); !ok || !research.Builtin {
		t.Fatalf("an untouched built-in agent is missing after restart: %+v", research)
	}
}

func TestAgentsFileIsLoadedWithASizeLimit(t *testing.T) {
	dir := useAgentStateDir(t)
	path := filepath.Join(dir, "agents.json")
	huge := `{"big":{"name":"big","description":"` + strings.Repeat("x", maxAgentsFileBytes) + `"}}`
	if err := os.WriteFile(path, []byte(huge), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := newAgentStore().Get("big"); ok {
		t.Fatal("an oversized agents.json was loaded")
	}
	if err := os.WriteFile(path, []byte(`{"broken":`), 0600); err != nil {
		t.Fatal(err)
	}
	if store := newAgentStore(); len(store.List()) == 0 {
		t.Fatal("a corrupt agents.json removed the built-in agents")
	}
}

func TestEditedBuiltinAgentIsNoLongerTreatedAsBuiltin(t *testing.T) {
	useAgentStateDir(t)
	store := newAgentStore()
	web, _ := store.Get("web")
	web.Description = "edited copy of the built-in, sent back as read"
	store.Upsert(web)
	if reloaded, _ := newAgentStore().Get("web"); reloaded.Description != web.Description {
		t.Fatalf("an edited built-in agent was reset on restart: %+v", reloaded)
	}
}
