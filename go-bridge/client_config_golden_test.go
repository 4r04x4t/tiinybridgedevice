package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Characterization (golden) test for /router/client-config. The golden files under
// testdata/client_config/ pin status code, Content-Type, Content-Disposition and the full body.
// Regenerate them only on an intentional output change:
//
//	UPDATE_GOLDEN=1 go test -count=1 -run TestRouterClientConfigGolden ./...

const (
	clientConfigGoldenDir   = "testdata/client_config"
	clientConfigGoldenHost  = "192.168.8.1:11435"
	clientConfigGoldenToken = "test-token"
	clientConfigGoldenModel = "local-coder"
)

// clientConfigGoldenClients lists every client name the handler accepts.
// TestClientConfigGoldenCoversAdvertisedClients keeps it in sync with the handler's own list.
var clientConfigGoldenClients = []string{
	"codex", "claude", "opencode", "aider", "cline", "roo", "continue", "zed", "copilot",
	"goose", "gemini-cli", "cursor", "mcp", "tiiny-desktop", "home-assistant", "obsidian", "kali", "blackarch",
}

type clientConfigGoldenCase struct {
	name   string // golden file base name, unique
	bridge string // key into clientConfigGoldenBridges
	method string
	query  string
	body   string
	host   string // Host header; empty means clientConfigGoldenHost
	noHost bool   // send an empty Host header (handler falls back to a local interface address)
	proto  string // X-Forwarded-Proto value
	tls    bool   // mark the request as received over TLS
	noAuth bool   // omit the bearer token even when the bridge requires one
}

type clientConfigGoldenBridge struct {
	bridge *Bridge
	token  string
}

const clientConfigGoldenDeviceModels = `{"data":[` +
	`{"fullname":"test-org/plain-model","type":"Text Generation","status":"downloaded","max_model_len":32768,"thinking":{"supported":false}},` +
	`{"fullname":"test-org/thinking-model","type":"Text Generation","status":"running","context_window":65536,"params":"30B","thinking":{"supported":true,"default_level":"low"}},` +
	`{"name":"test-org/levels-model","type":"Text Generation","status":"downloaded","context_length":16384,"reasoning_levels":["low","high"]}` +
	`]}`

func newClientConfigGoldenDevice(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(clientConfigGoldenDeviceModels))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newClientConfigGoldenBridges builds the fixed configurations the golden cases run against:
//   - plain:  no token, no helper model, no device (profile comes from built-in defaults)
//   - helper: admin token, helper model and explicit token/context guardrails
//   - tokens: scoped client tokens only (no admin token)
//   - device: fake Tiiny device serving a fixed model list, no default model, no listen address
func newClientConfigGoldenBridges(t *testing.T) map[string]clientConfigGoldenBridge {
	t.Helper()
	device := newClientConfigGoldenDevice(t)
	return map[string]clientConfigGoldenBridge{
		"plain": {bridge: newRouteTestBridge(t, Config{
			ListenAddr: "127.0.0.1:18435", DefaultModel: clientConfigGoldenModel,
		})},
		"helper": {token: clientConfigGoldenToken, bridge: newRouteTestBridge(t, Config{
			ListenAddr: "0.0.0.0:18435", DefaultModel: clientConfigGoldenModel, HelperModel: "local-fast",
			BridgeToken: clientConfigGoldenToken, MaxOutputTokens: 2048, MaxContextChars: 64000,
		})},
		"tokens": {token: clientConfigGoldenToken, bridge: newRouteTestBridge(t, Config{
			ListenAddr: "127.0.0.1:18435", DefaultModel: clientConfigGoldenModel,
			ClientTokens: "codex=" + clientConfigGoldenToken,
		})},
		"device": {bridge: newRouteTestBridge(t, Config{
			DeviceIP: strings.TrimPrefix(device.URL, "http://"), Timeout: 2 * time.Second,
		})},
	}
}

