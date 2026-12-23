package main

import (
	"fmt"
	"net/http"
	"testing"
)

const rvcOutOfMemory = `{"error":{"message":"out of memory","type":"server_error","code":"oom"}}`

// rvcFallbackCase sends a request for test-model on a bridge with the chain
// test-model > backup-model > last-model. asked lists the models the upstream
// must see, in order.
func rvcFallbackCase(name string, want rvcWant, circuitFailures int, replies []rvcReply, asked ...string) rvcCase {
	var bodies []string
	for _, model := range asked {
		bodies = append(bodies, rvcChatFor(model).bodies...)
	}
	return rvcCase{
		name:            name,
		cfg:             Config{FallbackChain: "test-model > backup-model > last-model"},
		body:            `{"model":"test-model","input":"Hello"}`,
		replies:         replies,
		upstream:        rvcWantUpstream{bodies: bodies},
		want:            want,
		circuitFailures: circuitFailures,
	}
}

// As on /v1/chat/completions, an out-of-memory error, an unloading reply and
// exhausted 529 retries move the request to the next model of the chain, once.
// X-Tiiny-Degraded stays reserved for a fallback caused by an open circuit.
func TestResponsesViaChatUsesTheFallbackChain(t *testing.T) {
	overloaded := rvcReply{status: 529, header: map[string]string{"Retry-After": "1"}, body: "overloaded"}
	outOfMemory := rvcReply{status: http.StatusServiceUnavailable, body: rvcOutOfMemory}
	ok := rvcReply{body: rvcReplyOK}
	backup := rvcWant{
		status: http.StatusOK,
		header: map[string]string{"X-Tiiny-Served-By": "local:backup-model", "X-Tiiny-Degraded": ""},
		json:   fmt.Sprintf(rvcResponseOKFmt, "backup-model"),
	}
	runRVCCases(t, []rvcCase{
		rvcFallbackCase("out of memory", backup, 0, []rvcReply{outOfMemory, ok}, "test-model", "backup-model"),
		rvcFallbackCase("model unloading", backup, 0,
			[]rvcReply{{status: http.StatusConflict, body: `{"error":"model unloading"}`}, ok}, "test-model", "backup-model"),
		rvcFallbackCase("overloaded after all retries", backup, 0,
			[]rvcReply{overloaded, overloaded, overloaded, ok}, "test-model", "test-model", "test-model", "backup-model"),
		rvcFallbackCase("the next model refuses too", rvcErrorWant(http.StatusServiceUnavailable, rvcOutOfMemory), 2,
			[]rvcReply{outOfMemory}, "test-model", "backup-model"),
		rvcFallbackCase("unrelated error", rvcErrorWant(http.StatusInternalServerError,
			`{"error":{"code":"http_500","message":"model crashed","type":"server_error"}}`), 1,
			[]rvcReply{{status: http.StatusInternalServerError, body: `{"detail":"model crashed"}`}}, "test-model"),
	})
}

// The last model of the chain has no successor: its own error is returned.
func TestResponsesViaChatFallbackChainEnds(t *testing.T) {
	runRVCCases(t, []rvcCase{{
		name:            "last model",
		cfg:             Config{FallbackChain: "big-model > test-model"},
		body:            `{"model":"test-model","input":"Hello"}`,
		replies:         []rvcReply{{status: http.StatusServiceUnavailable, body: rvcOutOfMemory}},
		upstream:        rvcChatFor("test-model"),
		want:            rvcErrorWant(http.StatusServiceUnavailable, rvcOutOfMemory),
		circuitFailures: 1,
	}})
}
