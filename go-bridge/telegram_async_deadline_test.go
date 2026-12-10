package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tgAsyncTestTimeout = 500 * time.Millisecond

// newSlowAsyncBridge starts a device whose reply headers come at once and
// whose body comes after bodyDelay, and a fake Telegram API whose messages
// arrive on the returned channel.
func newSlowAsyncBridge(t *testing.T, bodyDelay time.Duration) (*Bridge, chan string) {
	t.Helper()
	resetTelegramAsyncSlots(t)
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-time.After(bodyDelay):
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"slow answer"}}]}`))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(device.Close)
	texts := make(chan string, 8)
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		texts <- payload.Text
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	t.Cleanup(telegram.Close)
	useTestTelegramAPI(t, telegram.URL)
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: device.URL + "/v1", TGToken: "test-telegram-token", TGAllowedUsers: "7",
		TGModel: "m", Timeout: tgAsyncTestTimeout,
	})
	return bridge, texts
}

func runSlowAsyncJob(t *testing.T, bodyDelay time.Duration) string {
	t.Helper()
	bridge, texts := newSlowAsyncBridge(t, bodyDelay)
	rec := postAsyncTelegramJob(bridge, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	waitTelegramAsyncIdle(t)
	select {
	case text := <-texts:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("the detached job sent nothing to Telegram")
	}
	return ""
}

// An answer that takes longer than the upstream timeout but less than the job
// deadline is delivered.
func TestTelegramAsyncSlowAnswerIsDelivered(t *testing.T) {
	text := runSlowAsyncJob(t, tgAsyncTestTimeout*6/5)
	if !strings.Contains(text, "slow answer") || !strings.HasPrefix(text, "[job") {
		t.Fatalf("delivered text = %q", text)
	}
}

// A job that outlives its deadline tells the user so, with its job id.
func TestTelegramAsyncExpiredJobSaysItTookTooLong(t *testing.T) {
	text := runSlowAsyncJob(t, time.Minute)
	if !strings.Contains(text, "took too long") || !strings.HasPrefix(text, "[job") {
		t.Fatalf("delivered text = %q", text)
	}
}
