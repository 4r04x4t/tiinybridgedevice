package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// contextPicture is the base64 form of a 150 kB picture: longer than every
// context budget used here.
var contextPicture = strings.Repeat("QUJD", 50000)

// newPictureBudgetBridge returns a bridge with the given context budget and a
// function that reads the last chat body its model server was sent.
func newPictureBudgetBridge(t *testing.T, maxContextChars int) (*Bridge, func() string) {
	t.Helper()
	bodies := &requestLog{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "chat") {
			bodies.Add(string(raw))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"a cat"}}],"message":{"role":"assistant","content":"a cat"},"done":true}`))
	}))
	t.Cleanup(upstream.Close)
	bridge := newRouteTestBridge(t, Config{OpenAIUpstream: upstream.URL + "/v1", OllamaUp: upstream.URL,
		OfflineMode: true, MaxContextChars: maxContextChars})
	return bridge, func() string {
		sent := bodies.Take()
		if len(sent) != 1 {
			t.Fatalf("the model server got %d chat requests, want 1", len(sent))
		}
		return sent[0]
	}
}

// The base64 form of a picture is not text the model reads, and /compact
// cannot shorten it: an ordinary screenshot must not be refused for its size.
func TestAnthropicContextGuardAcceptsAnOrdinaryPicture(t *testing.T) {
	body := `{"model":"qwen-vl","max_tokens":64,"messages":[{"role":"user","content":[
		{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + contextPicture + `"}},
		{"type":"text","text":"What is this?"}]}]}`
	for name, budget := range map[string]int{"no budget set": 0, "budget of the router script": 48000} {
		t.Run(name, func(t *testing.T) {
			bridge, sent := newPictureBudgetBridge(t, budget)
			rec := serveBridge(bridge, http.MethodPost, "/anthropic/v1/messages", body)
			if rec.Code != http.StatusOK {
				t.Fatalf("a 150 kB picture = %d %.300s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(sent(), contextPicture) {
				t.Fatal("the picture did not reach the model")
			}
			var reply struct {
				Usage struct {
					InputTokens int `json:"input_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Usage.InputTokens > 2000 {
				t.Fatalf("input_tokens = %d (%v): the base64 text was counted as prompt", reply.Usage.InputTokens, err)
			}
		})
	}
}

// A picture anywhere in a short conversation must not push the other turns out
// of the context budget, on any protocol that trims.
func TestPictureDoesNotPushHistoryOutOfTheContextBudget(t *testing.T) {
	const turns = 9
	routes := []struct{ name, path, picture string }{
		{"openai", "/v1/chat/completions", `{"content":[{"type":"text","text":"turn %d"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + contextPicture + `"}}]`},
		{"anthropic", "/anthropic/v1/messages", `{"content":[{"type":"text","text":"turn %d"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + contextPicture + `"}}]`},
		{"ollama", "/ollama/api/chat", `{"content":"turn %d","images":["` + contextPicture + `"]`},
	}
	for _, route := range routes {
		for _, pictureAt := range []int{0, turns - 1} {
			t.Run(fmt.Sprintf("%s, picture in turn %d", route.name, pictureAt), func(t *testing.T) {
				messages := make([]string, turns)
				for i := range messages {
					role, format := "user", `{"content":"turn %d"`
					if i%2 == 1 {
						role = "assistant"
					}
					if i == pictureAt {
						format = route.picture
					}
					messages[i] = fmt.Sprintf(format, i) + `,"role":"` + role + `"}`
				}
				bridge, sent := newPictureBudgetBridge(t, 48000)
				rec := serveBridge(bridge, http.MethodPost, route.path,
					`{"model":"qwen-vl","max_tokens":64,"stream":false,"messages":[`+strings.Join(messages, ",")+`]}`)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %.300s", rec.Code, rec.Body.String())
				}
				body := sent()
				if !strings.Contains(body, contextPicture) {
					t.Error("the picture was dropped")
				}
				for i := 0; i < turns; i++ {
					if !strings.Contains(body, fmt.Sprintf("turn %d", i)) {
						t.Errorf("turn %d was dropped", i)
					}
				}
			})
		}
	}
}
