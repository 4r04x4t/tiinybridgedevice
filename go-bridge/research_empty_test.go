package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestResearchJobFailsOnAnEmptyModelAnswer(t *testing.T) {
	for _, body := range []string{
		`{"id":"c1","choices":[{"message":{"role":"assistant","content":""}}]}`,
		`{"id":"c1","choices":[]}`,
		`not json at all`,
	} {
		bridge := newResearchBridge(t, http.StatusOK, body)
		got := finishedResearchJob(t, bridge)
		if got.Status != "failed" || got.Report != "" {
			t.Fatalf("reply %s: status = %q report = %q; want failed without a report", body, got.Status, got.Report)
		}
		if !strings.Contains(got.Error, "empty answer") {
			t.Fatalf("reply %s: error = %q; want it to say the model gave an empty answer", body, got.Error)
		}
	}
}
