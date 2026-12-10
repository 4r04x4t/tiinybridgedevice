package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func structuredTestSchema(t *testing.T, raw string) map[string]any {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal([]byte(raw), &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

func structuredTestReply(t *testing.T, content any) []byte {
	t.Helper()
	text, _ := json.Marshal(content)
	raw, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"message": map[string]any{"role": "assistant", "content": string(text)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const nestedRefSchema = `{
	"type": "object",
	"required": ["owner", "tags"],
	"additionalProperties": false,
	"properties": {
		"owner": {"$ref": "#/$defs/person"},
		"backup": {"$ref": "#/definitions/legacy~1person"},
		"tags": {"type": "array", "items": {"$ref": "#/$defs/tag"}}
	},
	"$defs": {
		"person": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}}},
		"tag": {"type": "string", "minLength": 2}
	},
	"definitions": {
		"legacy/person": {"$ref": "#/$defs/person"}
	}
}`

func TestStructuredOutputResolvesLocalRefs(t *testing.T) {
	schema := structuredTestSchema(t, nestedRefSchema)
	valid := map[string]any{
		"owner":  map[string]any{"name": "ada"},
		"backup": map[string]any{"name": "bob"},
		"tags":   []any{"ab", "cd"},
	}
	if err := validateStructuredResponse(structuredTestReply(t, valid), schema); err != nil {
		t.Fatalf("correct answer for a schema with local $ref rejected: %v", err)
	}
	invalid := []map[string]any{
		{"owner": map[string]any{"name": 7}, "tags": []any{}},
		{"owner": map[string]any{"name": "ada"}, "tags": []any{"x"}},
		{"owner": map[string]any{"name": "ada"}, "backup": map[string]any{}, "tags": []any{}},
	}
	for index, value := range invalid {
		if err := validateStructuredResponse(structuredTestReply(t, value), schema); err == nil {
			t.Fatalf("invalid answer %d passed: the referenced schema was not applied", index)
		}
	}
}

func TestStructuredOutputValidatesRecursiveSchema(t *testing.T) {
	schema := structuredTestSchema(t, `{
		"$ref": "#/$defs/node",
		"$defs": {"node": {
			"type": "object",
			"required": ["value"],
			"properties": {
				"value": {"type": "integer"},
				"children": {"type": "array", "items": {"$ref": "#/$defs/node"}}
			}
		}}
	}`)
	tree := map[string]any{"value": 1, "children": []any{map[string]any{"value": 2, "children": []any{}}}}
	if err := validateStructuredResponse(structuredTestReply(t, tree), schema); err != nil {
		t.Fatalf("valid tree rejected: %v", err)
	}
	broken := map[string]any{"value": 1, "children": []any{map[string]any{"value": "two"}}}
	if err := validateStructuredResponse(structuredTestReply(t, broken), schema); err == nil {
		t.Fatal("tree with a wrong nested value passed")
	}
}

// Schemas the validator cannot judge must never cost a second inference or
// a 422: the reply is accepted as it is.
func TestStructuredOutputAcceptsRepliesForSchemasItCannotJudge(t *testing.T) {
	schemas := map[string]string{
		"reference cycle":     `{"$ref": "#/$defs/a", "$defs": {"a": {"$ref": "#/$defs/b"}, "b": {"$ref": "#/$defs/a"}}}`,
		"remote reference":    `{"type": "object", "properties": {"x": {"$ref": "https://schemas.example/x.json"}}}`,
		"missing definition":  `{"type": "object", "properties": {"x": {"$ref": "#/$defs/absent"}}}`,
		"unsupported keyword": `{"type": "object", "additionalProperties": false, "patternProperties": {"^x-": {"type": "string"}}}`,
		"nested unsupported":  `{"type": "object", "properties": {"x": {"not": {"type": "string"}}}}`,
		"non-RE2 pattern":     `{"type": "object", "properties": {"x": {"type": "string", "pattern": "^(?!no)"}}}`,
	}
	reply := structuredTestReply(t, map[string]any{"x": "x-value", "x-extra": "kept"})
	for name, raw := range schemas {
		if err := validateStructuredResponse(reply, structuredTestSchema(t, raw)); err != nil {
			t.Errorf("%s: reply rejected: %v", name, err)
		}
	}
}

func TestStructuredOutputTypeListsConstAndAnnotations(t *testing.T) {
	schema := structuredTestSchema(t, `{
		"title": "Result", "description": "annotations are ignored", "x-vendor": true,
		"type": "object",
		"properties": {
			"note": {"type": ["string", "null"]},
			"kind": {"const": "result"},
			"extra": {"type": "object", "additionalProperties": {"type": "integer"}}
		}
	}`)
	valid := map[string]any{"note": nil, "kind": "result", "extra": map[string]any{"a": 1}}
	if err := validateStructuredResponse(structuredTestReply(t, valid), schema); err != nil {
		t.Fatalf("valid reply rejected: %v", err)
	}
	for _, invalid := range []map[string]any{
		{"note": 5}, {"kind": "other"}, {"extra": map[string]any{"a": "one"}},
	} {
		if err := validateStructuredResponse(structuredTestReply(t, invalid), schema); err == nil {
			t.Fatalf("invalid reply %v passed", invalid)
		}
	}
}

func TestStructuredOutputNeverValidatesToolCalls(t *testing.T) {
	schema := structuredTestSchema(t, `{"type": "object", "required": ["answer"]}`)
	replies := map[string]string{
		"openai tool call":   `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`,
		"anthropic tool use": `{"content":[{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}]}`,
	}
	for name, raw := range replies {
		if err := validateStructuredResponse([]byte(raw), schema); err != nil {
			t.Errorf("%s treated as a schema violation: %v", name, err)
		}
	}
}

func structuredBridgeRequest(t *testing.T, schema string, tools bool) *http.Request {
	t.Helper()
	request := map[string]any{
		"model":    "local",
		"messages": []any{map[string]any{"role": "user", "content": "answer"}},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "result", "schema": structuredTestSchema(t, schema)},
		},
	}
	if tools {
		request["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}}
	}
	body, _ := json.Marshal(request)
	return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
}

func TestStructuredOutputWithRefsNeedsOneInference(t *testing.T) {
	var calls atomic.Int32
	reply := structuredTestReply(t, map[string]any{"owner": map[string]any{"name": "ada"}, "tags": []any{"ab"}})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	defer upstream.Close()
	bridge := newStructuredOutputTestBridge(t, upstream.URL)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, structuredBridgeRequest(t, nestedRefSchema, false))
	if rec.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("status=%d upstream calls=%d body=%s, want 200 after one inference", rec.Code, calls.Load(), rec.Body.String())
	}
}

func TestStructuredOutputPassesToolCallReplyThrough(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`))
	}))
	defer upstream.Close()
	bridge := newStructuredOutputTestBridge(t, upstream.URL)
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, structuredBridgeRequest(t, `{"type":"object","required":["answer"]}`, true))
	if rec.Code != http.StatusOK || calls.Load() != 1 || !strings.Contains(rec.Body.String(), `"call_1"`) {
		t.Fatalf("status=%d upstream calls=%d body=%s, want the tool call passed through", rec.Code, calls.Load(), rec.Body.String())
	}
}
