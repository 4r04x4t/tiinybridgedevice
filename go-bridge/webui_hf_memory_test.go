package main

import (
	"strings"
	"testing"
)

// The GGUF fallback card offers Load and Unload per hf.co model, a memory
// overview, a confirmed "Free memory", and the make-room setting is saved.
func TestWebUIHasTheHFMemoryControls(t *testing.T) {
	page := servedWebUI(t)
	for _, marker := range []string{
		"['load', 'Load', ''], ['unload', 'Unload', '']",
		"hfState('ollama/' + btn.dataset.ollamaAction, { model })",
		`data-action="showHFMemory"`, `data-action="freeHFMemory"`,
		"hfState('memory')", "hfState('ollama/unload', { all: true })",
		`<select id="setHFRoom">`,
	} {
		if !strings.Contains(page, marker) {
			t.Errorf("WebUI lacks %q", marker)
		}
	}
	// Anywhere else on the page the field would be text, not a setting that is posted.
	if !strings.Contains(webuiFunction(t, page, "saveSettings"), "hf_make_room: byId('setHFRoom').value,") {
		t.Error("saveSettings does not post hf_make_room")
	}
}

// Text before the doctype is shown above the header and puts browsers into
// quirks mode.
func TestWebUIStartsWithItsDoctype(t *testing.T) {
	page := servedWebUI(t)
	if !strings.HasPrefix(page, "<!doctype html>\n") {
		t.Errorf("the page starts with %q", page[:min(len(page), 60)])
	}
}

// "Stop web apps" with every box unticked says that nothing was stopped and
// sends no request: a bridge older than the page reads an empty list as "all".
func TestWebUIStopWebAppsNeedsATickedApp(t *testing.T) {
	stop := webuiFunction(t, servedWebUI(t), "stopWebAppsMemory")
	ticked := strings.Index(stop, "const apps = cs.filter(x => x.c.checked)")
	guard := strings.Index(stop, "if (!apps.length) { setPre('hfOllamaOut', t('webui.status.no_app_selected', ")
	request := strings.Index(stop, "api('/router/memory/stop-webapps', post(")
	if ticked < 0 || request < 0 {
		t.Fatalf("stopWebAppsMemory no longer posts the ticked apps:\n%s", stop)
	}
	if guard < ticked || guard > request {
		t.Error("stopWebAppsMemory posts an empty selection instead of saying that nothing was stopped")
	}
}
