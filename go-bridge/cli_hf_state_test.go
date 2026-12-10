//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// hf-ps, hf-load, hf-unload and hf-mem call the Ollama state routes.
func TestCLIHFStateCommands(t *testing.T) {
	cases := []struct {
		args               []string
		method, path, body string
	}{
		{[]string{"hf-ps"}, http.MethodGet, "/router/hf/ollama/ps", ""},
		{[]string{"hf-mem"}, http.MethodGet, "/router/hf/memory", ""},
		{[]string{"hf-load", "hf.co/o/m:Q4"}, http.MethodPost, "/router/hf/ollama/load", `{"model":"hf.co/o/m:Q4"}`},
		{[]string{"hf-load", "hf.co/o/m:Q4", "2h"}, http.MethodPost, "/router/hf/ollama/load", `{"keep_alive":"2h","model":"hf.co/o/m:Q4"}`},
		{[]string{"hf-unload", "hf.co/o/m:Q4"}, http.MethodPost, "/router/hf/ollama/unload", `{"model":"hf.co/o/m:Q4"}`},
		{[]string{"hf-unload", "--all"}, http.MethodPost, "/router/hf/ollama/unload", `{"all":true}`},
	}
	for _, tc := range cases {
		var method, path, body string
		front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			method, path = r.Method, r.URL.Path
			var v any
			if json.Unmarshal(raw, &v) == nil && v != nil {
				out, _ := json.Marshal(v)
				body = string(out)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		code, _, stderr := captureCLIOutput(t, func() int { return runRemoteCLI(front.URL, "", tc.args) })
		front.Close()
		if code != 0 || method != tc.method || path != tc.path || body != tc.body {
			t.Fatalf("%v: exit %d %s %s %q (stderr %q)", tc.args, code, method, path, body, stderr)
		}
	}
}
