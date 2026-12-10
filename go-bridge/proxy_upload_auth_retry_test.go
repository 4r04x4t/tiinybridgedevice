package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type uploadAuthDevice struct {
	mu      sync.Mutex
	logins  int
	uploads []string
	lists   int
}

func (d *uploadAuthDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.URL.Path == "/api/v1/account/auth" {
		d.logins++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"fresh-device-token"}`))
		return
	}
	if r.URL.Path != "/v1/files" {
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	if r.Method == http.MethodPost {
		d.uploads = append(d.uploads, string(body))
	} else {
		d.lists++
	}
	if r.Header.Get("Authorization") != "Bearer fresh-device-token" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "expired"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"id":"file-1","bytes":` + jsonNumber(len(body)) + `}`))
}

func jsonNumber(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func newUploadAuthBridge(t *testing.T, deviceURL string) *Bridge {
	t.Helper()
	bridge, err := newBridge(Config{
		DeviceIP:       strings.TrimPrefix(deviceURL, "http://"),
		OpenAIUpstream: deviceURL + "/v1",
		AnthropicUp:    deviceURL,
		OllamaUp:       deviceURL,
		TiinyAPIKey:    "stale-device-token",
		TiinyPassword:  "configured-device-password",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}

// The body of a streamed upload is gone after the first attempt. After an
// auth refresh the bridge must ask the client to send it again instead of
// "retrying" with an empty body.
func TestStreamedUploadIsNotReplayedEmptyAfterAuthRefresh(t *testing.T) {
	device := &uploadAuthDevice{}
	server := httptest.NewServer(device)
	defer server.Close()
	bridge := newUploadAuthBridge(t, server.URL)
	const upload = "file-content-that-must-not-be-lost"

	first := httptest.NewRecorder()
	bridge.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader(upload)))

	if first.Code != http.StatusServiceUnavailable || first.Header().Get("Retry-After") == "" {
		t.Fatalf("first upload = %d (Retry-After %q) %s, want a retryable 503",
			first.Code, first.Header().Get("Retry-After"), first.Body.String())
	}
	var payload struct {
		Error struct {
			Message, Type, Code string
		}
	}
	if err := json.Unmarshal(first.Body.Bytes(), &payload); err != nil ||
		payload.Error.Code != "upload_retry_required" || !strings.Contains(payload.Error.Message, "again") {
		t.Fatalf("first upload body = %s (err %v)", first.Body.String(), err)
	}
	if device.logins != 1 || len(device.uploads) != 1 || device.uploads[0] != upload {
		t.Fatalf("logins=%d uploads=%q, want one login and only the original upload", device.logins, device.uploads)
	}

	second := httptest.NewRecorder()
	bridge.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader(upload)))
	if second.Code != http.StatusOK || len(device.uploads) != 2 || device.uploads[1] != upload {
		t.Fatalf("second upload = %d %s uploads=%q", second.Code, second.Body.String(), device.uploads)
	}
}

// A request on an upload path that carries no body can still be retried
// transparently after the token refresh.
func TestBodylessUploadPathRequestStillRetriesAfterAuthRefresh(t *testing.T) {
	device := &uploadAuthDevice{}
	server := httptest.NewServer(device)
	defer server.Close()
	bridge := newUploadAuthBridge(t, server.URL)

	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/files", nil))

	if rec.Code != http.StatusOK || device.logins != 1 || device.lists != 2 {
		t.Fatalf("list = %d %s logins=%d lists=%d", rec.Code, rec.Body.String(), device.logins, device.lists)
	}
}
