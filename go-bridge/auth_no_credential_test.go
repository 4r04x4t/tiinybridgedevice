package main

import (
	"net/http"
	"testing"
)

func TestRequestsWithoutACredentialDoNotThrottleTheirAddress(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token", KioskToken: "kiosk-token"})
	const lan = "192.168.1.60:40000"

	// A page that polls protected routes before its token is entered.
	for i := 0; i < authFailureLimit+5; i++ {
		for _, path := range []string{"/v1/models", "/router/info"} {
			rec := authTestRequest(bridge, http.MethodGet, path, "", "", lan)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("request %d to %s without a token = %d, want 401 every time", i, path, rec.Code)
			}
		}
	}

	if rec := authTestRequest(bridge, http.MethodGet, "/router/route", "", "admin-token", lan); rec.Code != http.StatusOK {
		t.Fatalf("admin from the same address = %d %s; token-less requests must not lock it out", rec.Code, rec.Body.String())
	}
}

func TestWrongTokenAfterTokenlessRequestsIsStillCounted(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "admin-token"})
	const lan = "192.168.1.61:40000"

	for i := 0; i < authFailureLimit; i++ {
		authTestRequest(bridge, http.MethodGet, "/v1/models", "", "", lan)
		authTestRequest(bridge, http.MethodGet, "/v1/models", "", "wrong-token", lan)
	}

	if rec := authTestRequest(bridge, http.MethodGet, "/v1/models", "", "", lan); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d wrong tokens = %d, want 429", authFailureLimit, rec.Code)
	}
}
