package main

import (
	"context"
	"strings"
	"testing"
)

// A refused /login, /dyndns or /wifi_connect still shows its password or
// token to everyone in the chat, so the message is deleted before the refusal.
func TestTelegramDeletesTheSecretOfARefusedCommand(t *testing.T) {
	const group = int64(-1000321)
	senders := []struct {
		name       string
		user, chat int64
	}{
		{"admin in a group", 7, group},
		{"non-admin in a group", 8, group},
		{"non-admin in a private chat", 8, 8},
	}
	for _, sender := range senders {
		for command, secret := range tgSecretCommandCases {
			t.Run(sender.name+" "+strings.Fields(command)[0], func(t *testing.T) {
				calls := stubTelegramLocalAPI(t)
				bridge, _, deviceCalls := newTelegramAdminBridge(t, "7")
				fake := &tgSecretFake{}

				bridge.handleTGMessage(context.Background(), fake.client(), &tgMessage{
					MessageID: 41, From: &tgUser{ID: sender.user}, Chat: tgChat{ID: sender.chat}, Text: command,
				})

				if len(fake.methods) != 2 || fake.methods[0] != "deleteMessage" || len(fake.deleted) != 1 || fake.deleted[0] != 41 {
					t.Fatalf("the message with the secret was not deleted before the refusal: calls=%v deleted=%v", fake.methods, fake.deleted)
				}
				reply := fake.reply()
				if !strings.Contains(reply, "only for bot admins") || !strings.Contains(reply, "was deleted from this chat") {
					t.Fatalf("refusal = %q, want the admin-only text and the deletion note", reply)
				}
				if strings.Contains(reply, secret) {
					t.Fatalf("the refusal repeats the secret: %q", reply)
				}
				if len(*calls) != 0 || deviceCalls.Load() != 0 {
					t.Fatalf("a refused command had an effect: bridge calls=%v device calls=%d", *calls, deviceCalls.Load())
				}
			})
		}
	}
}

func TestTelegramSaysSoWhenARefusedSecretCouldNotBeDeleted(t *testing.T) {
	bridge, _, _ := newTelegramAdminBridge(t, "7")
	fake := &tgSecretFake{refuseDelete: true}

	bridge.handleTGMessage(context.Background(), fake.client(), &tgMessage{
		MessageID: 41, From: &tgUser{ID: 7}, Chat: tgChat{ID: -1000321}, Text: "/login placeholder-device-password",
	})

	reply := fake.reply()
	if !strings.Contains(reply, "only for bot admins") || !strings.Contains(reply, "Could not delete your message") {
		t.Fatalf("refusal = %q, want the admin-only text and the failed deletion", reply)
	}
	if strings.Contains(reply, "was deleted") {
		t.Fatalf("the refusal claims a deletion that did not happen: %q", reply)
	}
}

// Other refused admin commands carry no secret: their message stays.
func TestTelegramKeepsTheMessageOfAnOrdinaryRefusedCommand(t *testing.T) {
	bridge, _, _ := newTelegramAdminBridge(t, "7")
	fake := &tgSecretFake{}

	bridge.handleTGMessage(context.Background(), fake.client(), &tgMessage{
		MessageID: 41, From: &tgUser{ID: 8}, Chat: tgChat{ID: 8}, Text: "/logs",
	})

	if len(fake.deleted) != 0 || strings.Contains(fake.reply(), "secret") || !strings.Contains(fake.reply(), "only for bot admins") {
		t.Fatalf("calls=%v reply=%q", fake.methods, fake.reply())
	}
}
