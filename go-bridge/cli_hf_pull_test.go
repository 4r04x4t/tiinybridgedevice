//go:build !mips && !mipsle

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slowBridgeTransport plays a bridge that takes the given time to answer
// every CLI request, without waiting for it: a request whose deadline falls
// earlier ends the way the real transport ends it.
func slowBridgeTransport(t *testing.T, takes time.Duration) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if deadline, ok := req.Context().Deadline(); ok && time.Until(deadline) < takes {
			return nil, context.DeadlineExceeded
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"status":"success"}`)), Request: req}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// A pull lasts as long as the download and a load until the model is in RAM.
// A client that gives up earlier makes the bridge cancel it. Other commands
// keep their time limit.
func TestCLIWaitsForALongPullOrLoad(t *testing.T) {
	slowBridgeTransport(t, 30*time.Minute)
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"hf-pull", "hf.co/org/model:Q4"}, 0},
		{[]string{"hf-load", "hf.co/org/model:Q4"}, 0},
		{[]string{"hf-ps"}, 1},
	}
	for _, tc := range cases {
		code, stdout, stderr := captureCLIOutput(t, func() int { return runRemoteCLI("http://127.0.0.1:1", "admin-token", tc.args) })
		if code != tc.want {
			t.Errorf("%q: exit code = %d, want %d; stdout=%q stderr=%q", tc.args, code, tc.want, stdout, stderr)
		}
	}
}

// hf-pull shows each new status on stderr, prints the last line on stdout
// and fails when that line is an error or the stream stops too early: the
// HTTP status is 200 in every case.
func TestCLIHFPullFollowsTheProgress(t *testing.T) {
	manifest := `{"status":"pulling manifest"}` + "\n"
	cases := map[string]struct {
		progress       string
		code           int
		stdout, stderr string
	}{
		"success": {manifest + strings.Repeat(hfPullLayerLine, 2+cliMaxResponseBytes/len(hfPullLayerLine)) + `{"status":"success"}` + "\n",
			0, `{"status":"success"}` + "\n", "pulling manifest\npulling dde5aa3fc5ff\nsuccess\n"},
		"error line": {manifest + `{"error":"max retries exceeded: EOF"}` + "\n",
			1, `{"error":"max retries exceeded: EOF"}` + "\n", "pulling manifest\n"},
		"cut off": {manifest + hfPullLayerLine,
			1, "", "pulling manifest\npulling dde5aa3fc5ff\nrequest error: the pull ended before the download was complete\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/x-ndjson")
				_, _ = w.Write([]byte(tc.progress))
			}))
			defer server.Close()
			code, stdout, stderr := captureCLIOutput(t, func() int {
				return runRemoteCLI(server.URL, "admin-token", []string{"hf-pull", "hf.co/org/model:Q4"})
			})
			if code != tc.code || stdout != tc.stdout || stderr != tc.stderr {
				t.Fatalf("exit code = %d stdout=%.300q stderr=%.300q", code, stdout, stderr)
			}
		})
	}
}

func TestCLIHFPullSkipPreflightFlag(t *testing.T) {
	recorder := &cliRequestRecorder{token: "admin-token", bodyPrefix: 200}
	server := httptest.NewServer(recorder)
	defer server.Close()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"hf-pull", "--skip-preflight", "hf.co/org/model:Q4"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","skip_preflight":true,"stream":true}`},
		{[]string{"hf-pull", "hf.co/org/model:Q4", "--skip-preflight"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","skip_preflight":true,"stream":true}`},
		{[]string{"hf-pull", "hf.co/org/model:Q4"},
			`POST /router/hf/ollama/pull {"model":"hf.co/org/model:Q4","stream":true}`},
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
