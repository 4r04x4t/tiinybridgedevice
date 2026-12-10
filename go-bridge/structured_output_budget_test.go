package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// explodingRefSchema is a small schema that is very expensive to validate
// naively: every level offers the next one twice, so the leaf is reached
// 2^levels times for a single value.
func explodingRefSchema(levels int) map[string]any {
	definitions := map[string]any{"n" + strconv.Itoa(levels): map[string]any{"type": "string"}}
	for level := 0; level < levels; level++ {
		next := map[string]any{"$ref": "#/$defs/n" + strconv.Itoa(level+1)}
		key := "anyOf"
		if level%2 == 1 {
			key = "oneOf"
		}
		definitions["n"+strconv.Itoa(level)] = map[string]any{key: []any{next, next}}
	}
	return map[string]any{"$ref": "#/$defs/n0", "$defs": definitions}
}

// withinOneSecond fails the test when run takes longer than a second.
func withinOneSecond(t *testing.T, what string, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("%s did not finish within a second", what)
	}
}

func TestStructuredValidationOfExplodingSchemaIsBounded(t *testing.T) {
	schema := explodingRefSchema(30)
	if encoded, _ := json.Marshal(schema); len(encoded) > 2048 {
		t.Fatalf("the test schema is %d bytes; it is meant to be a small one", len(encoded))
	}
	reply := structuredTestReply(t, 1)

	var err error
	withinOneSecond(t, "validation", func() { err = validateStructuredResponse(reply, schema) })

	if err != nil {
		t.Fatalf("a schema that cannot be judged within the budget must accept the reply, got: %v", err)
	}
}

func TestStructuredValidationStopsWhenTheRequestIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	schema := explodingRefSchema(30)
	validator := &schemaValidator{root: schema, ctx: ctx}

	var err error
	withinOneSecond(t, "validation", func() { err = validator.validate(schema, json.Number("1"), "$", 0) })

	if err != errSchemaNotValidatable {
		t.Fatalf("cancelled validation = %v, want errSchemaNotValidatable", err)
	}
	if validator.steps >= maxSchemaValidationSteps {
		t.Fatalf("a cancelled request still used the whole budget (%d steps)", validator.steps)
	}
}

func TestStructuredValidationBudgetCoversALargeReply(t *testing.T) {
	schema := structuredTestSchema(t, `{"type":"array","items":{"type":"object","required":["id"],
		"properties":{"id":{"type":"integer"},"name":{"type":"string"}}}}`)
	items := make([]any, 0, 3000)
	for index := 0; index < 3000; index++ {
		items = append(items, map[string]any{"id": index, "name": "item"})
	}
	if err := validateStructuredResponse(structuredTestReply(t, items), schema); err != nil {
		t.Fatalf("large correct reply rejected: %v", err)
	}
	items[len(items)-1] = map[string]any{"id": "last", "name": "item"}
	if err := validateStructuredResponse(structuredTestReply(t, items), schema); err == nil {
		t.Fatal("a mismatch in the last of 3000 items was not found: the budget is too small for ordinary replies")
	}
}

func TestExplodingSchemaDoesNotHoldTheInferenceSlot(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"1"}}]}`))
	}))
	defer upstream.Close()
	bridge := newStructuredOutputTestBridge(t, upstream.URL)
	body, _ := json.Marshal(map[string]any{
		"model":    "local",
		"messages": []any{map[string]any{"role": "user", "content": "answer"}},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"schema": explodingRefSchema(30)},
		},
	})
	rec := httptest.NewRecorder()

	withinOneSecond(t, "the request", func() {
		bridge.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))
	})

	if rec.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("status=%d upstream calls=%d body=%s; want the first reply passed on unvalidated", rec.Code, calls.Load(), rec.Body.String())
	}
}
