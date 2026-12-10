//go:build !mips && !mipsle

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// hf-del must send the field the bridge reads; it sent "name", which the
// delete route rejects with 400, so the command could never delete a model.
func TestCLIHFDelSendsTheModelFieldTheBridgeExpects(t *testing.T) {
	var deleted []string
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auths/signin":
			_, _ = w.Write([]byte(`{"token":"session"}`))
		case "/ollama/api/delete":
			var body struct {
				Model string `json:"model"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			deleted = append(deleted, body.Model)
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer device.Close()
	base, _ := url.Parse(device.URL)
	bridge := newRouteTestBridge(t, Config{
		DeviceIP: base.Host, OllamaPort: base.Port(),
		OpenWebUIEmail: "owui-test@example.invalid", OpenWebUIPassword: "placeholder-password",
	})
	front := httptest.NewServer(http.HandlerFunc(bridge.handleRouterHFOllamaDelete))
	defer front.Close()

	code, _, stderr := captureCLIOutput(t, func() int {
		return runRemoteCLI(front.URL, "", []string{"hf-del", "hf.co/org/model:Q4_K_M"})
	})
	if code != 0 || len(deleted) != 1 || deleted[0] != "hf.co/org/model:Q4_K_M" {
		t.Fatalf("exit code = %d, deleted = %v, stderr = %q", code, deleted, stderr)
	}
}