// clientConfigMatrixCases covers every client for GET and POST in JSON and raw format (with helper
// model and token) plus GET in both formats on the plain bridge (no helper model, no token).
func clientConfigMatrixCases() []clientConfigGoldenCase {
	var cases []clientConfigGoldenCase
	for _, client := range clientConfigGoldenClients {
		get := "client=" + client + "&model=" + clientConfigGoldenModel
		post := fmt.Sprintf(`{"client":%q,"model":%q}`, client, clientConfigGoldenModel)
		cases = append(cases,
			clientConfigGoldenCase{name: "helper_get_" + client + "_json", bridge: "helper", method: http.MethodGet, query: get},
			clientConfigGoldenCase{name: "helper_get_" + client + "_raw", bridge: "helper", method: http.MethodGet, query: get + "&format=raw"},
			clientConfigGoldenCase{name: "helper_post_" + client + "_json", bridge: "helper", method: http.MethodPost, body: post},
			clientConfigGoldenCase{name: "helper_post_" + client + "_raw", bridge: "helper", method: http.MethodPost, query: "format=raw", body: post},
			clientConfigGoldenCase{name: "plain_get_" + client + "_json", bridge: "plain", method: http.MethodGet, query: get},
			clientConfigGoldenCase{name: "plain_get_" + client + "_raw", bridge: "plain", method: http.MethodGet, query: get + "&format=raw"},
		)
	}
	return cases
}

// clientConfigCodexModeCases covers the codex mode switch (mode is read from the query only).
func clientConfigCodexModeCases() []clientConfigGoldenCase {
	var cases []clientConfigGoldenCase
	modes := map[string]string{"profile": "profile", "default": "default", "upper": "%20PROFILE%20", "bogus": "bogus"}
	for _, label := range []string{"profile", "default", "upper", "bogus"} {
		q := "mode=" + modes[label]
		for _, bridge := range []string{"helper", "plain"} {
			prefix := bridge + "_codex_mode_" + label
			cases = append(cases,
				clientConfigGoldenCase{name: prefix + "_get_json", bridge: bridge, method: http.MethodGet, query: "client=codex&" + q},
				clientConfigGoldenCase{name: prefix + "_get_raw", bridge: bridge, method: http.MethodGet, query: "client=codex&format=raw&" + q},
				clientConfigGoldenCase{name: prefix + "_post_json", bridge: bridge, method: http.MethodPost, query: q, body: `{"client":"codex"}`},
				clientConfigGoldenCase{name: prefix + "_post_raw", bridge: bridge, method: http.MethodPost, query: q + "&format=raw", body: `{"client":"codex"}`},
			)
		}
	}
	return cases
}

const (
	clientConfigAllQueryOverrides = "client=codex&model=custom-model&context_window=50000&auto_compact_limit=30000" +
		"&tool_output_limit=1234&reasoning_effort=low&reasoning_summary=detailed&approval_policy=never" +
		"&sandbox_mode=workspace-write&provider_id=lab&provider_name=Lab%20Provider&env_key=LAB_KEY" +
		"&wire_api=chat&trusted_projects=%2Fsrv%2Fone%2C%20%2Fsrv%2Ftwo%20%2C%2C&include_mcp=false&network_access=false"
	clientConfigAllBodyOverrides = `{"client":"codex","model":"body-model","context_window":40000,` +
		`"auto_compact_token_limit":20000,"tool_output_token_limit":999,"reasoning_effort":"high",` +
		`"reasoning_summary":"auto","approval_policy":"on-request","sandbox_mode":"read-only",` +
		`"provider_id":"bodyprov","provider_name":"Body Provider","env_key":"BODY_KEY","wire_api":"chat",` +
		`"trusted_projects":"/srv/body","include_mcp":false,"network_access":false}`
)

