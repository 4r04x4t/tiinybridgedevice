package main

import (
	"net/http"
	"testing"
)

// discardFlushWriter is a ResponseWriter that drops the body, so an
// allocation count sees only the adapter's own work.
type discardFlushWriter struct{ header http.Header }

func (w *discardFlushWriter) Header() http.Header         { return w.header }
func (w *discardFlushWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardFlushWriter) WriteHeader(int)             {}
func (w *discardFlushWriter) Flush()                      {}

// A plain text chunk is decoded into a small typed struct, not a generic
// map; the map decoder needed about 37 allocations per chunk here.
func TestResponsesStreamTextChunkAllocations(t *testing.T) {
	stream := newResponsesStream(&discardFlushWriter{header: http.Header{}}, "m")
	line := []byte(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"token"},"finish_reason":null}],"timings":{"predicted_n":1,"predicted_ms":7.5}}`)
	stream.handleLine(line) // opens the message item
	allocs := testing.AllocsPerRun(200, func() { stream.handleLine(line) })
	t.Logf("allocations per text chunk: %.0f", allocs)
	if allocs > 25 {
		t.Fatalf("handleLine allocates %.0f times per text chunk, want at most 25", allocs)
	}
}
