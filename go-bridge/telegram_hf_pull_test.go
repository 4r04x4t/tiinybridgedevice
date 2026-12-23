package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const telegramPullModel = "hf.co/org/telegram-pull:Q4_K_M"

// runTelegramHFPull sends /hf_pull to a bot whose OpenWebUI answers the pull
// with stream and returns what the bot sent. It waits until the pull has ended
// and given its slot back: the bridge runs one pull at a time.
func runTelegramHFPull(t *testing.T, stream http.HandlerFunc) string {
	t.Helper()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"siblings":[{"rfilename":"telegram-pull-Q4_K_M.gguf","size":1000}]}`))
	}))
	t.Cleanup(hub.Close)
	previousHub := hfBaseURL
	hfBaseURL = hub.URL
	t.Cleanup(func() { hfBaseURL = previousHub })

	routes := http.NewServeMux()
	routes.HandleFunc("/api/v1/auths/signin", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"owui-session"}`))
	})
	routes.HandleFunc("/ollama/api/pull", stream)
	routes.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	device := httptest.NewServer(routes)
	t.Cleanup(device.Close)
	base, _ := url.Parse(device.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: base.Host, OllamaPort: base.Port(), TGToken: "test-bot-token", TGAllowedUsers: "7",
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password",
	})

	capture := &telegramCapture{}
	sendTelegramText(bridge, capture, 7, 7, "/hf_pull "+telegramPullModel)
	waitFor(t, "the final message of the pull", func() bool {
		sent := capture.texts()
		return strings.Contains(sent, "HF pull finished") || strings.Contains(sent, "HF pull failed")
	})
	waitFor(t, "the pull slot to be free again", func() bool { return len(bridge.longSlots["/router/hf/ollama/pull"]) == 0 })
	return capture.texts()
}

func writePullLines(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
	w.(http.Flusher).Flush()
}

func TestTelegramHFPullReportsAFinishedDownload(t *testing.T) {
	sent := runTelegramHFPull(t, func(w http.ResponseWriter, _ *http.Request) {
		writePullLines(w, `{"status":"pulling manifest"}`, `{"status":"success"}`)
	})
	if !strings.Contains(sent, "HF pull finished for "+telegramPullModel+" (status=success)") {
		t.Fatalf("bot sent %q", sent)
	}
}

// Ollama ends a good pull with {"status":"success"}. A stream that breaks off
// before it (the Tiiny restarts, the link drops) is not a finished download.
func TestTelegramHFPullReportsACutDownloadAsFailed(t *testing.T) {
	sent := runTelegramHFPull(t, func(w http.ResponseWriter, _ *http.Request) {
		writePullLines(w, `{"status":"pulling manifest"}`, `{"status":"pulling 1a2b3c","total":1000,"completed":50}`)
		panic(http.ErrAbortHandler)
	})
	if strings.Contains(sent, "finished") || !strings.Contains(sent, "HF pull failed for "+telegramPullModel) {
		t.Fatalf("bot sent %q, want a failed pull", sent)
	}
}

// The bot stops reading at an error line. More data after it must not leave
// the relay blocked: it holds the only pull slot of the bridge.
func TestTelegramHFPullErrorFreesThePullSlot(t *testing.T) {
	sent := runTelegramHFPull(t, func(w http.ResponseWriter, _ *http.Request) {
		writePullLines(w, `{"error":"no space left on device"}`)
		writePullLines(w, strings.Repeat(`{"status":"cleaning up"}`+"\n", 4000))
	})
	if !strings.Contains(sent, "no space left on device") {
		t.Fatalf("bot sent %q", sent)
	}
}

func TestTelegramHFPullResultText(t *testing.T) {
	const cut, limit = "ended before the model was complete", "limit of 30 minutes"
	cases := []struct {
		name string
		end  tgHFPullEnd
		want string
	}{
		{"success", tgHFPullEnd{status: "success", code: 200}, "HF pull finished"},
		{"success just before the limit", tgHFPullEnd{status: "success", code: 200, expired: true}, "HF pull finished"},
		{"cut stream", tgHFPullEnd{status: "pulling 1a2b3c", code: 200}, cut},
		{"empty stream", tgHFPullEnd{code: 200}, cut},
		{"time limit", tgHFPullEnd{status: "pulling 1a2b3c", code: 200, expired: true}, limit},
		{"error line", tgHFPullEnd{status: "pulling 1a2b3c", code: 200, err: errors.New("disk full")}, "disk full"},
		{"refused", tgHFPullEnd{code: 503}, "HTTP 503"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.end.text(context.Background(), telegramPullModel)
			if !strings.Contains(got, tc.want) || strings.Contains(got, "finished") != (tc.end.status == "success") {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
		})
	}
}
