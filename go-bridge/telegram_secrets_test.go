package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// tgSecretFake records the Bot API calls in order and can refuse
// deleteMessage, as Telegram does for a message the bot may not delete.
type tgSecretFake struct {
	refuseDelete bool

	mu      sync.Mutex
	methods []string
	deleted []float64
	texts   []string
}

func (f *tgSecretFake) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.methods = append(f.methods, method)
		if text, ok := body["text"].(string); ok {
			f.texts = append(f.texts, text)
		}
		if method != "deleteMessage" {
			return telegramHTTPResponse(req, `{"ok":true,"result":{"message_id":2}}`), nil
		}
		if f.refuseDelete {
			return telegramStatusResponse(req, http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted"}`), nil
		}
		id, _ := body["message_id"].(float64)
		f.deleted = append(f.deleted, id)
		return telegramHTTPResponse(req, `{"ok":true,"result":true}`), nil
	})}
}

func (f *tgSecretFake) reply() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.texts, "\n")
}

var tgSecretCommandCases = map[string]string{
	"/login placeholder-device-password":                  "placeholder-device-password",
	"/dyndns duckdns example.invalid placeholder-token":   "placeholder-token",
	"/wifi_connect lab-network|placeholder-wifi-password": "placeholder-wifi-password",
	"/wifi_connect missing-separator-placeholder":         "missing-separator-placeholder",
}

func sendTelegramSecretCommand(t *testing.T, fake *tgSecretFake, command string) {
	t.Helper()
	stubTelegramLocalAPI(t)
	bridge := newTelegramMediaBridge(t, telegramDeviceTestClient())
	bridge.handleTGMessage(context.Background(), fake.client(), &tgMessage{
		MessageID: 41, From: &tgUser{ID: 7}, Chat: tgChat{ID: 7}, Text: command,
	})
}

func TestTelegramDeletesMessagesThatCarrySecrets(t *testing.T) {
	for command, secret := range tgSecretCommandCases {
		t.Run(strings.Fields(command)[0], func(t *testing.T) {
			fake := &tgSecretFake{}

			sendTelegramSecretCommand(t, fake, command)

			if len(fake.methods) == 0 || fake.methods[0] != "deleteMessage" || len(fake.deleted) != 1 || fake.deleted[0] != 41 {
				t.Fatalf("the message with the secret was not deleted first: calls=%v deleted=%v", fake.methods, fake.deleted)
			}
			if !strings.Contains(fake.reply(), "was deleted from this chat") {
				t.Fatalf("the user was not told about the deletion: %q", fake.reply())
			}
			if strings.Contains(fake.reply(), secret) {
				t.Fatalf("the reply repeats the secret: %q", fake.reply())
			}
		})
	}
}

func TestTelegramSaysSoWhenASecretMessageCouldNotBeDeleted(t *testing.T) {
	for command := range tgSecretCommandCases {
		t.Run(strings.Fields(command)[0], func(t *testing.T) {
			fake := &tgSecretFake{refuseDelete: true}

			sendTelegramSecretCommand(t, fake, command)

			reply := fake.reply()
			if !strings.Contains(reply, "Could not delete your message") {
				t.Fatalf("a failed deletion was not reported: %q", reply)
			}
			if strings.Contains(reply, "was deleted") || strings.Contains(reply, "message deleted") || strings.Contains(reply, "deleted automatically") {
				t.Fatalf("the reply claims a deletion that did not happen: %q", reply)
			}
		})
	}
}

func TestSecretMessageNotesAreTranslated(t *testing.T) {
	for _, key := range []string{"telegram.secret_message_deleted", "telegram.secret_message_not_deleted"} {
		english, hungarian := tr("en", key), tr("hu", key)
		if english == key || hungarian == key || english == hungarian {
			t.Errorf("%s: en=%q hu=%q", key, english, hungarian)
		}
	}
}