// clientConfigParameterCases covers every accepted parameter, its fallbacks and its precedence.
func clientConfigParameterCases() []clientConfigGoldenCase {
	get, post := http.MethodGet, http.MethodPost
	return []clientConfigGoldenCase{
		{name: "param_no_parameters", bridge: "plain", method: get},
		{name: "param_client_upper_and_spaces", bridge: "plain", method: get, query: "client=%20KALI%20&model=%20spaced-model%20"},
		{name: "param_post_client_upper", bridge: "plain", method: post, body: `{"client":" Claude ","model":" spaced-model "}`},
		{name: "param_query_overrides_json", bridge: "plain", method: get, query: clientConfigAllQueryOverrides},
		{name: "param_query_overrides_raw", bridge: "plain", method: get, query: clientConfigAllQueryOverrides + "&format=raw"},
		{name: "param_query_overrides_profile_raw", bridge: "plain", method: get, query: clientConfigAllQueryOverrides + "&format=raw&mode=profile"},
		{name: "param_body_overrides_json", bridge: "plain", method: post, body: clientConfigAllBodyOverrides},
		{name: "param_body_overrides_raw", bridge: "plain", method: post, query: "format=raw", body: clientConfigAllBodyOverrides},
		{name: "param_body_wins_over_query", bridge: "plain", method: post, query: clientConfigAllQueryOverrides + "&format=raw", body: clientConfigAllBodyOverrides},
		{name: "param_body_bools_true_win", bridge: "plain", method: post, query: "include_mcp=false&network_access=false&format=raw", body: `{"include_mcp":true,"network_access":true}`},
		{name: "param_post_query_fallback", bridge: "plain", method: post, query: clientConfigAllQueryOverrides + "&format=raw", body: `{}`},
		{name: "param_post_invalid_json", bridge: "plain", method: post, query: "client=aider&model=query-model&format=raw", body: `{not json`},
		{name: "param_post_empty_body", bridge: "plain", method: post},
		{name: "param_post_mode_and_format_in_body_ignored", bridge: "plain", method: post, body: `{"client":"codex","mode":"profile","format":"raw"}`},
		{name: "param_invalid_ints", bridge: "plain", method: get, query: "client=codex&context_window=abc&auto_compact_limit=0&tool_output_limit=-5&format=raw"},
		{name: "param_int_with_trailing_text", bridge: "plain", method: get, query: "client=codex&context_window=4096abc&format=raw"},
		{name: "param_context_window_scales_auto_compact", bridge: "plain", method: get, query: "client=codex&context_window=1000"},
		{name: "param_bool_not_exactly_false", bridge: "plain", method: get, query: "client=codex&include_mcp=FALSE&network_access=0&format=raw"},
		{name: "param_format_upper_is_json", bridge: "plain", method: get, query: "client=mcp&format=RAW"},
		{name: "param_env_key_empty_with_token", bridge: "helper", method: get, query: "client=codex&env_key=&format=raw"},
		{name: "param_env_key_claude", bridge: "plain", method: get, query: "client=claude&env_key=LAB_KEY&format=raw"},
		{name: "param_env_key_opencode", bridge: "plain", method: get, query: "client=opencode&env_key=LAB_KEY&provider_id=lab&provider_name=Lab&format=raw"},
		{name: "param_hf_model_codex", bridge: "plain", method: get, query: "client=codex&model=hf.co%2Ftest-org%2Ftest-model-GGUF%3AQ4_K_M&format=raw"},
		{name: "param_hf_model_opencode", bridge: "plain", method: get, query: "client=opencode&model=hf.co%2Ftest-org%2Ftest-model-GGUF%3AQ4_K_M"},
		{name: "param_html_chars_in_model", bridge: "plain", method: get, query: "client=cursor&model=a%3Cb%3E%26c"},
		{name: "param_client_tokens_env_key", bridge: "tokens", method: get, query: "client=codex&format=raw"},
	}
}

