package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newBatchInputBridge(t *testing.T) (*Bridge, *scriptedModel) {
	t.Helper()
	model := &scriptedModel{}
	server := httptest.NewServer(model)
	t.Cleanup(server.Close)
	return newRouteTestBridge(t, Config{OpenAIUpstream: server.URL + "/v1", DefaultModel: "m", BridgeToken: "admin-token"}), model
}

func batchTestLine(content string) string {
	return `{"model":"m","messages":[{"role":"user","content":"` + content + `"}]}` + "\n"
}

// A long document makes a line of more than 64 KiB, the limit of a default
// bufio.Scanner. That line and the ones after it must run too.
func TestBatchRunsLinesLongerThan64KiB(t *testing.T) {
	bridge, model := newBatchInputBridge(t)
	body := batchTestLine("first") + batchTestLine(strings.Repeat("a long document. ", 5000)+"END") + "\n" + batchTestLine("last")

	created := authTestRequest(bridge, http.MethodPost, "/v1/batch", body, "admin-token", lanTestRemoteAddr)
	job := finishedBatch(t, bridge, created, "admin-token")

	if job.Total != 3 || len(job.Results) != 3 {
		t.Fatalf("sent 3 items, the batch is completed with total=%d and %d results", job.Total, len(job.Results))
	}
	for i, result := range job.Results {
		if result["index"] != float64(i) || result["status"] != float64(http.StatusOK) {
			t.Fatalf("result %d = index %v, status %v", i, result["index"], result["status"])
		}
	}
	if sent := model.requestBodies(); !strings.Contains(sent, "document. END") || !strings.Contains(sent, "last") {
		t.Fatalf("the model did not get every item: %d bytes", len(sent))
	}
}

// A dropped item would look like a finished one and shift the index of the
// later results, so a batch that cannot run as sent is refused as a whole.
func TestBatchThatCannotRunWholeIsRefused(t *testing.T) {
	bridge, model := newBatchInputBridge(t)
	line := batchTestLine("question")
	cases := []struct {
		name, body string
		status     int
		code, says string
	}{
		{"a malformed line", line + "\n{\"model\":\"m\",\n" + line, http.StatusBadRequest, "invalid_batch", "line 3"},
		{"a line that is null", line + "null\n", http.StatusBadRequest, "invalid_batch", "line 2"},
		{"a line that is a list", "[" + strings.TrimSpace(line) + "]\n", http.StatusBadRequest, "invalid_batch", "line 1"},
		{"more than 50 items", strings.Repeat(line, 51), http.StatusBadRequest, "invalid_batch", "50"},
		{"a body over 512 KiB", strings.Repeat(batchTestLine(strings.Repeat("x", 60<<10)), 9), http.StatusRequestEntityTooLarge, "request_too_large", "524288"},
		{"no items", " \n\n", http.StatusBadRequest, "invalid_batch", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := authTestRequest(bridge, http.MethodPost, "/v1/batch", tc.body, "admin-token", lanTestRemoteAddr)
			if rec.Code == http.StatusAccepted {
				job := finishedBatch(t, bridge, rec, "admin-token")
				t.Fatalf("accepted; %d items ran", job.Total)
			}
			assertOpenAIErrorReply(t, rec, tc.status, tc.code)
			if !strings.Contains(rec.Body.String(), tc.says) {
				t.Fatalf("the error does not say %q: %s", tc.says, rec.Body.String())
			}
		})
	}
	if model.requestBodies() != "" {
		t.Fatal("an item of a refused batch ran")
	}
}
