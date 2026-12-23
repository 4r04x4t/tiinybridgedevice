package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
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

const forwardCaption = "Meeting moved to Friday 14:00, room 3"

// forwardedPost is an update as Telegram sends it for a forwarded channel
// post: media with a caption and no text.
func forwardedPost(t *testing.T, media, caption string) tgUpdate {
	t.Helper()
	raw := `{"update_id":1,"message":{"message_id":5,"from":{"id":7},"chat":{"id":7,"type":"private"},"date":1,
		"forward_origin":{"type":"channel","chat":{"id":-1001,"type":"channel"},"message_id":9,"date":1},"forward_date":1,
		` + media + `,"caption":"` + caption + `"}}`
	var update tgUpdate
	if err := json.Unmarshal([]byte(raw), &update); err != nil {
		t.Fatal(err)
	}
	return update
}

// forwardVaultBridge is a bridge whose vision model describes every picture
// as "a picture of a door" and whose Vault uploads arrive on the channel.
func forwardVaultBridge(t *testing.T) (*Bridge, chan string) {
	t.Helper()
	uploads := make(chan string, 1)
	bridge := newTelegramMediaBridge(t, tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/v1/chat/completions": func(req *http.Request) (*http.Response, error) {
			return telegramHTTPResponse(req, `{"choices":[{"message":{"content":"a picture of a door"}}]}`), nil
		},
		"/kb/upload": func(req *http.Request) (*http.Response, error) {
			file, _, err := req.FormFile("file")
			if err != nil {
				return nil, err
			}
			content, err := io.ReadAll(file)
			uploads <- string(content)
			return telegramHTTPResponse(req, `{"ok":true}`), err
		},
	}))
	return bridge, uploads
}

// saveForwardedPost forwards a post to the bot, presses "Save to Vault" and
// returns what the bot sent. Every file the bot downloads holds fileText.
func saveForwardedPost(t *testing.T, bridge *Bridge, update tgUpdate, fileText string) string {
	t.Helper()
	useTelegramUpdateSlots(t, tgMaxUpdateHandlers)
	useTelegramControlSlots(t, tgMaxControlHandlers)
	capture := &telegramCapture{}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/getFile"):
			return telegramHTTPResponse(req, `{"ok":true,"result":{"file_path":"files/f","file_size":1}}`), nil
		case strings.Contains(req.URL.Path, "/file/bot"):
			return telegramHTTPResponse(req, fileText), nil
		}
		return capture.client().Transport.RoundTrip(req)
	})}
	bridge.tgDispatchUpdate(context.Background(), client, update)
	waitTelegramHandlersIdle(t)
	button := regexp.MustCompile(`proc:\w+:vault`).FindString(capture.all())
	if button == "" {
		t.Fatalf("the bot offered no Vault button: %s", capture.all())
	}
	bridge.tgDispatchUpdate(context.Background(), client, tgButtonUpdate(2, button))
	waitTelegramHandlersIdle(t)
	return capture.texts()
}

// The real text of a channel post is the caption under its picture or video.
// It must be saved with the text read from the media, and a post without any
// text must not become an empty file that the bot reports as saved.
func TestTelegramForwardSavesTheCaption(t *testing.T) {
	const (
		video    = `"video":{"file_id":"v1","duration":9,"width":1,"height":1}`
		photo    = `"photo":[{"file_id":"p1","file_size":1,"width":1,"height":1}]`
		document = `"document":{"file_id":"d1","file_name":"notes.txt","mime_type":"text/plain"}`
	)
	cases := []struct{ name, media, caption, fileText, saved string }{
		{"video", video, forwardCaption, "", forwardCaption},
		{"photo", photo, forwardCaption, "jpg", forwardCaption + "\n\na picture of a door"},
		{"document", document, forwardCaption, "the notes", forwardCaption + "\n\nthe notes"},
		{"document without a caption", document, "", "the notes", "the notes"},
		{"empty document", document, "", "\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge, uploads := forwardVaultBridge(t)
			reply := saveForwardedPost(t, bridge, forwardedPost(t, tc.media, tc.caption), tc.fileText)
			select {
			case saved := <-uploads:
				if tc.saved == "" || saved != tc.saved {
					t.Fatalf("Vault file = %q, want %q; the bot said %q", saved, tc.saved, reply)
				}
			default:
				if tc.saved != "" || !strings.Contains(reply, "Process failed: there is no text") {
					t.Fatalf("nothing was saved, want %q; the bot said %q", tc.saved, reply)
				}
			}
		})
	}
}

// Voice and audio posts can carry a caption as well.
func TestForwardItemKeepsTheCaptionOfEveryKind(t *testing.T) {
	file := &tgFileObj{FileID: "f1"}
	for kind, message := range map[string]*tgMessage{
		"text":     {},
		"photo":    {Photo: []tgPhotoSize{{FileID: "p1"}}},
		"voice":    {Voice: file},
		"audio":    {Audio: file},
		"document": {Document: file},
	} {
		message.Caption = " " + forwardCaption + " "
		if item := forwardItemFromMessage(message); item.Kind != kind || item.Text != forwardCaption {
			t.Errorf("%s: item = %+v, want the caption as its text", kind, item)
		}
	}
}
