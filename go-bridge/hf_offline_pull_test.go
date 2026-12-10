package main

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"
)

// useOfflineHFClient makes every HuggingFace request fail the way it does on
// a router without internet: the given error comes back instead of a reply.
func useOfflineHFClient(t *testing.T, failure error) {
	t.Helper()
	previous := hfHTTPClient
	hfHTTPClient = func(time.Duration, string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, failure
		})}
	}
	t.Cleanup(func() { hfHTTPClient = previous })
}

func routerDNSFailure() error {
	return &net.DNSError{Err: "read udp [::1]:53355->[::1]:53: read: connection refused", Name: "huggingface.co", Server: "[::1]:53"}
}

func TestIsRouterOfflineError(t *testing.T) {
	offline := []error{
		routerDNSFailure(),
		&net.OpError{Op: "dial", Net: "tcp", Err: &net.OpError{Op: "connect", Err: syscall.ENETUNREACH}},
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH},
	}
	for _, err := range offline {
		if !isRouterOfflineError(err) {
			t.Fatalf("%v is not seen as a router without internet", err)
		}
	}
	for _, err := range []error{nil, &upstreamStatusError{status: 404, message: "x"}, syscall.ECONNRESET} {
		if isRouterOfflineError(err) {
			t.Fatalf("%v is wrongly seen as a router without internet", err)
		}
	}
}

func TestHFPullWithoutRouterInternetStillReachesTheTiiny(t *testing.T) {
	bridge, device := newPreflightBridge(t)
	useOfflineHFClient(t, routerDNSFailure())

	rec := pullHF(bridge, `{"model":"hf.co/org/mixed:Q4_K_M","stream":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var reply map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply["preflight"] != "skipped_router_offline" {
		t.Fatalf("reply does not say the size check was skipped: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "[::1]:53") {
		t.Fatalf("raw resolver error leaked: %s", rec.Body.String())
	}

	stream := pullHF(bridge, `{"model":"hf.co/org/mixed:Q4_K_M"}`)
	first, _, _ := strings.Cut(stream.Body.String(), "\n")
	if stream.Code != http.StatusOK || !strings.Contains(first, `"preflight":"skipped_router_offline"`) {
		t.Fatalf("stream does not start with the skipped note: %d %s", stream.Code, stream.Body.String())
	}
	if pulls := device.pulled(); len(pulls) != 2 {
		t.Fatalf("pulls = %v, want 2", pulls)
	}
}

func TestHFPullStillRefusesARealHFAnswerWhenOnline(t *testing.T) {
	bridge, device := newPreflightBridge(t)
	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/missing:Q4_K_M"}`), http.StatusConflict, "hf_preflight_unverified")
	assertOpenAIErrorReply(t, pullHF(bridge, `{"model":"hf.co/org/big"}`), http.StatusBadRequest, "model_too_large")
	if pulls := device.pulled(); len(pulls) != 0 {
		t.Fatalf("pulls = %v, want none", pulls)
	}
}

func TestHFPullInOfflineModeSkipsTheSizeCheck(t *testing.T) {
	bridge, device := newPreflightBridge(t)
	bridge.cfg.OfflineMode = true
	useOfflineHFClient(t, errUnexpectedHFCall)

	rec := pullHF(bridge, `{"model":"hf.co/org/big","stream":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"preflight":"skipped_offline_mode"`) {
		t.Fatalf("offline mode pull: %d %s", rec.Code, rec.Body.String())
	}
	if pulls := device.pulled(); len(pulls) != 1 {
		t.Fatalf("pulls = %v, want 1", pulls)
	}
}

var errUnexpectedHFCall = &net.OpError{Op: "dial", Err: syscall.ECONNRESET}