// clientConfigOriginCases covers how scheme and host of the advertised base URL are derived.
func clientConfigOriginCases() []clientConfigGoldenCase {
	get := http.MethodGet
	return []clientConfigGoldenCase{
		{name: "origin_forwarded_https", bridge: "plain", method: get, query: "client=codex&format=raw", proto: "https"},
		{name: "origin_forwarded_https_upper", bridge: "plain", method: get, query: "client=mcp", proto: "HTTPS"},
		{name: "origin_forwarded_http", bridge: "plain", method: get, query: "client=mcp", proto: "http"},
		{name: "origin_tls", bridge: "plain", method: get, query: "client=claude", tls: true},
		{name: "origin_host_without_port", bridge: "plain", method: get, query: "client=tiiny-desktop&format=raw", host: "bridge.test"},
		{name: "origin_host_ipv6", bridge: "plain", method: get, query: "client=tiiny-desktop&format=raw", host: "[fd00::1]:11435"},
		{name: "origin_no_host_codex", bridge: "plain", method: get, query: "client=codex", noHost: true},
		{name: "origin_no_host_tiiny_desktop", bridge: "plain", method: get, query: "client=tiiny-desktop&format=raw", noHost: true},
		{name: "origin_no_host_no_listen_addr", bridge: "device", method: get, query: "client=mcp&format=raw", noHost: true},
	}
}

// clientConfigDeviceCases covers model metadata taken from the (fake) Tiiny device.
func clientConfigDeviceCases() []clientConfigGoldenCase {
	get, post := http.MethodGet, http.MethodPost
	return []clientConfigGoldenCase{
		{name: "device_auto_model_codex_json", bridge: "device", method: get, query: "client=codex"},
		{name: "device_auto_model_codex_raw", bridge: "device", method: get, query: "client=codex&format=raw"},
		{name: "device_auto_model_claude", bridge: "device", method: get, query: "client=claude"},
		{name: "device_exact_model_codex", bridge: "device", method: get, query: "client=codex&model=test-org%2Fplain-model"},
		{name: "device_exact_model_zed", bridge: "device", method: get, query: "client=zed&model=test-org%2Fplain-model&format=raw"},
		{name: "device_levels_model_opencode", bridge: "device", method: post, body: `{"client":"opencode","model":"test-org/levels-model"}`},
		{name: "device_unknown_model", bridge: "device", method: get, query: "client=codex&model=not-on-device"},
	}
}

// clientConfigErrorCases covers unknown clients and methods other than GET and POST.
func clientConfigErrorCases() []clientConfigGoldenCase {
	return []clientConfigGoldenCase{
		{name: "error_unknown_client_get", bridge: "plain", method: http.MethodGet, query: "client=nope"},
		{name: "error_unknown_client_get_raw", bridge: "plain", method: http.MethodGet, query: "client=nope&format=raw"},
		{name: "error_unknown_client_post", bridge: "helper", method: http.MethodPost, body: `{"client":"nope"}`},
		{name: "error_method_put", bridge: "plain", method: http.MethodPut, query: "client=codex", body: `{"client":"codex"}`},
		{name: "error_method_delete", bridge: "plain", method: http.MethodDelete, query: "client=codex"},
		{name: "error_method_patch", bridge: "helper", method: http.MethodPatch, query: "client=codex&format=raw"},
		{name: "error_method_head", bridge: "plain", method: http.MethodHead, query: "client=codex"},
		{name: "error_missing_token", bridge: "helper", method: http.MethodGet, query: "client=codex", noAuth: true},
	}
}

func clientConfigGoldenCases() []clientConfigGoldenCase {
	var cases []clientConfigGoldenCase
	for _, group := range [][]clientConfigGoldenCase{
		clientConfigMatrixCases(), clientConfigCodexModeCases(), clientConfigParameterCases(),
		clientConfigOriginCases(), clientConfigDeviceCases(), clientConfigErrorCases(),
	} {
		cases = append(cases, group...)
	}
	return cases
}

