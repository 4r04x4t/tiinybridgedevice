//go:build !mips && !mipsle

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// statsHistoryServer answers /stats and /stats/history like the bridge and
// records the request targets it saw.
func statsHistoryServer(t *testing.T, historyStatus int) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/stats":
			_, _ = w.Write([]byte(`{"requests_total":42}`))
		case "/stats/history":
			w.WriteHeader(historyStatus)
			if historyStatus != http.StatusOK {
				_, _ = w.Write([]byte(`{"error":{"message":"nope","type":"invalid_request_error","code":"invalid_range"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"range":"days","bucket_seconds":86400,"buckets":[
				{"start":"2026-12-08T00:00:00Z","requests":5,"local_tokens":50,"cloud_input_tokens":0,"cloud_output_tokens":0,"errors":0},
				{"start":"2026-12-09T00:00:00Z","requests":1,"local_tokens":7,"cloud_input_tokens":11,"cloud_output_tokens":5,"errors":2},
				{"start":"2026-12-10T00:00:00Z","requests":3,"local_tokens":21,"cloud_input_tokens":0,"cloud_output_tokens":0,"errors":0}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestCLIStatsDaysPrintsTheLastDailyBuckets(t *testing.T) {
	for _, args := range [][]string{{"stats", "--days", "2"}, {"stats", "--days=2"}} {
		server, seen := statsHistoryServer(t, http.StatusOK)
		code, stdout, stderr := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "", args) })
		if code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, code, stderr)
		}
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "date") ||
			strings.Join(strings.Fields(lines[1]), " ") != "2026-12-09 1 7 11 5 2" ||
			strings.Join(strings.Fields(lines[2]), " ") != "2026-12-10 3 21 0 0 0" {
			t.Fatalf("%v printed:\n%s", args, stdout)
		}
		if got := seen(); len(got) != 1 || got[0] != "/stats/history?range=days" {
			t.Fatalf("%v requested %v", args, got)
		}
	}
}

func TestCLIStatsDaysPrintsWhatTheBridgeHasWhenAskedForMore(t *testing.T) {
	server, _ := statsHistoryServer(t, http.StatusOK)
	code, stdout, _ := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "", []string{"stats", "--days", "35"}) })
	if lines := strings.Split(strings.TrimSpace(stdout), "\n"); code != 0 || len(lines) != 4 {
		t.Fatalf("exit %d, printed:\n%s", code, stdout)
	}
}

func TestCLIStatsWithoutDaysKeepsItsOutput(t *testing.T) {
	server, seen := statsHistoryServer(t, http.StatusOK)
	code, stdout, _ := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "", []string{"stats"}) })
	if code != 0 || strings.TrimSpace(stdout) != `{"requests_total":42}` {
		t.Fatalf("exit %d, printed %q", code, stdout)
	}
	if got := seen(); len(got) != 1 || got[0] != "/stats" {
		t.Fatalf("requested %v", got)
	}
}

func TestCLIStatsDaysRejectsBadValuesWithoutARequest(t *testing.T) {
	for _, args := range [][]string{
		{"--days", "0"}, {"--days", "36"}, {"--days", "x"}, {"--days"}, {"--days=-1"}, {"--weeks", "2"}, {"--days", "2", "extra"},
	} {
		server, seen := statsHistoryServer(t, http.StatusOK)
		code, _, stderr := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "", append([]string{"stats"}, args...)) })
		if code != 2 || !strings.Contains(stderr, "usage: stats [--days N]") {
			t.Fatalf("%v: exit %d, stderr %q", args, code, stderr)
		}
		if got := seen(); len(got) != 0 {
			t.Fatalf("%v: a bad value still sent %v", args, got)
		}
	}
}

func TestCLIStatsDaysReportsABridgeError(t *testing.T) {
	server, _ := statsHistoryServer(t, http.StatusBadRequest)
	code, stdout, _ := captureCLIOutput(t, func() int { return runRemoteCLI(server.URL, "", []string{"stats", "--days", "3"}) })
	if code != 1 || !strings.Contains(stdout, "invalid_range") {
		t.Fatalf("exit %d, printed %q", code, stdout)
	}
}
