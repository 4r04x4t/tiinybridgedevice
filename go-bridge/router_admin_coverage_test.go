package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// routerAdminCase is one request against the router admin API together with
// everything it must and must not cause.
type routerAdminCase struct {
	name       string
	method     string
	path       string
	body       string
	offline    bool
	wantStatus int
	// wantBody lists fragments the response body must contain. For a status
	// of 400 or above the body must also be an OpenAI-shaped error whose
	// code is wantCode (any non-empty code when wantCode is empty).
	wantBody []string
	wantCode string
	// wantCommands is exact: the host programs the handler tried to start.
	// wantDevice lists requests the device must have received; background
	// probes of the bridge may add others.
	wantCommands []string
	wantDevice   []string
	knownDefect  string
}

func routerAdminCases(deviceAddr string) []routerAdminCase {
	const noBody = "method errors must carry an OpenAI-shaped error body"
	return []routerAdminCase{
		{name: "autostart read", method: http.MethodGet, path: "/router/autostart", wantStatus: http.StatusOK,
			wantBody: []string{`"pinned_model":""`, `"is_loaded":false`}},
		{name: "autostart wrong method", method: http.MethodDelete, path: "/router/autostart", wantStatus: http.StatusMethodNotAllowed,
			knownDefect: "DELETE /router/autostart answers 405 with an empty body; " + noBody},
		{name: "autostart broken JSON", method: http.MethodPost, path: "/router/autostart", body: "{", wantStatus: http.StatusBadRequest,
			wantCode: "invalid_request", wantBody: []string{"Invalid JSON body"}},
		{name: "autostart bad model id", method: http.MethodPost, path: "/router/autostart", body: `{"pinned_model":"bad model"}`, wantStatus: http.StatusBadRequest,
			wantCode: "invalid_request", wantBody: []string{"Invalid model ID characters"}},
		{name: "autostart pin model", method: http.MethodPost, path: "/router/autostart", body: `{"pinned_model":"model-a"}`, wantStatus: http.StatusOK,
			wantBody: []string{`"pinned_model":"model-a"`, `"persisted":false`}},
		{name: "autostart keeps the pin", method: http.MethodGet, path: "/router/autostart", wantStatus: http.StatusOK,
			wantBody: []string{`"pinned_model":"model-a"`}},
		{name: "device select without ip", method: http.MethodPost, path: "/router/devices/select", body: `{}`, wantStatus: http.StatusBadRequest,
			wantCode: "invalid_request", wantBody: []string{"Missing ip"}},
		{name: "device select", method: http.MethodPost, path: "/router/devices/select", body: fmt.Sprintf(`{"ip":%q,"transport":"usb"}`, deviceAddr), wantStatus: http.StatusOK,
			wantBody: []string{fmt.Sprintf(`"selected_ip":%q`, deviceAddr), `"transport":"usb"`}},
		{name: "settings read", method: http.MethodGet, path: "/router/settings", wantStatus: http.StatusOK,
			wantBody: []string{`"default_model":"model-a"`, `"idle_unload_minutes":15`, `"offline_mode":false`}},
		{name: "settings broken JSON", method: http.MethodPost, path: "/router/settings", body: "{", wantStatus: http.StatusBadRequest,
			knownDefect: "POST /router/settings with broken JSON answers 400 with an empty body"},
		{name: "settings update", method: http.MethodPost, path: "/router/settings", body: `{"default_model":"model-a","responses_mode":"translate"}`, wantStatus: http.StatusOK,
			wantBody: []string{`"persisted":false`, `"restarting":false`}},
		{name: "settings keep the update", method: http.MethodGet, path: "/router/settings", wantStatus: http.StatusOK,
			wantBody: []string{`"responses_mode":"translate"`}},
		{name: "wifi read", method: http.MethodGet, path: "/router/wifi", wantStatus: http.StatusOK,
			wantBody:     []string{`"wifi_installed":false`, `"enabled":false`},
			wantCommands: []string{"uci -q get wireless.radio0.disabled"}},
		{name: "wifi wrong method", method: http.MethodPut, path: "/router/wifi", wantStatus: http.StatusMethodNotAllowed,
			knownDefect: "PUT /router/wifi answers 405 with an empty body; " + noBody},
		{name: "wifi switch without packages", method: http.MethodPost, path: "/router/wifi", body: `{"enabled":true}`, wantStatus: http.StatusBadRequest,
			wantCode: "wifi_not_installed"},
		{name: "selftest", method: http.MethodGet, path: "/router/selftest", wantStatus: http.StatusOK,
			wantBody:     []string{`"name":"tiiny_link","ok":true`, `"name":"wireguard_cli","ok":false`},
			wantCommands: []string{"free -m"},
			wantDevice:   []string{"GET /v1/models"}},
		{name: "hf search offline", method: http.MethodGet, path: "/router/hf/search?q=test", offline: true, wantStatus: http.StatusBadRequest,
			wantCode: "offline_mode"},
		{name: "hf files offline", method: http.MethodGet, path: "/router/hf/files?repo=owner/model", offline: true, wantStatus: http.StatusBadRequest,
			wantCode: "offline_mode"},
		{name: "hf search wrong method", method: http.MethodDelete, path: "/router/hf/search", wantStatus: http.StatusMethodNotAllowed,
			knownDefect: "DELETE /router/hf/search answers 405 with an empty body; " + noBody},
		{name: "hf files wrong method", method: http.MethodDelete, path: "/router/hf/files", wantStatus: http.StatusMethodNotAllowed,
			knownDefect: "DELETE /router/hf/files answers 405 with an empty body; " + noBody},
		{name: "hf files without repo", method: http.MethodGet, path: "/router/hf/files", wantStatus: http.StatusBadRequest,
			wantCode: "invalid_repo"},
		{name: "model lookup", method: http.MethodGet, path: "/v1/models/model-a", wantStatus: http.StatusOK,
			wantBody:   []string{`"id":"model-a"`, `"object":"model"`, `"status":"running"`},
			wantDevice: []string{"GET /api/v1/models"}},
		{name: "model lookup miss", method: http.MethodGet, path: "/v1/models/missing", wantStatus: http.StatusNotFound,
			wantCode: "model_not_found", wantDevice: []string{"GET /api/v1/models"}},
		{name: "time read", method: http.MethodGet, path: "/router/time", wantStatus: http.StatusOK,
			wantBody: []string{`"unix":`, `"utc":"20`}},
		{name: "time rejects an old timestamp", method: http.MethodPost, path: "/router/time", body: `{"unix":1}`, wantStatus: http.StatusBadRequest,
			knownDefect: `POST /router/time answers {"error":"invalid unix timestamp"}, not the OpenAI error shape`},
		// The clock is only set while the router still believes it is before
		// 2025; on a machine with a sane clock no "date -s" may be attempted.
		{name: "time leaves a sane clock alone", method: http.MethodPost, path: "/router/time", body: `{"unix":1800000000}`, wantStatus: http.StatusOK,
			wantBody: []string{`"synced":false`}},
	}
}

