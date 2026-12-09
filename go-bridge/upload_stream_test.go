package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestFileUploadStreamsBeforeRequestEOF(t *testing.T) {
	const firstChunk = "first-chunk"
	const finalChunk = "-final-chunk"
	firstReceived := make(chan string, 1)
	received := make(chan string, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := make([]byte, len(firstChunk))
		if _, err := io.ReadFull(r.Body, first); err != nil {
			t.Errorf("read first upload chunk: %v", err)
			return
		}
		firstReceived <- string(first)
		<-release
		rest, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read remaining upload: %v", err)
			return
		}
		received <- string(first) + string(rest)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1"})

	requestBody, requestWriter := io.Pipe()
	req := httptest.NewRequest(http.MethodPost, "/v1/files", requestBody)
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		bridge.ServeHTTP(rec, req)
		close(served)
	}()
	defer func() {
		unblock()
		_ = requestWriter.Close()
		_ = requestBody.Close()
	}()

	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(requestWriter, firstChunk)
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Fatalf("write first chunk: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("bridge did not consume the first upload chunk")
	}
	select {
	case got := <-firstReceived:
		if got != firstChunk {
			t.Fatalf("first upstream chunk = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("upstream did not receive upload data before request EOF")
	}

	unblock()
	if _, err := io.WriteString(requestWriter, finalChunk); err != nil {
		t.Fatal(err)
	}
	if err := requestWriter.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("upload request did not complete")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("upload status = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case got := <-received:
		if got != firstChunk+finalChunk {
			t.Fatalf("upstream upload = %q", got)
		}
	default:
		t.Fatal("upstream did not receive complete upload")
	}
}
