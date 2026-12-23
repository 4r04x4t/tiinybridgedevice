package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestPlanWebAppStop(t *testing.T) {
	running := []string{"wa-openwebui", "wa-openwebui-ollama", "wa-autogpt-postgres"}
	cases := []struct {
		name          string
		requested     []string
		includeOWUI   bool
		wantStop      []string
		wantProtected []string
		wantSkipped   []string
	}{
		{
			name:          "empty request excludes openwebui",
			requested:     nil,
			includeOWUI:   false,
			wantStop:      []string{"wa-autogpt-postgres"},
			wantProtected: []string{"wa-openwebui", "wa-openwebui-ollama"},
		},
		{
			name:          "explicit openwebui without flag is protected",
			requested:     []string{"wa-openwebui"},
			includeOWUI:   false,
			wantProtected: []string{"wa-openwebui"},
		},
		{
			name:        "explicit openwebui with flag is stopped",
			requested:   []string{"wa-openwebui", "wa-autogpt-postgres"},
			includeOWUI: true,
			wantStop:    []string{"wa-openwebui", "wa-autogpt-postgres"},
		},
		{
			name:        "unknown app is skipped",
			requested:   []string{"wa-missing", "wa-autogpt-postgres"},
			includeOWUI: false,
			wantStop:    []string{"wa-autogpt-postgres"},
			wantSkipped: []string{"wa-missing"},
		},
		{
			name:        "explicit empty list stops nothing",
			requested:   []string{},
			includeOWUI: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stop, prot, skip := planWebAppStop(running, tc.requested, tc.includeOWUI)
			if !reflect.DeepEqual(stop, tc.wantStop) {
				t.Fatalf("stop = %v, want %v", stop, tc.wantStop)
			}
			if !reflect.DeepEqual(prot, tc.wantProtected) {
				t.Fatalf("protected = %v, want %v", prot, tc.wantProtected)
			}
			if !reflect.DeepEqual(skip, tc.wantSkipped) {
				t.Fatalf("skipped = %v, want %v", skip, tc.wantSkipped)
			}
		})
	}
}

func newWebAppsFakeDevice(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var stopped []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/webapp/running":
			_, _ = w.Write([]byte(`{"data":[{"app_container_name":"wa-openwebui","status":"running"},{"app_container_name":"wa-autogpt-postgres","status":"running"}]}`))
		case "/api/v1/webapp/stop":
			var body struct {
				Name string `json:"app_container_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			stopped = append(stopped, body.Name)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/v1/npu/status":
			_, _ = w.Write([]byte(`{"memory":{"total":33342316544,"used":22796152832,"free":10546163712}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &stopped
}

func TestRouterMemoryStopWebApps(t *testing.T) {
	srv, stopped := newWebAppsFakeDevice(t)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP:    strings.TrimPrefix(srv.URL, "http://"),
		BridgeToken: "test-admin-token",
	})

	// Preview without confirm: no /api/v1/webapp/stop calls.
	rec := authTestRequest(bridge, http.MethodPost, "/router/memory/stop-webapps", `{}`, "test-admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"preview":true`) || len(*stopped) != 0 {
		t.Fatalf("expected preview without stopping, got body=%s stopped=%v", rec.Body.String(), *stopped)
	}

	// Confirmed stop: stops only non-OpenWebUI app.
	rec = authTestRequest(bridge, http.MethodPost, "/router/memory/stop-webapps", `{"confirm":true}`, "test-admin-token", lanTestRemoteAddr)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !reflect.DeepEqual(*stopped, []string{"wa-autogpt-postgres"}) {
		t.Fatalf("stopped = %v, want [wa-autogpt-postgres]", *stopped)
	}

	// Non-admin / missing token rejected.
	rec = authTestRequest(bridge, http.MethodPost, "/router/memory/stop-webapps", `{"confirm":true}`, "", lanTestRemoteAddr)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}
	assertOpenAIErrorBody(t, rec.Body.Bytes(), "")
}

// The WebUI sends the ticked apps, so an empty list means "none". Only a caller
// that leaves the list out (or sends null, like the CLI) asks for every app.
func TestRouterMemoryStopWebAppsTellsAnEmptyListFromAMissingOne(t *testing.T) {
	for _, tc := range []struct {
		body string
		want []string
	}{
		{`{"apps":[],"include_openwebui":false,"confirm":true}`, nil},
		{`{"apps":[],"include_openwebui":true,"confirm":true}`, nil},
		{`{"apps":null,"confirm":true}`, []string{"wa-autogpt-postgres"}},
	} {
		srv, stopped := newWebAppsFakeDevice(t)
		bridge := newRouteTestBridge(t, Config{
			DeviceIP:    strings.TrimPrefix(srv.URL, "http://"),
			BridgeToken: "test-admin-token",
		})
		rec := authTestRequest(bridge, http.MethodPost, "/router/memory/stop-webapps", tc.body, "test-admin-token", lanTestRemoteAddr)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200: %s", tc.body, rec.Code, rec.Body.String())
		}
		if !reflect.DeepEqual(*stopped, tc.want) {
			t.Errorf("%s stopped %v, want %v", tc.body, *stopped, tc.want)
		}
	}
}
