package main

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// largePatternSchema returns an object schema with count string properties,
// each with its own distinct pattern that compiles to a large program (the
// repeat expands to many instructions).
func largePatternSchema(t *testing.T, count int) map[string]any {
	t.Helper()
	properties := make([]string, 0, count)
	for i := 0; i < count; i++ {
		pattern := strings.Repeat(`[a-z0-9]{200}`, 4) + "x" + strconv.Itoa(i)
		properties = append(properties, `"p`+strconv.Itoa(i)+`":{"type":"string","pattern":"`+pattern+`"}`)
	}
	return structuredTestSchema(t, `{"type":"object","properties":{`+strings.Join(properties, ",")+`}}`)
}

// A compiled pattern can be far larger than its source, and the schema comes
// from the client. The validator may keep at most one compiled pattern alive,
// as the code before the cache did, however many distinct patterns the
// schema has.
func TestStructuredPatternCacheKeepsAtMostOneCompiledPattern(t *testing.T) {
	schema := largePatternSchema(t, 32)
	validator := &schemaValidator{root: schema, ctx: context.Background()}
	if !validator.supports(schema, 0) {
		t.Fatal("schema with plain patterns must be supported")
	}
	if len(validator.patterns) > 1 {
		t.Fatalf("after the support check the validator keeps %d compiled patterns, want at most 1", len(validator.patterns))
	}
	value := map[string]any{}
	for i := 0; i < 32; i++ {
		value["p"+strconv.Itoa(i)] = "no match " + strconv.Itoa(i)
	}
	if err := validator.validate(schema, value, "$", 0); err == nil {
		t.Fatal("values that do not match their pattern were accepted")
	}
	if len(validator.patterns) > 1 {
		t.Fatalf("after validation the validator keeps %d compiled patterns, want at most 1", len(validator.patterns))
	}
}
