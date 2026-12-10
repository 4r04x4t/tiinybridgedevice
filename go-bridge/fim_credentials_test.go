package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// newFIMTestBridge returns a bridge whose upstream answers every chat call
// and reports the model each call asked for.
func newFIMTestBridge(t *testing.T, cfg Config) (*Bridge, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			_, _ = w.Write([]byte(`{"running":["fim-model","aliased-model"]}`))
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		models = append(models, body.Model)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"content":"return x + 1"}}]}`))
	}))
	t.Cleanup(upstream.Close)
	cfg.DeviceIP = strings.TrimPrefix(upstream.URL, "http://")
	cfg.OpenAIUpstream = upstream.URL + "/v1"
	cfg.OfflineMode = true
	cfg.Timeout = 2 * time.Second
	bridge := newRouteTestBridge(t, cfg)
	return bridge, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, models...)
	}
}

func fimTestRequest(headers map[string]string) *http.Request {
	req := lanTestRequest(http.MethodPost, "/v1/fim/completions",
		strings.NewReader(`{"model":"fim-model","prefix":"func add(x int) int {\n  ","suffix":"\n}"}`))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return req
}

func TestFIMAcceptsEveryWayToSendTheToken(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"bearer":    {"Authorization": "Bearer client-token"},
		"x-api-key": {"x-api-key": "client-token"},
	} {
		t.Run(name, func(t *testing.T) {
			bridge, _ := newFIMTestBridge(t, Config{BridgeToken: "admin-token", ClientTokens: "codex=client-token"})
			rec := httptest.NewRecorder()

			bridge.ServeHTTP(rec, fimTestRequest(headers))

			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "return x + 1") {
				t.Fatalf("FIM with the token in %s = %d %s", name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestFIMInnerRequestKeepsTheCallersClientName(t *testing.T) {
	bridge, models := newFIMTestBridge(t, Config{BridgeToken: "admin-token"})
	if err := bridge.routes.SetAliases("ide", map[string]string{"fim-model": "aliased-model"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()

	bridge.ServeHTTP(rec, fimTestRequest(map[string]string{"Authorization": "Bearer admin-token", "X-Tiiny-Client": "ide"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("FIM = %d %s", rec.Code, rec.Body.String())
	}
	if got := models(); len(got) != 1 || got[0] != "aliased-model" {
		t.Fatalf("upstream models = %v; want the alias of client \"ide\" applied to the inner request", got)
	}
}
