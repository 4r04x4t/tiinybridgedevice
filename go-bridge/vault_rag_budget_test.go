package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

// ragBudgetBridge is a bridge whose fake device answers /kb/query with the
// given status and answer text.
func ragBudgetBridge(t *testing.T, status int, answer string, cfg Config) (*Bridge, *rvcUpstream) {
	t.Helper()
	up := newRVCUpstream(t, rvcReply{body: rvcReplyHi})
	up.side = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "/kb/query") {
			return false
		}
		w.WriteHeader(status)
		raw, _ := json.Marshal(map[string]string{"answer": answer})
		_, _ = w.Write(raw)
		return true
	}
	cfg.TiinyAPIKey = rvcDeviceToken
	return newRVCBridge(t, up, cfg), up
}

// sentMessages decodes the messages of the one chat request the upstream got.
func sentMessages(t *testing.T, up *rvcUpstream) ([]any, map[string]any) {
	t.Helper()
	seen := up.requests()
	if len(seen) != 1 {
		t.Fatalf("upstream got %d chat requests, want 1", len(seen))
	}
	var body map[string]any
	if err := json.Unmarshal(seen[0].body, &body); err != nil {
		t.Fatalf("upstream body: %v", err)
	}
	msgs, _ := body["messages"].([]any)
	return msgs, body
}

func messageText(t *testing.T, m any) (string, string) {
	t.Helper()
	mm, _ := m.(map[string]any)
	role, _ := mm["role"].(string)
	content, _ := mm["content"].(string)
	return role, content
}

const ragNewestTurn = "what is in the vault"

func ragThreeTurnInput() string {
	old := strings.Repeat("old question ", 120)
	return `[{"role":"user","content":"` + old + `"},
		{"role":"assistant","content":"old answer"},
		{"role":"user","content":"` + ragNewestTurn + `"}]`
}

// assertRAGWithinBudget checks that the messages fit the budget as the
// context guardrail counts them, that the newest turn is whole and last, and
// that the Vault context is there, cut on a rune boundary with the marker.
func assertRAGWithinBudget(t *testing.T, msgs []any, budget int) {
	t.Helper()
	if got := estimateMessagesChars(msgs); got > budget {
		t.Errorf("messages are %d chars, budget is %d", got, budget)
	}
	if role, content := messageText(t, msgs[len(msgs)-1]); role != "user" || content != ragNewestTurn {
		t.Errorf("newest turn = %s %q, want it kept whole", role, content)
	}
	role, content := messageText(t, msgs[0])
	if role != "system" || !strings.HasPrefix(content, "Vault KB Context:\n") {
		t.Fatalf("first message = %s %.60q, want the Vault context", role, content)
	}
	if !utf8.ValidString(content) || !strings.HasSuffix(content, "[truncated]") {
		t.Errorf("Vault context is not cut on a rune boundary with the marker: ...%q", content[max(len(content)-40, 0):])
	}
}

