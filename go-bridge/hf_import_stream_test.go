package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newImportBridge(t *testing.T, device http.Handler) *Bridge {
	t.Helper()
	server := httptest.NewServer(device)
	t.Cleanup(server.Close)
	return newRouteTestBridge(t, Config{DeviceIP: strings.TrimPrefix(server.URL, "http://")})
}

// The device keeps the event stream open while an import runs. The client
// must see each event when it happens, not when the import is over.
func TestRouterHFImportEventsAreStreamedNotBuffered(t *testing.T) {
	release := make(chan struct{})
	bridge := newImportBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "data: last\n\n")
	}))
	front := httptest.NewServer(bridge)
	defer front.Close()
	defer close(release)

	// The deadline only matters when the bridge buffers: then no header arrives.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, front.URL+"/router/hf/import/events?model_id=owner%2Frepo", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("no reply while the device kept the event stream open: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status = %d content type = %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	first := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if line != "data: first\n" {
			t.Fatalf("first event = %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first event did not reach the client while the device kept the stream open")
	}
}

// An error reply from the device is read with a bound, whatever its size.
func TestRouterHFImportBoundsDeviceErrorReplies(t *testing.T) {
	const deviceBytes = 3 * 1024 * 1024
	bridge := newImportBridge(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(bytes.Repeat([]byte("x"), deviceBytes))
	}))
	for _, target := range []struct{ method, path, body string }{
		{http.MethodPost, "/router/hf/import", `{"hf_url":"https://huggingface.co/owner/repo"}`},
		{http.MethodGet, "/router/hf/import/events", ""},
	} {
		rec := httptest.NewRecorder()
		bridge.ServeHTTP(rec, httptest.NewRequest(target.method, target.path, strings.NewReader(target.body)))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s: status = %d", target.path, rec.Code)
		}
		if rec.Body.Len() > maxImportErrorBytes+4096 {
			t.Fatalf("%s: relayed %d bytes of a %d byte error reply; want at most about %d", target.path, rec.Body.Len(), deviceBytes, maxImportErrorBytes)
		}
		if !strings.Contains(rec.Body.String(), `"error":{`) {
			t.Fatalf("%s: error reply is not in the OpenAI shape", target.path)
		}
	}
}
