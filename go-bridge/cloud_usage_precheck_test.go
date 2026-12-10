package main

import "testing"

// A cloud SSE line without "usage" is not parsed at all.
func TestCloudUsageRecorderSkipsLinesWithoutUsage(t *testing.T) {
	recorder := &cloudUsageLineRecorder{}
	line := []byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello there, a short cloud token"}}` + "\n")
	_, _ = recorder.Write(line)
	allocs := testing.AllocsPerRun(200, func() { _, _ = recorder.Write(line) })
	if allocs != 0 {
		t.Fatalf("recorder.Write allocates %.0f times per line without usage, want 0", allocs)
	}
	_, _ = recorder.Write([]byte(`data: {"type":"message_delta","usage":{"output_tokens":9}}` + "\n"))
	if !recorder.found || recorder.outputTokens != 9 {
		t.Fatalf("usage line after skipped lines: found=%v out=%d", recorder.found, recorder.outputTokens)
	}
}

// A usage line split across Write calls is still found.
func TestCloudUsageRecorderJoinsSplitUsageLine(t *testing.T) {
	recorder := &cloudUsageLineRecorder{}
	parts := []string{`data: {"type":"message_start","message":{"us`, `age":{"input_tokens":12,"output_tok`, `ens":1}}}`, "\n"}
	for _, part := range parts {
		_, _ = recorder.Write([]byte(part))
	}
	if !recorder.found || recorder.inputTokens != 12 || recorder.outputTokens != 1 {
		t.Fatalf("split usage: found=%v in=%d out=%d", recorder.found, recorder.inputTokens, recorder.outputTokens)
	}
}
