package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const quotaRouteToken = "test-client-token"

// newQuotaRouteBridge serves every chat call with a reply of 500 tokens, for a
// client that may use 100 tokens a day.
func newQuotaRouteBridge(t *testing.T, client string, webTools bool) *Bridge {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\n", strings.Repeat("word ", 400))
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],` +
			`"usage":{"prompt_tokens":100,"completion_tokens":400,"total_tokens":500}}`))
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() {
		quotaMu.Lock()
		delete(quotaBuckets, client)
		quotaMu.Unlock()
	})
	bridge := newRouteTestBridge(t, Config{
		BridgeToken:    "test-admin-token",
		ClientTokens:   client + "=" + quotaRouteToken + ":tpd=100",
		OpenAIUpstream: upstream.URL + "/v1",
		DefaultModel:   "local-model",
		OfflineMode:    !webTools, // no autoload; it would also turn --web-tools off
		WebTools:       webTools,
		TGToken:        "test-bot-token",
		TGAllowedUsers: "7",
	})
	setTestRouteMode(t, bridge, client, routeModeAuto) // web tools are off in local mode
	return bridge
}

func quotaRouteRequest(bridge *Bridge, path, body, chatID string) *httptest.ResponseRecorder {
	req := lanTestRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+quotaRouteToken)
	if chatID != "" {
		req.Header.Set("X-Tiiny-Telegram-Chat-ID", chatID)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

// The daily token limit of a client token (tpd=) counts what that token used,
// whichever protocol or feature it used it through.
func TestClientDailyQuotaCoversEveryInferenceRoute(t *testing.T) {
	resetTelegramAsyncSlots(t)
	useTelegramClient(t, (&telegramCapture{}).client())
	const chat = `{"model":%q,"messages":[{"role":"user","content":"hello"}]}`
	const messages = `{"model":"local-model","max_tokens":400,"stream":%v,"messages":[{"role":"user","content":"hello"}]}`
	for i, tc := range []struct {
		name, path, body string
		webTools         bool
		chatID           string
		wantFirst        int
	}{
		{"openai chat", "/v1/chat/completions", fmt.Sprintf(chat, "local-model"), false, "", http.StatusOK},
		{"anthropic messages", "/anthropic/v1/messages", fmt.Sprintf(messages, false), false, "", http.StatusOK},
		{"anthropic messages stream", "/anthropic/v1/messages", fmt.Sprintf(messages, true), false, "", http.StatusOK},
		{"agent model", "/v1/chat/completions", fmt.Sprintf(chat, "tiiny-agent:web"), false, "", http.StatusOK},
		{"chat with web tools", "/v1/chat/completions", fmt.Sprintf(chat, "local-model"), true, "", http.StatusOK},
		{"a2a task", "/a2a/tasks", `{"agent":"web","task":"hello"}`, false, "", http.StatusOK},
		{"detached Telegram job", "/v1/chat/completions", fmt.Sprintf(chat, "local-model"), false, "7", http.StatusAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fmt.Sprintf("quota-route-%d", i)
			bridge := newQuotaRouteBridge(t, client, tc.webTools)
			first := quotaRouteRequest(bridge, tc.path, tc.body, tc.chatID)
			waitTelegramAsyncIdle(t)
			if first.Code != tc.wantFirst {
				t.Fatalf("first request = %d: %s", first.Code, first.Body.String())
			}
			if total := bridge.tokens.Snapshot()["total_tokens"]; total < 100 {
				t.Fatalf("the reply was not counted at all: total_tokens = %d", total)
			}
			second := quotaRouteRequest(bridge, tc.path, tc.body, tc.chatID)
			waitTelegramAsyncIdle(t)
			if second.Code != http.StatusTooManyRequests {
				t.Errorf("a request over the daily quota = %d, want 429; tokens counted for the client: %d", second.Code, bridge.tokens.ClientTotal(client))
			}
		})
	}
}
