package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

type anthropicTestEvent struct {
	Name string
	Data map[string]any
}

func (e anthropicTestEvent) index() int {
	value, _ := e.Data["index"].(float64)
	return int(value)
}

func runAnthropicStream(t *testing.T, upstream io.Reader) []anthropicTestEvent {
	t.Helper()
	bridge := newRouteTestBridge(t, Config{})
	rec := httptest.NewRecorder()
	bridge.streamOpenAIToAnthropicSSE(rec, upstream, "", "local", 10)
	return parseAnthropicEvents(t, rec.Body.String())
}

func parseAnthropicEvents(t *testing.T, body string) []anthropicTestEvent {
	t.Helper()
	var events []anthropicTestEvent
	for _, frame := range strings.Split(body, "\n\n") {
		name, data, ok := strings.Cut(strings.TrimSpace(frame), "\ndata: ")
		if !ok {
			continue
		}
		event := anthropicTestEvent{Name: strings.TrimPrefix(name, "event: ")}
		if err := json.Unmarshal([]byte(data), &event.Data); err != nil {
			t.Fatalf("event %q has invalid data %q", name, data)
		}
		events = append(events, event)
	}
	return events
}

func eventsNamed(events []anthropicTestEvent, name string) []anthropicTestEvent {
	var out []anthropicTestEvent
	for _, event := range events {
		if event.Name == name {
			out = append(out, event)
		}
	}
	return out
}

func toolChunk(index int, id, name, arguments string) string {
	call := map[string]any{"index": index, "function": map[string]any{"arguments": arguments}}
	if id != "" {
		call["id"] = id
		call["function"].(map[string]any)["name"] = name
	}
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}}}})
	return "data: " + string(raw) + "\n\n"
}

const textChunkHello = `data: {"choices":[{"delta":{"content":"hello"}}]}` + "\n\n"

func TestAnthropicStreamTextAfterToolUsesItsOwnBlockIndex(t *testing.T) {
	stream := toolChunk(0, "call_a", "search", `{"q":`) + toolChunk(0, "", "", `"x"}`) + textChunkHello +
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	events := runAnthropicStream(t, strings.NewReader(stream))

	textIndex := -1
	for _, event := range eventsNamed(events, "content_block_start") {
		if block, _ := event.Data["content_block"].(map[string]any); block["type"] == "text" {
			textIndex = event.index()
		}
	}
	if textIndex != 1 {
		t.Fatalf("text block opened at index %d, want 1 (after the tool block)", textIndex)
	}
	for _, event := range eventsNamed(events, "content_block_delta") {
		delta, _ := event.Data["delta"].(map[string]any)
		if delta["type"] == "text_delta" && event.index() != textIndex {
			t.Fatalf("text delta sent to block %d, but the text block is %d", event.index(), textIndex)
		}
	}
	stopped := map[int]int{}
	for _, event := range eventsNamed(events, "content_block_stop") {
		stopped[event.index()]++
	}
	if stopped[0] != 1 || stopped[1] != 1 || len(stopped) != 2 {
		t.Fatalf("content_block_stop per index = %v, want exactly one for blocks 0 and 1", stopped)
	}
	if len(eventsNamed(events, "message_stop")) != 1 || len(eventsNamed(events, "error")) != 0 {
		t.Fatalf("a complete stream must end with message_stop and no error: %v", events)
	}
}

func TestAnthropicStreamStopsToolBlocksInIndexOrder(t *testing.T) {
	var stream strings.Builder
	const tools = 9
	for index := 0; index < tools; index++ {
		stream.WriteString(toolChunk(index, fmt.Sprintf("call_%d", index), "search", `{}`))
	}
	stream.WriteString(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n")
	stops := eventsNamed(runAnthropicStream(t, strings.NewReader(stream.String())), "content_block_stop")
	if len(stops) != tools {
		t.Fatalf("%d content_block_stop events, want %d", len(stops), tools)
	}
	for position, event := range stops {
		if event.index() != position {
			t.Fatalf("stop %d is for block %d: tool blocks are not stopped in index order", position, event.index())
		}
	}
}

type failingReader struct {
	data io.Reader
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if n, err := r.data.Read(p); err != io.EOF {
		return n, err
	}
	return 0, r.err
}

// A stream that fails or is cut off must not look like a finished answer.
func TestAnthropicStreamReportsUpstreamFailure(t *testing.T) {
	streams := map[string]io.Reader{
		"error chunk": strings.NewReader(textChunkHello + `data: {"error":{"message":"model crashed","type":"server_error"}}` + "\n\n"),
		"cut off":     strings.NewReader(textChunkHello),
		"read error":  &failingReader{data: strings.NewReader(textChunkHello), err: errors.New("connection reset by peer")},
	}
	for name, upstream := range streams {
		events := runAnthropicStream(t, upstream)
		failures := eventsNamed(events, "error")
		if len(failures) != 1 || failures[0].Data["type"] != "error" {
			t.Errorf("%s: error events = %v, want exactly one Anthropic error event", name, failures)
			continue
		}
		detail, _ := failures[0].Data["error"].(map[string]any)
		if message, _ := detail["message"].(string); detail["type"] == "" || message == "" {
			t.Errorf("%s: error payload = %v", name, failures[0].Data)
		}
		if len(eventsNamed(events, "message_stop")) != 0 || len(eventsNamed(events, "message_delta")) != 0 {
			t.Errorf("%s: a failed stream still ended with a clean message_stop", name)
		}
		if events[len(events)-1].Name != "error" {
			t.Errorf("%s: last event is %q, want error", name, events[len(events)-1].Name)
		}
	}
}

func TestAnthropicStreamCompletesOnFinishReasonWithoutDone(t *testing.T) {
	stream := textChunkHello + `data: {"choices":[{"delta":{},"finish_reason":"length"}]}` + "\n\n"
	events := runAnthropicStream(t, strings.NewReader(stream))
	deltas := eventsNamed(events, "message_delta")
	if len(deltas) != 1 || len(eventsNamed(events, "message_stop")) != 1 || len(eventsNamed(events, "error")) != 0 {
		t.Fatalf("events = %v, want a normal end", events)
	}
	if delta, _ := deltas[0].Data["delta"].(map[string]any); delta["stop_reason"] != "max_tokens" {
		t.Fatalf("stop_reason = %v, want max_tokens", delta["stop_reason"])
	}
}
