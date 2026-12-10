package main

import (
	"encoding/json"
	"testing"
)

// The output-token cap must hold for values beyond 2^31. On a 32-bit int
// (the MIPS router build, or GOARCH=386) a conversion to int keeps only the
// low 32 bits, so 2^32+100 used to be seen as 100 and forwarded unchanged.
func TestTokenCapHoldsForValuesBeyondInt32(t *testing.T) {
	const capTokens = 4096
	values := []string{"4294967396", "4294971392", "4294967297", "2147483648", "1e12", "-4294967196", "9007199254740993"}
	for _, raw := range values {
		for _, body := range []string{
			`{"messages":[],"max_tokens":` + raw + `}`,
			`{"input":"x","max_output_tokens":` + raw + `}`,
			`{"messages":[],"max_tokens":1,"options":{"num_predict":` + raw + `}}`,
		} {
			var req map[string]any
			if err := json.Unmarshal([]byte(body), &req); err != nil {
				t.Fatalf("decode %s: %v", body, err)
			}
			applyTokenGuardrails(req, capTokens, 0)
			out, _ := json.Marshal(req)
			var got map[string]any
			_ = json.Unmarshal(out, &got)
			for _, key := range []string{"max_tokens", "max_output_tokens"} {
				if v, ok := got[key]; ok && v != float64(1) && v != float64(capTokens) {
					t.Errorf("%s: %s = %v, want %d", body, key, v, capTokens)
				}
			}
			if opts, ok := got["options"].(map[string]any); ok && opts["num_predict"] != float64(capTokens) {
				t.Errorf("%s: num_predict = %v, want %d", body, opts["num_predict"], capTokens)
			}
		}
	}
}

func TestTokenCapKeepsValuesWithinCap(t *testing.T) {
	req := map[string]any{"messages": []any{}, "max_tokens": float64(100), "options": map[string]any{"num_predict": float64(4096)}}
	applyTokenGuardrails(req, 4096, 0)
	if req["max_tokens"] != float64(100) {
		t.Fatalf("max_tokens = %v, want 100 unchanged", req["max_tokens"])
	}
	if opts := req["options"].(map[string]any); opts["num_predict"] != float64(4096) {
		t.Fatalf("num_predict = %v, want 4096 unchanged", opts["num_predict"])
	}
}