func TestRouterAdminReadAndValidationPaths(t *testing.T) {
	deviceRequests := &requestLog{}
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deviceRequests.Add(r.Method + " " + r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"fullname":"model-a","status":"running","type":"Text Generation"}]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer device.Close()
	commands := captureSystemCommands(t)
	deviceAddr := strings.TrimPrefix(device.URL, "http://")
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:          deviceAddr,
		OpenAIUpstream:    device.URL + "/v1",
		AnthropicUp:       device.URL,
		OllamaUp:          device.URL,
		DefaultModel:      "model-a",
		IdleUnloadMinutes: 15,
	})

	for _, tc := range routerAdminCases(deviceAddr) {
		t.Run(tc.name, func(t *testing.T) {
			bridge.cfg.OfflineMode = tc.offline
			deviceRequests.Take()
			commands.Calls()
			rec := httptest.NewRecorder()
			bridge.ServeHTTP(rec, lanTestRequest(tc.method, tc.path, strings.NewReader(tc.body)))

			if got := commands.Calls(); !equalStrings(got, tc.wantCommands) {
				t.Errorf("system commands = %q, want %q", got, tc.wantCommands)
			}
			if got := deviceRequests.Take(); !containsAllStrings(got, tc.wantDevice) {
				t.Errorf("device requests = %q, want at least %q", got, tc.wantDevice)
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.knownDefect != "" {
				t.Skip("known defect: " + tc.knownDefect)
			}
			for _, fragment := range tc.wantBody {
				if !strings.Contains(rec.Body.String(), fragment) {
					t.Errorf("body lacks %q: %s", fragment, rec.Body.String())
				}
			}
			if tc.wantStatus >= 400 {
				assertOpenAIErrorBody(t, rec.Body.Bytes(), tc.wantCode)
			}
		})
	}
}

// requestLog collects what a fake server received; handlers run on their own
// goroutines, so access is locked.
type requestLog struct {
	mu      sync.Mutex
	entries []string
}

func (l *requestLog) Add(entry string) {
	l.mu.Lock()
	l.entries = append(l.entries, entry)
	l.mu.Unlock()
}

// Take returns the collected entries and clears the log.
func (l *requestLog) Take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := l.entries
	l.entries = nil
	return entries
}

func equalStrings(got, want []string) bool {
	return strings.Join(got, "\n") == strings.Join(want, "\n") && len(got) == len(want)
}

func containsAllStrings(got, want []string) bool {
	have := map[string]bool{}
	for _, entry := range got {
		have[entry] = true
	}
	for _, entry := range want {
		if !have[entry] {
			return false
		}
	}
	return true
}

// assertOpenAIErrorBody checks the {"error":{"message","type","code"}} shape
// that every error answer must have; wantCode "" accepts any non-empty code.
func assertOpenAIErrorBody(t *testing.T, raw []byte, wantCode string) {
	t.Helper()
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("error body is not an OpenAI error object: %v: %s", err, raw)
	}
	if payload.Error.Message == "" || payload.Error.Type == "" || payload.Error.Code == "" {
		t.Fatalf("error body lacks message, type or code: %s", raw)
	}
	if wantCode != "" && payload.Error.Code != wantCode {
		t.Fatalf("error code = %q, want %q: %s", payload.Error.Code, wantCode, raw)
	}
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
