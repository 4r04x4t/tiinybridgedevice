package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRouterAdminReadAndValidationPaths(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"fullname":"model-a","status":"running","type":"Text Generation"}]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer device.Close()
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:          strings.TrimPrefix(device.URL, "http://"),
		OpenAIUpstream:    device.URL + "/v1",
		AnthropicUp:       device.URL,
		OllamaUp:          device.URL,
		DefaultModel:      "model-a",
		IdleUnloadMinutes: 15,
	})

	assertHandlerStatus(t, http.MethodGet, "/router/autostart", "", http.StatusOK, bridge.handleRouterAutoStart)
	assertHandlerStatus(t, http.MethodDelete, "/router/autostart", "", http.StatusMethodNotAllowed, bridge.handleRouterAutoStart)
	assertHandlerStatus(t, http.MethodPost, "/router/autostart", "{", http.StatusBadRequest, bridge.handleRouterAutoStart)
	assertHandlerStatus(t, http.MethodPost, "/router/autostart", `{"pinned_model":"bad model"}`, http.StatusBadRequest, bridge.handleRouterAutoStart)
	assertHandlerStatus(t, http.MethodPost, "/router/autostart", `{"pinned_model":"model-a"}`, http.StatusOK, bridge.handleRouterAutoStart)

	assertHandlerStatus(t, http.MethodPost, "/router/devices/select", `{}`, http.StatusBadRequest, bridge.handleRouterDeviceSelect)
	assertHandlerStatus(
		t,
		http.MethodPost,
		"/router/devices/select",
		fmt.Sprintf(`{"ip":%q,"transport":"usb"}`, strings.TrimPrefix(device.URL, "http://")),
		http.StatusOK,
		bridge.handleRouterDeviceSelect,
	)
	assertHandlerStatus(t, http.MethodGet, "/router/settings", "", http.StatusOK, bridge.handleRouterSettings)
	assertHandlerStatus(t, http.MethodPost, "/router/settings", "{", http.StatusBadRequest, bridge.handleRouterSettings)
	assertHandlerStatus(t, http.MethodPost, "/router/settings", `{"default_model":"model-a","responses_mode":"translate"}`, http.StatusOK, bridge.handleRouterSettings)
	assertHandlerStatus(t, http.MethodGet, "/router/wifi", "", http.StatusOK, bridge.handleRouterWifi)
	assertHandlerStatus(t, http.MethodPut, "/router/wifi", "", http.StatusMethodNotAllowed, bridge.handleRouterWifi)
	assertHandlerStatus(t, http.MethodPost, "/router/wifi", `{}`, http.StatusBadRequest, bridge.handleRouterWifi)
	assertHandlerStatus(t, http.MethodGet, "/router/selftest", "", http.StatusOK, bridge.handleRouterSelfTest)

	bridge.cfg.OfflineMode = true
	assertHandlerStatus(t, http.MethodGet, "/router/hf/search?q=test", "", http.StatusBadRequest, bridge.handleRouterHFSearch)
	assertHandlerStatus(t, http.MethodGet, "/router/hf/files?repo=owner/model", "", http.StatusBadRequest, bridge.handleRouterHFFiles)

	bridge.cfg.OfflineMode = false
	assertHandlerStatus(t, http.MethodDelete, "/router/hf/search", "", http.StatusMethodNotAllowed, bridge.handleRouterHFSearch)
	assertHandlerStatus(t, http.MethodDelete, "/router/hf/files", "", http.StatusMethodNotAllowed, bridge.handleRouterHFFiles)
	assertHandlerStatus(t, http.MethodGet, "/router/hf/files", "", http.StatusBadRequest, bridge.handleRouterHFFiles)

	assertHandlerStatus(t, http.MethodGet, "/v1/models/model-a", "", http.StatusOK, bridge.handleSingleModelLookup)
	assertHandlerStatus(t, http.MethodGet, "/v1/models/missing", "", http.StatusNotFound, bridge.handleSingleModelLookup)
	assertHandlerStatus(t, http.MethodGet, "/router/time", "", http.StatusOK, bridge.handleRouterTime)
	assertHandlerStatus(t, http.MethodPost, "/router/time", `{"unix":1}`, http.StatusBadRequest, bridge.handleRouterTime)
	assertHandlerStatus(t, http.MethodPost, "/router/time", `{"unix":1800000000}`, http.StatusOK, bridge.handleRouterTime)
}

func TestRouterWebAppPrivateBackendPolicy(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	assertHandlerStatus(t, http.MethodGet, "/webapp/not-a-port/test", "", http.StatusBadRequest, bridge.handleWebAppPortProxy)
	assertHandlerStatus(t, http.MethodGet, "/webapp/9891/", "", http.StatusForbidden, bridge.handleWebAppPortProxy)

	req := httptest.NewRequest(http.MethodGet, "/webapp/8080", nil)
	deviceURL, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	bridge.deviceURL = deviceURL
	rec := httptest.NewRecorder()
	bridge.handleWebAppPortProxy(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("redirect status = %d", rec.Code)
	}
}

func assertHandlerStatus(
	t *testing.T,
	method string,
	path string,
	body string,
	want int,
	handler func(http.ResponseWriter, *http.Request),
) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s status = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
}
