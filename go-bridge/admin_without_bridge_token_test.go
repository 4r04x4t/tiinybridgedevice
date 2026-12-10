package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScopedTokensAreNeverAdminWithoutBridgeToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer upstream.Close()
	configs := map[string]Config{
		"client tokens only":    {ClientTokens: "codex=client-token"},
		"client and kiosk only": {ClientTokens: "codex=client-token", KioskToken: "kiosk-token"},
	}
	const lan = "192.168.1.90:40000"
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			cfg.OpenAIUpstream = upstream.URL + "/v1"
			bridge := newRouteTestBridge(t, cfg)
			adminCalls := []struct{ method, path, body string }{
				{http.MethodGet, "/router/token", ""},
				{http.MethodGet, "/router/route", ""},
				{http.MethodPost, "/router/route", `{"client":"codex","mode":"cloud"}`},
				{http.MethodPost, "/router/factory-reset", `{"confirm":"no"}`},
				{http.MethodPost, "/router/tokens/ephemeral", `{"name":"x","cloud":true}`},
				{http.MethodPost, "/api/v1/sys/reboot/", `{}`},
			}
			for _, call := range adminCalls {
				rec := authTestRequest(bridge, call.method, call.path, call.body, "client-token", lan)
				if rec.Code != http.StatusUnauthorized {
					t.Errorf("%s %s with a client token = %d, want 401 (%s)", call.method, call.path, rec.Code, strings.TrimSpace(rec.Body.String()))
				}
			}
			if got := bridge.routes.Get("codex").Mode; got != routeModeLocal {
				t.Errorf("a client token changed its own route to %q", got)
			}
			if rec := authTestRequest(bridge, http.MethodGet, "/v1/models", "", "client-token", lan); rec.Code != http.StatusOK {
				t.Errorf("ordinary client request = %d, want 200", rec.Code)
			}
		})
	}
}
