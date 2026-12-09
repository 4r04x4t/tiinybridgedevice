package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestForwardItemAndActionPrompt(t *testing.T) {
	message := &tgMessage{
		Chat:        tgChat{ID: 42},
		ForwardDate: 1,
		Document: &tgFileObj{
			FileID:   "file-1",
			FileName: "notes.txt",
			MimeType: "text/plain",
		},
		Caption: "review",
	}
	if !isForwardedTGMessage(message) || !hasTGMessageContent(message) {
		t.Fatal("forwarded document was not recognized")
	}
	item := forwardItemFromMessage(message)
	if item.Kind != "document" || item.FileID != "file-1" || item.Text != "review" {
		t.Fatalf("forward item = %#v", item)
	}
	prompt, ok := tgForwardActionPrompt("tasks", "one\ntwo")
	if !ok || !strings.Contains(prompt, "action items") || !strings.Contains(prompt, "two") {
		t.Fatalf("action prompt = %q %v", prompt, ok)
	}
}

func TestProcessForwardedTextUsesDeterministicModel(t *testing.T) {
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		MockModel:      true,
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	state := getOrCreateTGChatState(77)
	tgConvMu.Lock()
	state.Model = mockModelID
	tgConvMu.Unlock()
	reply, err := bridge.processTGForwardAction(context.Background(), bridge.httpClient, tgForwardItem{
		ChatID: 77,
		Kind:   "text",
		Text:   "Deploy after tests.",
	}, "summary")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "mock response: Summarize") {
		t.Fatalf("reply = %q", reply)
	}
}

func TestSaveForwardedTextToVault(t *testing.T) {
	var uploaded string
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/kb/upload" || r.Host != "kb.tiiny.local" {
			t.Errorf("unexpected Vault request %s %s", r.Host, r.URL.Path)
		}
		if err := r.ParseMultipartForm(64 * 1024); err != nil {
			t.Error(err)
		}
		file, _, err := r.FormFile("file")
		if err == nil {
			raw := make([]byte, 1024)
			n, _ := file.Read(raw)
			uploaded = string(raw[:n])
			_ = file.Close()
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer device.Close()
	deviceAddress := strings.TrimPrefix(device.URL, "http://")
	bridge, err := newBridge(Config{
		OpenAIUpstream: "http://127.0.0.1:1/v1",
		AnthropicUp:    "http://127.0.0.1:1",
		OllamaUp:       "http://127.0.0.1:1",
		DeviceIP:       deviceAddress,
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := bridge.processTGForwardAction(context.Background(), bridge.httpClient, tgForwardItem{
		ChatID: 77,
		Kind:   "text",
		Text:   "saved note",
	}, "vault")
	if err != nil {
		t.Fatal(err)
	}
	if uploaded != "saved note" || !strings.Contains(reply, "Saved") {
		t.Fatalf("uploaded=%q reply=%q", uploaded, reply)
	}
}
