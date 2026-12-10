package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// statsReadPaths are the usage routes that answer only callers with a bridge
// token once any token is configured.
var statsReadPaths = []string{"/stats", "/metrics", "/stats/history?range=days"}

const (
	statsAdminToken  = "stats-admin-token"
	statsClientToken = "stats-client-token"
	statsKioskToken  = "stats-kiosk-token"
	statsQuotaClient = "stats-quota-reader"
)

func newStatsAuthBridge(t *testing.T, clientTokens string) *Bridge {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	t.Cleanup(upstream.Close)
	return newRouteTestBridge(t, Config{
		BridgeToken:    statsAdminToken,
		ClientTokens:   clientTokens,
		KioskToken:     statsKioskToken,
		OpenAIUpstream: upstream.URL + "/v1",
	})
}

// statsRemote gives every request its own LAN peer, so the refused requests of
// one test can never add up to an auth backoff of a shared address.
func statsRemote(i int) string {
	return fmt.Sprintf("10.31.%d.%d:40000", i/250, i%250+1)
}

// /stats, /metrics and /stats/history list client token names, per-client
// usage and the upstream hosts. With tokens configured, a caller without one
// gets 401 in the OpenAI error shape; any bridge token reads them.
func TestStatsRoutesNeedABridgeToken(t *testing.T) {
	bridge := newStatsAuthBridge(t, "alice="+statsClientToken)
	n := 0
	for _, path := range statsReadPaths {
		n++
		rec := authTestRequest(bridge, http.MethodGet, path, "", "", statsRemote(n))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without a token = %d, want 401: %s", path, rec.Code, rec.Body.String())
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), "")
		for _, token := range []string{statsAdminToken, statsClientToken, statsKioskToken} {
			n++
			rec = authTestRequest(bridge, http.MethodGet, path, "", token, statsRemote(n))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s with token %q = %d, want 200: %s", path, token, rec.Code, rec.Body.String())
			}
		}
	}
}

// The usage routes are client routes, not admin routes: a client token from
// outside the LAN still reads them, and a wrong token is refused.
func TestStatsRoutesAcceptAClientTokenFromOutsideTheLAN(t *testing.T) {
	bridge := newStatsAuthBridge(t, "alice="+statsClientToken)
	for i, path := range statsReadPaths {
		rec := authTestRequest(bridge, http.MethodGet, path, "", statsClientToken, fmt.Sprintf("192.0.2.%d:40000", i+10))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with a client token from a public peer = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		rec = authTestRequest(bridge, http.MethodGet, path, "", "stats-wrong-token", statsRemote(100+i))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s with a wrong token = %d, want 401", path, rec.Code)
		}
	}
}

// A bridge with no token at all (open mode) keeps the usage routes readable.
func TestStatsRoutesStayOpenWithoutConfiguredTokens(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	for i, path := range statsReadPaths {
		rec := authTestRequest(bridge, http.MethodGet, path, "", "", statsRemote(200+i))
		if rec.Code != http.StatusOK {
			t.Fatalf("open mode GET %s = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
	}
}

// The kiosk token stays read-only on the usage routes.
func TestStatsRoutesRefuseKioskWrites(t *testing.T) {
	bridge := newStatsAuthBridge(t, "alice="+statsClientToken)
	for i, path := range statsReadPaths {
		rec := authTestRequest(bridge, http.MethodPost, path, "{}", statsKioskToken, statsRemote(300+i))
		assertOpenAIErrorReply(t, rec, http.StatusForbidden, "kiosk_read_only")
	}
}

// Polling the usage routes must neither spend a client's rpm quota nor be
// refused with 429 once the client has used its quota up.
func TestStatsReadsDoNotSpendClientQuota(t *testing.T) {
	bridge := newStatsAuthBridge(t, statsQuotaClient+"="+statsClientToken+":rpm=1")
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	previousNow := quotaNow
	quotaNow = func() time.Time { return now }
	t.Cleanup(func() {
		quotaNow = previousNow
		quotaMu.Lock()
		delete(quotaBuckets, statsQuotaClient)
		quotaMu.Unlock()
	})
	readAll := func(round int) {
		for i, path := range statsReadPaths {
			rec := authTestRequest(bridge, http.MethodGet, path, "", statsClientToken, statsRemote(400+10*round+i))
			if rec.Code != http.StatusOK {
				t.Fatalf("round %d GET %s = %d, want 200: %s", round, path, rec.Code, rec.Body.String())
			}
		}
	}
	readAll(0)
	readAll(1)
	if got := authTestRequest(bridge, http.MethodGet, "/v1/models", "", statsClientToken, statsRemote(450)).Code; got != http.StatusOK {
		t.Fatalf("first client request after the stats reads = %d, want 200 (stats reads spent the quota)", got)
	}
	if got := authTestRequest(bridge, http.MethodGet, "/v1/models", "", statsClientToken, statsRemote(451)).Code; got != http.StatusTooManyRequests {
		t.Fatalf("second client request in the minute = %d, want 429 (quota not active)", got)
	}
	readAll(2)
}
