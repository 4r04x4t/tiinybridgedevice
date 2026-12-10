package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const structuredFirstReply = `{"choices":[{"message":{"content":"first answer, not json"}}]}`

// newStructuredRepairBridge returns a bridge whose upstream gives an invalid
// first reply and lets repair decide what the repair call gets.
func newStructuredRepairBridge(t *testing.T, repair http.HandlerFunc) (*Bridge, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(structuredFirstReply))
			return
		}
		repair(w, r)
	}))
	t.Cleanup(upstream.Close)
	return newStructuredOutputTestBridge(t, upstream.URL), &calls
}

func TestFailedStructuredRepairKeepsTheFirstReply(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"repair call returns an error status": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("repair exploded: internal detail"))
		},
		"repair call breaks off": func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		},
		"repair reply is too large to hold": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"answer\":42}` +
				strings.Repeat(" ", maxProxyJSONResponseBytes) + `"}}]}`))
		},
	}
	for name, repair := range cases {
		t.Run(name, func(t *testing.T) {
			bridge, calls := newStructuredRepairBridge(t, repair)
			rec := httptest.NewRecorder()

			bridge.ServeHTTP(rec, structuredOutputRequest())

			if calls.Load() != 2 {
				t.Fatalf("upstream calls = %d, want the first reply and one repair", calls.Load())
			}
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "first answer, not json") {
				t.Fatalf("status = %d, %d body bytes starting %.120q; want the first reply kept",
					rec.Code, rec.Body.Len(), rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "repair exploded") {
				t.Fatalf("the repair call's raw error body reached the client: %s", rec.Body.String())
			}
		})
	}
}
