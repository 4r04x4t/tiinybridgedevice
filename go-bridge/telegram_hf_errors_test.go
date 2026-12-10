package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// useTGChatModel sets the model of a Telegram chat for one test.
func useTGChatModel(t *testing.T, chatID int64, model string) {
	t.Helper()
	st := getOrCreateTGChatState(chatID)
	tgConvMu.Lock()
	st.Model = model
	tgConvMu.Unlock()
	t.Cleanup(func() {
		tgConvMu.Lock()
		st.Model = ""
		st.History = nil
		tgConvMu.Unlock()
	})
}

// A failed hf.co/ chat gives a translated line in Telegram, not raw JSON.
func TestTelegramHFChatErrorsAreTranslated(t *testing.T) {
	cases := []struct {
		fake *fakeHFDevice
		lang string
		want string
	}{
		{&fakeHFDevice{signInStatus: http.StatusUnauthorized}, "en", "OPENWEBUI_"},
		{&fakeHFDevice{signInStatus: http.StatusUnauthorized}, "hu", "nem tudott bejelentkezni"},
		{&fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: owuiNotPulledBody}, "en", "/hf_pull " + hfTestModel},
		{&fakeHFDevice{chatStatus: http.StatusBadRequest, chatBody: `{"detail":"does not support tools"}`}, "en", "tool"},
	}
	for i, tc := range cases {
		bridge := newFakeHFBridge(t, tc.fake, "", Config{})
		chatID := int64(9100 + i)
		useTGChatModel(t, chatID, hfTestModel)
		reply := bridge.tgChatWithMemory(withLang(context.Background(), tc.lang), chatID, "hi")
		if !strings.Contains(reply, tc.want) || strings.Contains(reply, `{"error"`) {
			t.Fatalf("case %d (%s): reply = %q, want it to mention %q without raw JSON", i, tc.lang, reply, tc.want)
		}
	}
}
