package main

import (
	"context"
	"strings"
	"testing"
)

// TestHealthIncidentAlertReachesAdminChatOncePerIncident drives a component
// through an incident, a repeated failed check, a recovery, a repeated
// healthy check and a second incident, and checks what the fake Telegram API
// received: one alert when the incident opens, one when it closes.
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
	text := recorderText(recorder, 0)
	if !strings.Contains(text, "fake_component") || !strings.Contains(text, "probe detail") {
		t.Fatalf("incident alert text = %q", text)
	}

	healthy = true
	registry.checkComponent(ctx, component)
	chats = recorder.waitChats(t, 2)
	if len(chats) != 2 {
		t.Fatalf("alert chats after recovery = %v, want two alerts", chats)
	}
	if text := recorderText(recorder, 1); !strings.Contains(text, "recovered") || !strings.Contains(text, "fake_component") {
		t.Fatalf("recovery alert text = %q", text)
	}

	registry.checkComponent(ctx, component)
	if chats = recorder.waitChats(t, 2); len(chats) != 2 {
		t.Fatalf("a second healthy check sent another alert: %v", chats)
	}

	healthy = false
	registry.checkComponent(ctx, component)
	chats = recorder.waitChats(t, 3)
	if len(chats) != 3 || chats[0] != 8 || chats[1] != 8 || chats[2] != 8 {
		t.Fatalf("alert chats after a second incident = %v, want three alerts to chat 8", chats)
	}
	if text := recorderText(recorder, 2); !strings.Contains(text, "degraded") {
		t.Fatalf("second incident alert text = %q", text)
	}
}

func recorderText(recorder *alertRecorder, i int) string {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if i >= len(recorder.texts) {
		return ""
	}
	return recorder.texts[i]
}
