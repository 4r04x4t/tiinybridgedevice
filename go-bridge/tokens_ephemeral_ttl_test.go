package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// A token lives at most 24 hours. The reply states the lifetime the token
// really has, so a client that caches it does not outlive it.
func TestEphemeralTokenReplyStatesTheRealLifetime(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	for body, want := range map[string]int{
		`{"name":"ci","ttl":"30m"}`:  1800,
		`{"name":"ci","ttl":"24h"}`:  86400,
		`{"name":"ci","ttl":"168h"}`: 86400,
		`{"name":"ci"}`:              3600,
		``:                           3600,
	} {
		rec := authTestRequest(bridge, http.MethodPost, "/router/tokens/ephemeral", body, "test-admin-token", lanTestRemoteAddr)
		var reply struct {
			ExpiresAt  time.Time `json:"expires_at"`
			TTLSeconds int       `json:"ttl_seconds"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
			t.Fatalf("%q: status = %d: %s", body, rec.Code, rec.Body.String())
		}
		if reply.TTLSeconds != want {
			t.Errorf("%q: ttl_seconds = %d, want %d", body, reply.TTLSeconds, want)
		}
		if drift := time.Until(reply.ExpiresAt) - time.Duration(want)*time.Second; drift.Abs() > time.Minute {
			t.Errorf("%q: expires_at is %v away from the stated lifetime", body, drift)
		}
	}
}

// A lifetime the bridge cannot read is refused. Falling back to the default
// would hand out a credential that is valid for longer than asked.
func TestEphemeralTokenRefusesAnUnreadableTTL(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	for body, wantCode := range map[string]string{
		`{"name":"ci","ttl":"1d"}`:  "invalid_ttl",
		`{"name":"ci","ttl":"0s"}`:  "invalid_ttl",
		`{"name":"ci","ttl":"-5m"}`: "invalid_ttl",
		`{"name":"ci","ttl":600}`:   "invalid_json",
		`{"name":"ci","ttl":"5m"`:   "invalid_json",
	} {
		rec := authTestRequest(bridge, http.MethodPost, "/router/tokens/ephemeral", body, "test-admin-token", lanTestRemoteAddr)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", body, rec.Code, rec.Body.String())
			continue
		}
		assertOpenAIErrorBody(t, rec.Body.Bytes(), wantCode)
	}
}
