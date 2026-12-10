package main

import (
	"context"
	"strings"
	"testing"
)

// TestHealthIncidentAlertReachesAdminChatOncePerIncident drives a component
// through an incident, a repeated failed check, a recovery and a second
// incident, and checks what the fake Telegram API received.
func TestHealthIncidentAlertReachesAdminChatOncePerIncident(t *testing.T) {
	bridge, recorder := newAlertTestBridge(t, "7,8", "8")
	registry := newHealthRegistry(bridge)
	healthy := false
	component := componentDefinition{
		name: "fake_component",
		probe: func(context.Context) (bool, string, error) {
			return healthy, "probe detail", nil
		},
	}
	ctx := context.Background()

	registry.checkComponent(ctx, component)
	registry.checkComponent(ctx, component)
	chats := recorder.waitChats(t, 1)
	if len(chats) != 1 || chats[0] != 8 {
		t.Fatalf("incident alert chats = %v, want one alert to admin chat 8", chats)
	}
	recorder.mu.Lock()
	text := recorder.texts[0]
	recorder.mu.Unlock()
	if !strings.Contains(text, "fake_component") || !strings.Contains(text, "probe detail") {
		t.Fatalf("incident alert text = %q", text)
	}

	healthy = true
	registry.checkComponent(ctx, component)
	healthy = false
	registry.checkComponent(ctx, component)
	chats = recorder.waitChats(t, 2)
	if len(chats) != 2 || chats[0] != 8 || chats[1] != 8 {
		t.Fatalf("alert chats after a second incident = %v, want two alerts to chat 8", chats)
	}
}
