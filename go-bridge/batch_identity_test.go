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

// postWithHeaders posts body to path as a LAN client that sends headers.
func postWithHeaders(bridge *Bridge, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := lanTestRequest(http.MethodPost, path, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

// finishedBatch waits until the batch accepted in created has run and returns it.
func finishedBatch(t *testing.T, bridge *Bridge, created *httptest.ResponseRecorder, token string) BatchJob {
	t.Helper()
	var job BatchJob
	if err := json.Unmarshal(created.Body.Bytes(), &job); err != nil || created.Code != http.StatusAccepted {
		t.Fatalf("create batch = %d %s", created.Code, created.Body.String())
	}
	id := job.ID
	waitFor(t, "the batch to finish", func() bool {
		rec := authTestRequest(bridge, http.MethodGet, "/v1/batch/"+id, "", token, lanTestRemoteAddr)
		job = BatchJob{}
		return json.Unmarshal(rec.Body.Bytes(), &job) == nil && job.Status == "completed"
	})
	return job
}

const privateBatchItem = `{"model":"m","messages":[{"role":"user","content":"private question"}]}`

// X-EGRESS: local promises that a request gets no web tools. Batch items that
// lost the header would run as the "web" agent, which may send the prompt to
// a public search engine.
func TestBatchItemsKeepTheCallersLocalEgress(t *testing.T) {
	model := &scriptedModel{}
	server := httptest.NewServer(model)
	t.Cleanup(server.Close)
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: server.URL + "/v1", DefaultModel: "m", WebTools: true,
		BridgeToken: "admin-token", ClientTokens: "codex=client-token",
	})
	setTestRouteMode(t, bridge, "codex", "auto")
	headers := map[string]string{"Authorization": "Bearer client-token", "X-EGRESS": "local"}

	direct := postWithHeaders(bridge, "/v1/chat/completions", privateBatchItem, headers)
	if direct.Code != http.StatusOK || strings.Contains(model.requestBodies(), "web_search") {
		t.Fatalf("a direct chat with X-EGRESS: local = %d, the model got %s", direct.Code, model.requestBodies())
	}
	job := finishedBatch(t, bridge, postWithHeaders(bridge, "/v1/batch", privateBatchItem, headers), "client-token")
	if len(job.Results) != 1 || job.Results[0]["status"] != float64(http.StatusOK) {
		t.Fatalf("the batch item did not run: %+v", job)
	}
	if strings.Contains(model.requestBodies(), "web_search") {
		t.Fatal("a batch sent with X-EGRESS: local offered web tools to the model")
	}
}

// The admin token may act for a named client. The items must follow the route
// of that client ("laptop", local), not the one of "admin" (cloud).
func TestBatchItemsKeepTheNamedClientsRoute(t *testing.T) {
	local, cloud := &scriptedModel{}, &scriptedModel{}
	localServer, cloudServer := httptest.NewServer(local), httptest.NewServer(cloud)
	t.Cleanup(localServer.Close)
	t.Cleanup(cloudServer.Close)
	bridge := newRouteTestBridge(t, Config{
		OpenAIUpstream: localServer.URL + "/v1", DefaultModel: "m", BridgeToken: "admin-token",
		CloudOpenAIUpstream: cloudServer.URL, CloudOpenAIAPIKey: "placeholder-key",
	})
	setTestRouteMode(t, bridge, "laptop", "local")
	setTestRouteMode(t, bridge, "admin", "cloud")

	created := postWithHeaders(bridge, "/v1/batch", privateBatchItem,
		map[string]string{"Authorization": "Bearer admin-token", "X-Tiiny-Client": "laptop"})
	finishedBatch(t, bridge, created, "admin-token")
	if got := cloud.requestBodies(); got != "" {
		t.Fatalf("a batch for a client in local mode was sent to the cloud provider: %s", got)
	}
	if !strings.Contains(local.requestBodies(), "private question") {
		t.Fatalf("the batch item did not reach the local model: %q", local.requestBodies())
	}
}