// With --max-context-chars set, a large Vault answer is cut to the room left
// after the newest turn, and the guardrail trim counts it (/v1/responses).
func TestVaultRAGFitsContextBudgetOnResponses(t *testing.T) {
	bridge, up := ragBudgetBridge(t, http.StatusOK, strings.Repeat("a", 50000), Config{MaxContextChars: 2000})
	body := `{"model":"test-model","input":` + ragThreeTurnInput() + `}`
	rec := rvcServe(bridge, rvcRequest(body, map[string]string{"X-Tiiny-RAG": "vault"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, _ := sentMessages(t, up)
	assertRAGWithinBudget(t, msgs, 2000)
}

// The same budget holds on /v1/chat/completions with "rag": true.
func TestVaultRAGFitsContextBudgetOnChat(t *testing.T) {
	bridge, up := ragBudgetBridge(t, http.StatusOK, strings.Repeat("a", 50000), Config{MaxContextChars: 2000})
	body := `{"model":"test-model","rag":true,"messages":` + ragThreeTurnInput() + `}`
	req := lanTestRequest(http.MethodPost, rvcChatPath, strings.NewReader(body))
	rec := rvcServe(bridge, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, sent := sentMessages(t, up)
	assertRAGWithinBudget(t, msgs, 2000)
	if _, ok := sent["rag"]; ok {
		t.Error("the rag key was forwarded upstream")
	}
}

// A single user message plus the Vault context is two messages, which the
// trim never shortens: the cut alone must keep it within the budget.
func TestVaultRAGFitsContextBudgetWithOneMessage(t *testing.T) {
	bridge, up := ragBudgetBridge(t, http.StatusOK, strings.Repeat("a", 50000), Config{MaxContextChars: 2000})
	body := `{"model":"test-model","input":"` + ragNewestTurn + `"}`
	rec := rvcServe(bridge, rvcRequest(body, map[string]string{"X-Tiiny-RAG": "vault"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, _ := sentMessages(t, up)
	if len(msgs) != 2 {
		t.Fatalf("sent %d messages, want the Vault context and the question", len(msgs))
	}
	assertRAGWithinBudget(t, msgs, 2000)
}

// When the newest turn already fills the budget, no Vault context is added
// and the request is still forwarded.
func TestVaultRAGSkippedWhenNoRoomIsLeft(t *testing.T) {
	bridge, up := ragBudgetBridge(t, http.StatusOK, "the vault answer", Config{MaxContextChars: 60})
	body := `{"model":"test-model","input":"` + ragNewestTurn + ` and some more words"}`
	rec := rvcServe(bridge, rvcRequest(body, map[string]string{"X-Tiiny-RAG": "vault"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, _ := sentMessages(t, up)
	for _, m := range msgs {
		if _, content := messageText(t, m); strings.Contains(content, "Vault KB Context") {
			t.Fatalf("Vault context added with no room left: %v", msgs)
		}
	}
}

// Without a context budget, the Vault context is capped at 16 KiB, cut on a
// rune boundary.
func TestVaultRAGHardCapWithoutBudget(t *testing.T) {
	answer := strings.Repeat("árvíztűrő tükörfúrógép ", 2000)
	bridge, up := ragBudgetBridge(t, http.StatusOK, answer, Config{})
	body := `{"model":"test-model","input":"` + ragNewestTurn + `"}`
	rec := rvcServe(bridge, rvcRequest(body, map[string]string{"X-Tiiny-RAG": "vault"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, _ := sentMessages(t, up)
	_, content := messageText(t, msgs[0])
	text := strings.TrimPrefix(content, "Vault KB Context:\n")
	if len(text) > 16*1024 || len(text) < 15*1024 {
		t.Errorf("Vault context is %d bytes, want just under 16 KiB", len(text))
	}
	if !utf8.ValidString(text) || !strings.HasSuffix(text, "[truncated]") {
		t.Errorf("Vault context is not cut on a rune boundary with the marker: ...%q", text[max(len(text)-40, 0):])
	}
}

// A failed Vault lookup adds no context; the request is still forwarded and
// the rag key is removed.
func TestVaultRAGErrorAddsNoContext(t *testing.T) {
	bridge, up := ragBudgetBridge(t, http.StatusInternalServerError, "vault is down", Config{MaxContextChars: 2000})
	body := `{"model":"test-model","rag":true,"messages":[{"role":"user","content":"` + ragNewestTurn + `"}]}`
	rec := rvcServe(bridge, lanTestRequest(http.MethodPost, rvcChatPath, strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs, sent := sentMessages(t, up)
	if len(msgs) != 1 {
		t.Errorf("sent %d messages, want only the question", len(msgs))
	}
	if _, ok := sent["rag"]; ok {
		t.Error("the rag key was forwarded upstream")
	}
	raw, _ := json.Marshal(msgs)
	if strings.Contains(string(raw), "vault is down") {
		t.Error("the Vault error text was sent as context")
	}
}

// The budget is measured as JSON, where "<" or a newline takes more than one
// byte: the cut still fits, on a rune boundary, and a room too small for any
// text gives no context at all.
func TestFitVaultRAGTextCountsJSONEscapes(t *testing.T) {
	size := func(s string) int { return messageChars(vaultRAGMessage(s)) }
	text := strings.Repeat("<ő>\n", 5000)
	for _, limit := range []int{100, 333, 1000, 4096} {
		got := fitVaultRAGText(text, limit, size)
		if got == "" || size(got) > limit || !utf8.ValidString(got) || !strings.HasSuffix(got, "[truncated]") {
			t.Errorf("limit %d: size %d, valid %v: ...%q", limit, size(got), utf8.ValidString(got), got[max(len(got)-20, 0):])
		}
	}
	if got := fitVaultRAGText(text, 40, size); got != "" {
		t.Errorf("limit 40: got %q, want no context", got)
	}
	if got := fitVaultRAGText("short", 1000, size); got != "short" {
		t.Errorf("a text that fits was changed to %q", got)
	}
}
