//go:build !mips && !mipsle

package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCLIHFPullSkipPreflightFlag(t *testing.T) {
	recorder := &cliRequestRecorder{token: "admin-token", bodyPrefix: 200}
	server := httptest.NewServer(recorder)
	defer server.Close()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"hf-pull", "--skip-preflight", "hf.co/org/model:Q4"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","skip_preflight":true,"stream":false}`},
		{[]string{"hf-pull", "hf.co/org/model:Q4", "--skip-preflight"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","skip_preflight":true,"stream":false}`},
		{[]string{"hf-pull", "hf.co/org/model:Q4"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","stream":false}`},
	}
	for _, tc := range cases {
		recorder.Take()
		if code := runRemoteCLI(server.URL, "admin-token", tc.args); code != 0 {
			t.Fatalf("%q: exit code = %d", tc.args, code)
		}
		if got := recorder.Take(); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("%q: requests = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestCLIHFPullRejectsBadArgumentsBeforeAnyRequest(t *testing.T) {
	recorder := &cliRequestRecorder{token: "admin-token", bodyPrefix: 200}
	server := httptest.NewServer(recorder)
	defer server.Close()

	for _, args := range [][]string{
		{"hf-pull", "--skip-preflight"},
		{"hf-pull", "--force", "hf.co/org/model:Q4"},
		{"hf-pull", "hf.co/org/a:Q4", "hf.co/org/b:Q4"},
	} {
		code, _, stderr := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "admin-token", args) })
		if code != 2 || !strings.Contains(stderr, "--skip-preflight") {
			t.Errorf("%q: exit code = %d, stderr = %q; want 2 and a usage line naming --skip-preflight", args, code, stderr)
		}
		if got := recorder.Take(); len(got) != 0 {
			t.Errorf("%q: a usage error still sent requests: %q", args, got)
		}
	}
}
