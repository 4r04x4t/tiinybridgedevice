package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBatchItemsRunWithTheCallersOwnToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer upstream.Close()
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: upstream.URL + "/v1",
		BridgeToken:    "admin-token",
		ClientTokens:   "batch-client=batch-token:rpm=3",
		DefaultModel:   "m",
	})
	t.Cleanup(func() {
		quotaMu.Lock()
		delete(quotaBuckets, "batch-client")
		quotaMu.Unlock()
	})
	const lan = "192.168.1.80:40000"
	item := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	body := strings.Repeat(item+"\n", 6)

	created := authTestRequest(bridge, http.MethodPost, "/v1/batch", body, "batch-token", lan)
	if created.Code != http.StatusAccepted {
		t.Fatalf("create batch = %d %s", created.Code, created.Body.String())
	}
	var job struct {
		ID      string `json:"batch_id"`
		Status  string `json:"status"`
		Results []struct {
			Status int `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("batch response: %v %s", err, created.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for job.Status != "completed" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		rec := authTestRequest(bridge, http.MethodGet, "/v1/batch/"+job.ID, "", "admin-token", lan)
		_ = json.Unmarshal(rec.Body.Bytes(), &job)
	}
	if job.Status != "completed" || len(job.Results) != 6 {
		t.Fatalf("batch did not complete: status=%s results=%d", job.Status, len(job.Results))
	}
	limited := 0
	for _, result := range job.Results {
		if result.Status == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatalf("all 6 items ran although the client is limited to 3 requests per minute: the batch bypassed the client's quota")
	}
}
