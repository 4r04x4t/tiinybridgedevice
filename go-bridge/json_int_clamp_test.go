package main

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"testing"
)

// JSON numbers become int the same way on 32-bit and 64-bit builds: values
// that fit in int32 are unchanged (fractions truncated toward zero), larger
// ones clamp to ±math.MaxInt32 instead of wrapping to their low 32 bits.
func TestIntFromAnyClamped(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{float64(100), 100},
		{float64(1.9), 1},
		{float64(-1.9), -1},
		{float64(0), 0},
		{float64(math.MaxInt32), math.MaxInt32},
		{float64(-math.MaxInt32), -math.MaxInt32},
		{float64(2147483648), math.MaxInt32},
		{float64(4294967296), math.MaxInt32},
		{float64(4294967396), math.MaxInt32},
		{float64(1e12), math.MaxInt32},
		{float64(-4294967196), -math.MaxInt32},
		{float64(1e19), math.MaxInt32},
		{float64(-1e19), -math.MaxInt32},
		{math.Inf(1), math.MaxInt32},
		{math.Inf(-1), -math.MaxInt32},
		{math.NaN(), 0},
		{int64(1) << 40, math.MaxInt32},
		{int64(-1) << 40, -math.MaxInt32},
		{int64(7), 7},
		{int(5), 5},
		{"12", 0},
		{nil, 0},
	}
	for _, tc := range cases {
		if got := intFromAnyClamped(tc.in); got != tc.want {
			t.Errorf("intFromAnyClamped(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// float64 values outside the int64 range have no defined conversion; they
// must saturate instead of turning into an arbitrary (often negative) value.
func TestInt64FromAnySaturates(t *testing.T) {
	cases := []struct {
		in   float64
		want int64
	}{
		{1e19, math.MaxInt64},
		{-1e19, math.MinInt64},
		{math.Inf(1), math.MaxInt64},
		{math.Inf(-1), math.MinInt64},
		{math.NaN(), 0},
		{9007199254740993, 9007199254740992},
		{-12.7, -12},
	}
	for _, tc := range cases {
		if got := int64FromAny(tc.in); got != tc.want {
			t.Errorf("int64FromAny(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestAnthropicMaxTokensBeyondInt32Clamps(t *testing.T) {
	cases := map[string]any{"4294967396": math.MaxInt32, "2147483648": math.MaxInt32, "1e12": math.MaxInt32, "4096": 4096}
	for raw, want := range cases {
		var req map[string]any
		if err := json.Unmarshal([]byte(`{"messages":[{"role":"user","content":"hi"}],"max_tokens":`+raw+`}`), &req); err != nil {
			t.Fatal(err)
		}
		oai := anthropicToOpenAIRequest(req, "m")
		if oai["max_tokens"] != want {
			t.Errorf("max_tokens %s: forwarded %v (%T), want %v", raw, oai["max_tokens"], oai["max_tokens"], want)
		}
	}
}

func TestAgentChatMaxTokensBeyondInt32Clamps(t *testing.T) {
	req, err := parseAgentChatRequest([]byte(`{"messages":[{"role":"user","content":"hi"}],"max_tokens":4294967396}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.input.MaxTokens != math.MaxInt32 {
		t.Fatalf("MaxTokens = %d, want %d", req.input.MaxTokens, math.MaxInt32)
	}
}

// A tool-call index of 2^32 must not wrap to 0 and merge into tool call 0.
func TestResponsesStreamToolCallIndexBeyondInt32StaysSeparate(t *testing.T) {
	s := newResponsesStream(httptest.NewRecorder(), "m")
	var first, second chatStreamToolCall
	_ = json.Unmarshal([]byte(`{"index":0,"id":"call_a","function":{"name":"a","arguments":"A"}}`), &first)
	_ = json.Unmarshal([]byte(`{"index":4294967296,"id":"call_b","function":{"name":"b","arguments":"B"}}`), &second)
	s.handleToolCallDelta(first)
	s.handleToolCallDelta(second)
	if len(s.toolCalls) != 2 || len(s.items) != 2 {
		t.Fatalf("tool calls = %d, items = %d, want 2 and 2", len(s.toolCalls), len(s.items))
	}
	if got := s.toolCalls[0].args.String(); got != "A" {
		t.Fatalf("tool call 0 arguments = %q, want %q", got, "A")
	}
}
