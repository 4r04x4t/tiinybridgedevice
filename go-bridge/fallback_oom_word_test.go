package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// "oom" is an out-of-memory marker only as a word of its own; inside
// ordinary words it must not send the request to another model.
func TestFallbackMatchesOOMOnlyAsAWholeWord(t *testing.T) {
	tests := []struct {
		body string
		want bool
	}{
		{`{"error":{"message":"unknown parameter: room"}}`, false},
		{`{"error":{"message":"zoom level must be between 1 and 20"}}`, false},
		{`{"error":{"message":"bloom filter rejected the prompt, no oomph"}}`, false},
		{`{"error":"OOM"}`, true},
		{`{"error":{"message":"worker killed by oom-killer"}}`, true},
		{`{"error":{"message":"llama runner: OOM while loading"}}`, true},
		{`{"error":{"code":"oom_killed"}}`, true},
		{`oom`, true},
	}
	for _, test := range tests {
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(strings.NewReader(test.body)),
		}
		got, err := isFallbackResponse(resp)
		if err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Errorf("isFallbackResponse(%s) = %v, want %v", test.body, got, test.want)
		}
	}
}
