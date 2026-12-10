package main

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// countSchemaPatternCompiles replaces the pattern compiler for one test and
// returns a pointer to the number of compilations seen so far.
func countSchemaPatternCompiles(t *testing.T) *int {
	t.Helper()
	count := 0
	original := compileSchemaPattern
	compileSchemaPattern = func(pattern string) (*regexp.Regexp, error) {
		count++
		return original(pattern)
	}
	t.Cleanup(func() { compileSchemaPattern = original })
	return &count
}

func patternArraySchema(t *testing.T) map[string]any {
	return structuredTestSchema(t, `{"type":"object","required":["names"],
		"properties":{"names":{"type":"array","items":{"type":"string","pattern":"^[a-z0-9_-]{3,32}$"}},
		"owner":{"type":"string","pattern":"^[a-z0-9_-]{3,32}$"},
		"tag":{"type":"string","pattern":"^t[0-9]+$"}}}`)
}

func patternArrayValue(count int, last string) map[string]any {
	names := make([]any, 0, count)
	for i := 0; i < count-1; i++ {
		names = append(names, "name_"+strconv.Itoa(i))
	}
	names = append(names, last)
	return map[string]any{"names": names, "owner": "owner_1", "tag": "t7"}
}

func TestStructuredPatternIsCompiledOncePerValidation(t *testing.T) {
	compiles := countSchemaPatternCompiles(t)
	schema := structuredTestSchema(t, `{"type":"object","required":["names"],
		"properties":{"names":{"type":"array","items":{"type":"string","pattern":"^[a-z0-9_-]{3,32}$"}}}}`)
	value := patternArrayValue(500, "last_name")
	delete(value, "owner")
	delete(value, "tag")

	if err := validateStructuredResponse(structuredTestReply(t, value), schema); err != nil {
		t.Fatalf("valid reply rejected: %v", err)
	}
	// One pattern shared by 500 array items: compiled once for the support
	// check and reused for every item (the cache keeps the latest pattern).
	if *compiles != 1 {
		t.Fatalf("pattern compiled %d times for 500 array items, want 1", *compiles)
	}
}

func TestStructuredPatternCacheKeepsResults(t *testing.T) {
	schema := patternArraySchema(t)
	cases := []struct {
		name    string
		value   any
		wantErr string
	}{
		{"all match", patternArrayValue(50, "ok_name"), ""},
		{"last item fails", patternArrayValue(50, "X"), "$.names[49] does not match pattern"},
		{"other property fails", map[string]any{"names": []any{"abc"}, "owner": "abc", "tag": "x1"}, "$.tag does not match pattern"},
	}
	for _, tc := range cases {
		err := validateStructuredResponse(structuredTestReply(t, tc.value), schema)
		if tc.wantErr == "" && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Fatalf("%s: error = %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestStructuredInvalidPatternStillSkipsValidation(t *testing.T) {
	schema := structuredTestSchema(t, `{"type":"object","properties":{"a":{"type":"string","pattern":"(["}}}`)
	if err := validateStructuredResponse(structuredTestReply(t, map[string]any{"a": "x"}), schema); err != nil {
		t.Fatalf("a schema with an invalid pattern must accept the reply unvalidated, got %v", err)
	}
	validator := &schemaValidator{root: schema}
	if err := validator.validate(schema["properties"].(map[string]any)["a"].(map[string]any), "x", "$.a", 0); err != errSchemaNotValidatable {
		t.Fatalf("invalid pattern during validation = %v, want errSchemaNotValidatable", err)
	}
}

func TestStructuredPatternCacheIsBounded(t *testing.T) {
	validator := &schemaValidator{}
	for i := 0; i < maxCachedSchemaPatterns+20; i++ {
		if _, err := validator.pattern("^p" + strconv.Itoa(i) + "$"); err != nil {
			t.Fatal(err)
		}
	}
	if len(validator.patterns) > maxCachedSchemaPatterns {
		t.Fatalf("pattern cache holds %d entries, limit %d", len(validator.patterns), maxCachedSchemaPatterns)
	}
}
