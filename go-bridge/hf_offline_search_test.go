package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestHFLookupsWithoutRouterInternetExplainTheProblem(t *testing.T) {
	bridge, _ := newPreflightBridge(t)
	useOfflineHFClient(t, routerDNSFailure())
	routes := []struct {
		handler http.HandlerFunc
		path    string
	}{
		{bridge.handleRouterHFSearch, "/router/hf/search?q=llama"},
		{bridge.handleRouterHFFiles, "/router/hf/files?repo=org/mixed"},
		{bridge.handleRouterHFResolve, "/router/hf/resolve?repo=org/mixed"},
	}
	for _, route := range routes {
		rec := serveHandler(route.handler, http.MethodGet, route.path, "")
		assertOpenAIErrorReply(t, rec, http.StatusServiceUnavailable, "router_offline")
		body := rec.Body.String()
		if strings.Contains(body, "[::1]") || strings.Contains(body, "read udp") {
			t.Fatalf("%s: raw resolver error leaked: %s", route.path, body)
		}
		for _, want := range []string{"no internet connection", "hf.co/", "WAN", "DNS"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: reply lacks %q: %s", route.path, want, body)
			}
		}
	}
}

func TestHFSearchUsesTheHubSeam(t *testing.T) {
	bridge, _ := newPreflightBridge(t)
	rec := serveHandler(bridge.handleRouterHFSearch, http.MethodGet, "/router/hf/search?q=llama", "")
	// The fake hub answers 500 for unknown paths: the request reached it.
	assertOpenAIErrorReply(t, rec, http.StatusInternalServerError, "hf_http_error")
}
