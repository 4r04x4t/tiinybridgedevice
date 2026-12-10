//go:build !mips && !mipsle

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCLIRequestRefusesAnOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), cliMaxResponseBytes+1))
	}))
	defer server.Close()

	_, raw, err := newCLIRequestFunc(server.URL, "")(http.MethodGet, "/router/logs", nil)
	if err == nil {
		t.Fatalf("a %d-byte reply was accepted (%d bytes read)", cliMaxResponseBytes+1, len(raw))
	}
}

func TestCLIRequestAcceptsAResponseAtTheLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), cliMaxResponseBytes))
	}))
	defer server.Close()

	code, raw, err := newCLIRequestFunc(server.URL, "")(http.MethodGet, "/health", nil)
	if err != nil || code != http.StatusOK || len(raw) != cliMaxResponseBytes {
		t.Fatalf("code=%d len=%d err=%v", code, len(raw), err)
	}
}

func TestCLILogsFollowStreamsLinesAndFailsOnAnOversizedLine(t *testing.T) {
	long := strings.Repeat("y", cliMaxStreamLineBytes+1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: first line\n\n"))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("data: " + long + "\n\ndata: after\n\n"))
	}))
	defer server.Close()

	code, stdout, stderr := captureCLIOutput(t, func() int {
		return followSSELogs(server.URL+"/router/logs/stream", "")
	})
	if code == 0 {
		t.Fatalf("an oversized stream line ended with exit 0; stderr=%q", stderr)
	}
	if !strings.HasPrefix(stdout, "first line\n") || strings.Contains(stdout, long) {
		t.Fatalf("stdout = %.80q", stdout)
	}
	if !strings.Contains(stderr, "stream") {
		t.Fatalf("stderr does not explain the failure: %q", stderr)
	}
}

func TestCLILogsFollowPrintsEveryDataLine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: one\n\n: keepalive\n\ndata: two\n\n"))
	}))
	defer server.Close()

	code, stdout, _ := captureCLIOutput(t, func() int {
		return followSSELogs(server.URL+"/router/logs/stream", "")
	})
	if code != 0 || stdout != "one\ntwo\n" {
		t.Fatalf("code=%d stdout=%q", code, stdout)
	}
}

func TestCLILogsFollowExitCodeReportsAStreamFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data: " + strings.Repeat("z", cliMaxStreamLineBytes+1) + "\n\n"))
	}))
	defer server.Close()

	code, _, _ := captureCLIOutput(t, func() int {
		return runRemoteCLI(server.URL, "", []string{"logs", "--follow"})
	})
	if code == 0 {
		t.Fatal("logs --follow exited 0 after the stream failed")
	}
}