func newClientConfigGoldenRequest(tc clientConfigGoldenCase, token string) *http.Request {
	target := "/router/client-config"
	if tc.query != "" {
		target += "?" + tc.query
	}
	req := httptest.NewRequest(tc.method, target, strings.NewReader(tc.body))
	req.Host = clientConfigGoldenHost
	if tc.host != "" || tc.noHost {
		req.Host = tc.host
	}
	if token != "" && !tc.noAuth {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tc.proto != "" {
		req.Header.Set("X-Forwarded-Proto", tc.proto)
	}
	if tc.tls {
		req.TLS = &tls.ConnectionState{}
	}
	return req
}

// normalizeClientConfigLocalHost replaces the only host-dependent part of the output. When the
// request has no Host header the handler advertises the first non-loopback IPv4 address of the
// machine (or 127.0.0.1) plus the listen port, which differs per machine and container, so the
// golden files store the placeholder LOCAL-ADDR instead. Nothing in the output is time-dependent.
func normalizeClientConfigLocalHost(snapshot, listenAddr string) string {
	_, port, _ := net.SplitHostPort(listenAddr)
	if port == "" {
		port = "11435"
	}
	local := "127.0.0.1"
	for _, ip := range localCertIPs() {
		if !ip.IsLoopback() {
			local = ip.String()
			break
		}
	}
	snapshot = strings.ReplaceAll(snapshot, net.JoinHostPort(local, port), "LOCAL-ADDR:"+port)
	return strings.ReplaceAll(snapshot, "--device-ip "+local+" ", "--device-ip LOCAL-ADDR ")
}

func clientConfigGoldenSnapshot(tc clientConfigGoldenCase, gb clientConfigGoldenBridge) string {
	rec := httptest.NewRecorder()
	gb.bridge.ServeHTTP(rec, newClientConfigGoldenRequest(tc, gb.token))
	snapshot := fmt.Sprintf("status: %d\ncontent-type: %q\ncontent-disposition: %q\n\n%s",
		rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"), rec.Body.String())
	if tc.noHost {
		snapshot = normalizeClientConfigLocalHost(snapshot, gb.bridge.cfg.ListenAddr)
	}
	return snapshot
}

func checkClientConfigGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(clientConfigGoldenDir, name+".golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(clientConfigGoldenDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden file (create it with UPDATE_GOLDEN=1): %v", err)
	}
	if string(want) != got {
		t.Errorf("golden mismatch for %s\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
	}
}

func TestRouterClientConfigGolden(t *testing.T) {
	bridges := newClientConfigGoldenBridges(t)
	seen := map[string]bool{}
	for _, tc := range clientConfigGoldenCases() {
		if seen[tc.name] {
			t.Fatalf("duplicate golden case name %q", tc.name)
		}
		seen[tc.name] = true
		gb, ok := bridges[tc.bridge]
		if !ok {
			t.Fatalf("case %q uses unknown bridge %q", tc.name, tc.bridge)
		}
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			checkClientConfigGolden(t, tc.name, clientConfigGoldenSnapshot(tc, gb))
		})
	}
	assertNoStaleClientConfigGolden(t, seen)
}

// assertNoStaleClientConfigGolden fails when a golden file no longer belongs to any case.
func assertNoStaleClientConfigGolden(t *testing.T, seen map[string]bool) {
	t.Helper()
	entries, err := os.ReadDir(clientConfigGoldenDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := strings.TrimSuffix(e.Name(), ".golden"); !seen[name] {
			t.Errorf("stale golden file %s", filepath.Join(clientConfigGoldenDir, e.Name()))
		}
	}
	if len(entries) != len(seen) {
		t.Errorf("golden files = %d, cases = %d", len(entries), len(seen))
	}
}

// TestClientConfigGoldenCoversAdvertisedClients compares the test's client list with the list the
// handler itself advertises in its unsupported-client error, so a new client cannot be added
// without golden coverage.
func TestClientConfigGoldenCoversAdvertisedClients(t *testing.T) {
	b := newRouteTestBridge(t, Config{DefaultModel: clientConfigGoldenModel})
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/router/client-config?client=nope", nil))
	body := rec.Body.String()
	start, end := strings.Index(body, "(use "), strings.LastIndex(body, ")")
	if rec.Code != http.StatusBadRequest || start < 0 || end < start {
		t.Fatalf("unexpected unsupported-client response: %d %s", rec.Code, body)
	}
	advertised := strings.Split(body[start+len("(use "):end], "|")
	covered := append([]string(nil), clientConfigGoldenClients...)
	sort.Strings(advertised)
	sort.Strings(covered)
	if strings.Join(advertised, ",") != strings.Join(covered, ",") {
		t.Fatalf("client lists differ:\nadvertised: %v\ncovered:    %v", advertised, covered)
	}
}
