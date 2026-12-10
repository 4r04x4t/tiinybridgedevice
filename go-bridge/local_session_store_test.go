package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// newClockedLocalSessionStore returns a store whose clock the test moves.
func newClockedLocalSessionStore() (*LocalSessionStore, *time.Time) {
	store := newLocalSessionStore()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store.now = func() time.Time { return now }
	return store, &now
}

// localSessionOfSize builds a coherent session of about size bytes: the head
// plus assistant/tool groups of about 16 KiB each.
func localSessionOfSize(size int) []map[string]any {
	messages := []map[string]any{
		{"role": "system", "content": localSessionSystemPrompt()},
		{"role": "user", "content": "the task"},
	}
	for i := 0; i*16*1024 < size; i++ {
		id := fmt.Sprintf("call_%d", i)
		messages = append(messages,
			map[string]any{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"id": id}}},
			map[string]any{"role": "tool", "tool_call_id": id, "content": strings.Repeat("y", 16*1024-200)},
		)
	}
	return messages
}

func (s *LocalSessionStore) totalBytesForTest() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, session := range s.sessions {
		raw, _ := json.Marshal(session.Messages)
		total += len(raw)
	}
	return total, len(s.sessions)
}

func TestLocalSessionStoreByteBudgetEvictsOldest(t *testing.T) {
	store, now := newClockedLocalSessionStore()
	for i := 0; i < 12; i++ {
		*now = now.Add(time.Minute)
		store.update(fmt.Sprintf("s%d", i), "m", "", localSessionOfSize(120*1024))
	}
	total, count := store.totalBytesForTest()
	if total > maxLocalSessionStoreBytes {
		t.Fatalf("store holds %d bytes in %d sessions, budget %d", total, count, maxLocalSessionStoreBytes)
	}
	if _, ok := store.get("s11"); !ok {
		t.Fatal("the most recently updated session was evicted")
	}
	if _, ok := store.get("s0"); ok {
		t.Fatal("the oldest session survived a full store")
	}
}

func TestLocalSessionStoreKeepsCurrentOverBudget(t *testing.T) {
	store, now := newClockedLocalSessionStore()
	store.update("small", "m", "", localSessionOfSize(16*1024))
	*now = now.Add(time.Minute)
	huge := []map[string]any{
		{"role": "system", "content": strings.Repeat("s", maxLocalSessionStoreBytes)},
		{"role": "user", "content": "the task"},
	}
	store.update("huge", "m", "", huge)
	if _, ok := store.get("huge"); !ok {
		t.Fatal("the session being updated was evicted although its head is over the budget")
	}
	if _, ok := store.get("small"); ok {
		t.Fatal("an older session was kept although the store is over its budget")
	}
}

// After an empty "done" answer nothing is appended, so the stored list would
// end with an oversized tool group. The stored copy drops that group whole.
func TestLocalSessionStoreDropsOversizedNewestGroupAfterEmptyAnswer(t *testing.T) {
	store, _ := newClockedLocalSessionStore()
	messages := []map[string]any{
		{"role": "system", "content": localSessionSystemPrompt()},
		{"role": "user", "content": "the task"},
		{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"id": "c1"}}},
	}
	for i := 0; i < 8; i++ {
		messages = append(messages, map[string]any{"role": "tool", "tool_call_id": "c1", "content": strings.Repeat("z", 25*1024)})
	}
	stored := store.update("s", "m", "", messages)
	raw, _ := json.Marshal(stored.Messages)
	if len(raw) > maxLocalSessionBytes {
		t.Fatalf("stored session is %d bytes, per-session cap %d", len(raw), maxLocalSessionBytes)
	}
	for i, message := range stored.Messages {
		if message["role"] == "tool" && (i == 0 || (stored.Messages[i-1]["role"] != "assistant" && stored.Messages[i-1]["role"] != "tool")) {
			t.Fatalf("message %d is a tool result without its tool call", i)
		}
	}
	if len(stored.Messages) != 2 || stored.Messages[1]["content"] != "the task" {
		t.Fatalf("stored head = %d messages, want the system prompt and the task", len(stored.Messages))
	}
}

func TestLocalSessionStoreKeepsTheTwoHourExpiry(t *testing.T) {
	store, now := newClockedLocalSessionStore()
	store.update("s", "m", "", localSessionOfSize(1024))
	*now = now.Add(localSessionTTL - time.Minute)
	if _, ok := store.get("s"); !ok {
		t.Fatal("a session expired before its TTL")
	}
	*now = now.Add(localSessionTTL + time.Minute)
	if _, ok := store.get("s"); ok {
		t.Fatal("a session outlived its TTL")
	}
	if localSessionTTL != 2*time.Hour {
		t.Fatalf("localSessionTTL = %s, want 2h", localSessionTTL)
	}
}

// The live heap a full store keeps stays near its byte budget (about 0.6 MiB
// on 32-bit), far from the 2.8 MiB the old 20 x 128 KiB store could hold.
func TestLocalSessionStoreHeapStaysBounded(t *testing.T) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	store, now := newClockedLocalSessionStore()
	for i := 0; i < 24; i++ {
		*now = now.Add(time.Minute)
		store.update(fmt.Sprintf("s%d", i), "m", "", localSessionOfSize(126*1024))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	grown := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	runtime.KeepAlive(store)
	if grown > 1024*1024 {
		t.Fatalf("a full local session store keeps %d bytes of live heap, want at most 1 MiB", grown)
	}
}

func TestLocalSessionToolResultsWithoutSessionIs409(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token"})
	body := `{"tool_results":[{"id":"c1","name":"read_file","content":"data"}]}`
	rec := authTestRequest(bridge, http.MethodPost, "/router/local-session/gone-session", body, "admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("tool results for a missing session answered %d %.200s", rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "local_session_expired")
	if model.requestBodies() != "" {
		t.Fatal("tool results without their session reached the model")
	}
}

func TestLocalSessionOversizedBodyIs413(t *testing.T) {
	bridge, model := newScriptedAgentBridge(t, Config{BridgeToken: "admin-token", MaxBodyBytes: 1024})
	body := `{"model":"m","prompt":"` + strings.Repeat("x", 4096) + `"}`
	// A chunked body has no declared length, so the cap is only hit while the
	// handler decodes it.
	req := httptest.NewRequest(http.MethodPost, "/router/local-session/big-body", strings.NewReader(body))
	req.RemoteAddr = lanTestRemoteAddr
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer admin-token")
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("an oversized body answered %d %.200s", rec.Code, rec.Body.String())
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "request_too_large")
	if model.requestBodies() != "" {
		t.Fatal("the oversized body reached the model")
	}
}
