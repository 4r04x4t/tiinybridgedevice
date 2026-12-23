package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const (
	tgTestChat = int64(900002)
	// tgTestDevice is the configured device address; tgTestOpenAI is the
	// host of the OpenAI-compatible upstream (newRouteTestBridge's default).
	tgTestDevice = "127.0.0.1:9"
	tgTestOpenAI = "127.0.0.1:1"
)

// tgRunningModels is the device's list of loaded models: model-a is running,
// so a chat does not have to start it first.
const tgRunningModels = `{"data":[{"fullname":"model-a","status":"running"}]}`

// tgCommandFake answers every outbound request of a bridge under test and
// records it, so a command test can assert what the bot sent to Telegram and
// which request it made to the bridge's own HTTP API or to the device.
type tgCommandFake struct {
	mu    sync.Mutex
	sent  []string
	calls []string
}

// served is the body the fake returns for a bridge or device request; it
// names the request, so a reply built from it proves which call produced it.
func served(method, path string) string {
	return fmt.Sprintf(`{"served":"%s %s"}`, method, path)
}

func (f *tgCommandFake) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(req.Body, 1<<20))
	}
	reply := f.record(req, strings.TrimSpace(string(body)))
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(reply)),
		Request:    req,
	}, nil
}

func (f *tgCommandFake) record(req *http.Request, body string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.URL.Host == "api.telegram.org" {
		f.sent = append(f.sent, describeTelegramCall(req.URL.Path, body))
		return `{"ok":true,"result":{"message_id":7}}`
	}
	target := "device " + req.Method + " " + req.Host + req.URL.RequestURI()
	if req.URL.Host == "127.0.0.1:11435" {
		target = "bridge " + req.Method + " " + req.URL.RequestURI()
	}
	if body != "" {
		target += " " + body
	}
	f.calls = append(f.calls, target)
	switch req.URL.Path {
	case "/v1/models":
		return `{"object":"list","data":[{"id":"model-a","object":"model"}]}`
	case "/api/v1/models":
		return `{"data":[{"id":"model-a","type":"Text Generation"}]}`
	case "/api/v1/models/running":
		return tgRunningModels
	case "/v1/chat/completions":
		return `{"choices":[{"message":{"role":"assistant","content":"model answer"}}]}`
	}
	return served(req.Method, req.URL.Path)
}

// describeTelegramCall renders a Bot API call as
// "<method>[+keyboard] chat=<id>: <text>".
func describeTelegramCall(path, body string) string {
	var payload struct {
		ChatID      int64           `json:"chat_id"`
		Text        string          `json:"text"`
		ReplyMarkup json.RawMessage `json:"reply_markup"`
	}
	_ = json.Unmarshal([]byte(body), &payload)
	method := path[strings.LastIndex(path, "/")+1:]
	if len(payload.ReplyMarkup) > 0 {
		method += "+keyboard"
	}
	return fmt.Sprintf("%s chat=%d: %s", method, payload.ChatID, payload.Text)
}

// Take returns what was recorded since the last call.
func (f *tgCommandFake) Take() (sent, calls []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent, calls = f.sent, f.calls
	f.sent, f.calls = nil, nil
	return sent, calls
}

// newTGCommandBridge builds a bridge with a configured bot whose only allowed
// user (and therefore admin) is tgTestChat, wired to a recording fake.
func newTGCommandBridge(t *testing.T) (*Bridge, *tgCommandFake, *http.Client) {
	t.Helper()
	fake := &tgCommandFake{}
	bridge := newRouteTestBridge(t, Config{
		TGToken:        "test-bot-token",
		TGAllowedUsers: fmt.Sprint(tgTestChat),
		DeviceIP:       tgTestDevice,
	})
	client := &http.Client{Transport: fake}
	bridge.httpClient = client
	// The bot calls the bridge's own API in process. Send those calls to the
	// fake too, so the tests see them and no real admin handler runs.
	previousLocal := tgServeLocalOverride
	tgServeLocalOverride = func(_ *Bridge, w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
		}
		r.URL.Host = "127.0.0.1:11435"
		_, _ = io.WriteString(w, fake.record(r, strings.TrimSpace(string(body))))
	}
	t.Cleanup(func() {
		tgServeLocalOverride = previousLocal
		tgConvMu.Lock()
		delete(tgConvStore, tgTestChat)
		tgConvMu.Unlock()
	})
	return bridge, fake, client
}

// assertCalls compares recorded requests with the expected ones. An expected
// entry is a prefix, so a long generated body does not have to be spelled out.
func assertCalls(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Fatalf("request %d = %q, want prefix %q", i, got[i], want[i])
		}
	}
}

func assertContainsAll(t *testing.T, what, text string, fragments []string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Fatalf("%s lacks %q: %q", what, fragment, text)
		}
	}
}

// tgReplyCase is one command handled by a function that returns the reply.
type tgReplyCase struct {
	command string
	// reply is the exact reply; replyHas lists fragments instead when the
	// reply is long or re-formatted.
	reply    string
	replyHas []string
	calls    []string
	// wantModel and wantSystem are checked against the chat state when set.
	wantModel  string
	wantSystem string
}

func bridgeCall(method, target string) string { return "bridge " + method + " " + target }

func deviceCall(method, host, target string) string {
	return "device " + method + " " + host + target
}

func TestTGExtendedCommandMatrix(t *testing.T) {
	bridge, fake, client := newTGCommandBridge(t)
	const usageBenchmark = "Usage: /benchmark <smoke|multilingual|coding|reasoning> <model1,model2>"
	cases := []tgReplyCase{
		{command: "/new", reply: "Conversation history cleared."},
		{command: "/system Be concise", reply: "System prompt updated for this chat.", wantSystem: "Be concise"},
		{command: "/model local-model", reply: "Chat model set to: local-model", wantModel: "local-model", wantSystem: "Be concise"},
		{command: "/agent name", reply: "Usage: /agent <name> <task>"},
		{command: "/regenerate", reply: "Nothing to regenerate yet."},
		{command: "/whoami", reply: fmt.Sprintf("chat_id=%d", tgTestChat)},
		{command: "/errors", reply: served("GET", "/router/logs"),
			calls: []string{bridgeCall("GET", "/router/logs?level=error&format=text&limit=25")}},
		{command: "/logs timeout", reply: served("GET", "/router/logs"),
			calls: []string{bridgeCall("GET", "/router/logs?filter=timeout&format=text&limit=30")}},
		{command: "/report", reply: served("GET", "/router/logs/report"),
			calls: []string{bridgeCall("GET", "/router/logs/report")}},
		{command: "/benchmark smoke model-a,model-b", reply: served("POST", "/router/modeltest"),
			calls: []string{bridgeCall("POST", `/router/modeltest {"models":["model-a","model-b"],"suite":"smoke"}`)}},
		{command: "/testmodel model-a", reply: served("POST", "/router/modeltest"),
			calls: []string{bridgeCall("POST", `/router/modeltest {"models":["model-a"],"suite":"smoke"}`)}},
		{command: "/research local systems", reply: served("POST", "/router/research"),
			calls: []string{bridgeCall("POST", `/router/research {"query":"local systems"}`)}},
		{command: "/preset list", reply: served("GET", "/router/presets"), calls: []string{bridgeCall("GET", "/router/presets")}},
		{command: "/presets", reply: served("GET", "/router/presets"), calls: []string{bridgeCall("GET", "/router/presets")}},
		{command: "/preset use missing", reply: "Unknown preset: missing", wantModel: "local-model", wantSystem: "Be concise"},
		{command: "/preset use coder", reply: "Applied preset: coder"},
		{command: "/benchmark smoke", reply: usageBenchmark},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.command, " ", "_"), func(t *testing.T) {
			reply, handled := bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, tc.command)
			sent, calls := fake.Take()
			if !handled {
				t.Fatalf("command was not handled")
			}
			assertTGReply(t, tc, reply)
			assertCalls(t, calls, tc.calls)
			if len(sent) != 0 {
				t.Fatalf("the handler sent Telegram messages itself: %q", sent)
			}
			assertTGChatState(t, tc)
		})
	}
	if reply, handled := bridge.handleTGExtendedCommand(context.Background(), client, tgTestChat, "/not-a-command"); handled || reply != "" {
		t.Fatalf("unknown command = %q, handled=%v", reply, handled)
	}
}

func assertTGReply(t *testing.T, tc tgReplyCase, reply string) {
	t.Helper()
	if len(tc.replyHas) > 0 {
		assertContainsAll(t, "reply", reply, tc.replyHas)
		return
	}
	if reply != tc.reply {
		t.Fatalf("reply = %q, want %q", reply, tc.reply)
	}
}

func assertTGChatState(t *testing.T, tc tgReplyCase) {
	t.Helper()
	state := getOrCreateTGChatState(tgTestChat)
	tgConvMu.Lock()
	model, system := state.Model, state.SystemPrompt
	tgConvMu.Unlock()
	if tc.wantModel != "" && model != tc.wantModel {
		t.Fatalf("chat model = %q, want %q", model, tc.wantModel)
	}
	if tc.wantSystem != "" && system != tc.wantSystem {
		t.Fatalf("chat system prompt = %q, want %q", system, tc.wantSystem)
	}
}

func tgAdminCommandCases() []tgReplyCase {
	deviceGet := func(command, path string) tgReplyCase {
		return tgReplyCase{command: command, reply: "HTTP 200\n" + served("GET", path), calls: []string{deviceCall("GET", tgTestDevice, path)}}
	}
	devicePost := func(command, host, path, body string) tgReplyCase {
		return tgReplyCase{command: command, reply: "HTTP 200\n" + served("POST", path), calls: []string{deviceCall("POST", host, path+" "+body)}}
	}
	bridgeGet := func(command, target string) tgReplyCase {
		path := strings.SplitN(target, "?", 2)[0]
		return tgReplyCase{command: command, reply: served("GET", path), calls: []string{bridgeCall("GET", target)}}
	}
	bridgeSend := func(command, method, path, body string) tgReplyCase {
		return tgReplyCase{command: command, reply: served(method, path), calls: []string{bridgeCall(method, path+" "+body)}}
	}
	const wifiHost, vaultHost = "wifi.api.tiiny", "kb.tiiny.local"
	return []tgReplyCase{
		{command: "/about", replyHas: []string{"tiiny-bridge " + bridgeVersion, projectRepoURL, donationAddresses[0].Address}},
		{command: "/donate", replyHas: []string{"tiiny-bridge " + bridgeVersion, donationAddresses[0].Address}},
		{command: "/health", reply: "usb=false (" + tgTestDevice + ") wifi=false token=false npu_busy=false idle_unload=0m offline=false dyndns="},
		bridgeGet("/selftest", "/router/selftest"),
		{command: "/logs", replyHas: []string{"telegram matrix log line"}},
		bridgeGet("/disconnects", "/router/logs?filter=disconnect&format=text&limit=30"),
		bridgeGet("/router", "/router/info"),
		deviceGet("/npu", "/api/v1/npu/status"),
		deviceGet("/sysstatus", "/api/v1/sys/status"),
		bridgeGet("/hf_models", "/router/hf/ollama/models"),
		bridgeSend("/hf_del hf.co/org/model:tag", "DELETE", "/router/hf/ollama/delete", `{"model":"hf.co/org/model:tag"}`),
		bridgeSend("/hf_ask hf.co/org/model explain this", "POST", "/router/hf/ollama/chat",
			`{"messages":[{"content":"explain this","role":"user"}],"model":"hf.co/org/model","stream":false}`),
		{command: "/hf_ask hf.co/org/model", reply: "Usage: /hf_ask <hf.co/model> <prompt>"},
		{command: "/client_config codex local-model",
			replyHas: []string{`"served": "GET /router/client-config"`, "secrets are omitted"},
			calls:    []string{bridgeCall("GET", "/router/client-config?client=codex&model=local-model")}},
		deviceGet("/power", "/api/v1/sys/ac_power/"),
		devicePost("/power on", tgTestDevice, "/api/v1/sys/ac_power/", `{"ac_power":true,"enabled":true}`),
		devicePost("/power off", tgTestDevice, "/api/v1/sys/ac_power/", `{"ac_power":false,"enabled":false}`),
		{command: "/running", reply: "HTTP 200\n" + tgRunningModels, calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/models/running")}},
		{command: "/sysinfo", reply: "HTTP 200\n" + served("GET", "/api/v1/sys/storage") + "\nHTTP 200\n" + served("GET", "/api/v1/sys/performance"),
			calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/sys/storage"), deviceCall("GET", tgTestDevice, "/api/v1/sys/performance")}},
		{command: "/apps", reply: "HTTP 200\n" + served("GET", "/api/v1/apps") + "\nHTTP 200\n" + served("GET", "/api/v1/webapp/running"),
			calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/apps"), deviceCall("GET", tgTestDevice, "/api/v1/webapp/running")}},
		devicePost("/webapp_start app", tgTestDevice, "/api/v1/webapp/start", `{"app_container_name":"app"}`),
		devicePost("/webapp_stop app", tgTestDevice, "/api/v1/webapp/stop", `{"app_container_name":"app"}`),
		devicePost("/tiiny_reboot", tgTestDevice, "/api/v1/sys/reboot/", `{}`),
		devicePost("/tiiny_shutdown", tgTestDevice, "/api/v1/sys/shutdown/", `{}`),
		{command: "/autostart", reply: "Pinned model: "},
		{command: "/vault_files", reply: "HTTP 200\n" + served("GET", "/kb/sources/files"), calls: []string{deviceCall("GET", vaultHost, "/kb/sources/files")}},
		{command: "/embed hello", reply: "No embedding model installed on Tiiny.", calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/models")}},
		{command: "/wifi_status", reply: "HTTP 200\n" + served("GET", "/api/v1/sys/wifi/connection_status"),
			calls: []string{deviceCall("GET", wifiHost, "/api/v1/sys/wifi/connection_status")}},
		{command: "/wifi_scan", reply: "HTTP 200\n" + served("GET", "/api/v1/sys/wifi/wifi_list"),
			calls: []string{deviceCall("GET", wifiHost, "/api/v1/sys/wifi/wifi_list")}},
		devicePost("/wifi_connect lab|test-password", wifiHost, "/api/v1/sys/wifi/wifi_connect", `{"password":"test-password","wifi_name":"lab"}`),
		{command: "/wifi_connect lab", reply: "Usage: /wifi_connect <ssid>|<password>"},
		bridgeGet("/router_wifi status", "/router/wifi"),
		bridgeSend("/router_wifi on", "POST", "/router/wifi", `{"enabled":true}`),
		bridgeSend("/router_wifi off", "POST", "/router/wifi", `{"enabled":false}`),
		bridgeGet("/vpn", "/router/vpn"),
		bridgeSend("/wg_setup", "POST", "/router/vpn", `{"action":"setup_server","address":"10.66.66.1/24","listen_port":51820}`),
		{command: "/wg_peer laptop " + testWGPublicKey, replyHas: []string{`"served": "POST /router/vpn"`},
			calls: []string{bridgeCall("POST", `/router/vpn {"action":"add_peer","client_pubkey":"`+testWGPublicKey+`","omit_qr":true,"peer_name":"laptop"}`)}},
		{command: "/wg_peer laptop", replyHas: []string{"WebUI", "/wg_peer [name]"}},
		bridgeSend("/dyndns duckdns example.invalid token", "POST", "/router/dyndns", `{"domain":"example.invalid","provider":"duckdns","token":"token"}`),
		bridgeSend("/dyndns off example.invalid token", "POST", "/router/dyndns", `{"domain":"example.invalid","provider":"","token":"token"}`),
		{command: "/dyndns too-short", reply: "Usage: /dyndns <duckdns|dynv6|off> <domain> <token>"},
		bridgeGet("/settings", "/router/settings"),
		{command: "/set unknown value", reply: "Unknown setting: unknown"},
	}
}

func TestTGAdminCommandMatrix(t *testing.T) {
	bridge, fake, _ := newTGCommandBridge(t)
	commands := captureSystemCommands(t)
	globalLogBuf.Clear()
	t.Cleanup(globalLogBuf.Clear)
	_, _ = globalLogBuf.Write([]byte("telegram matrix log line\n"))

	for _, tc := range tgAdminCommandCases() {
		t.Run(strings.ReplaceAll(tc.command, " ", "_"), func(t *testing.T) {
			reply, handled := bridge.handleTGAdminCommand(context.Background(), tc.command)
			sent, calls := fake.Take()
			if !handled {
				t.Fatalf("command was not handled")
			}
			assertTGReply(t, tc, reply)
			assertCalls(t, calls, tc.calls)
			if len(sent) != 0 {
				t.Fatalf("the handler sent Telegram messages itself: %q", sent)
			}
			// Admin commands reach the router through its HTTP API, where
			// the admin gate applies; none may start a host program directly.
			if ran := commands.Calls(); len(ran) != 0 {
				t.Fatalf("command started host programs directly: %q", ran)
			}
		})
	}
	if reply, handled := bridge.handleTGAdminCommand(context.Background(), "/not-a-command"); handled || reply != "" {
		t.Fatalf("unknown command = %q, handled=%v", reply, handled)
	}
}

// tgMessageCase is one incoming message and the single Bot API call plus the
// bridge and device requests it must cause.
type tgMessageCase struct {
	name     string
	text     string
	chat     int64
	sender   int64
	send     string
	textHas  []string
	calls    []string
	knownBug string
}

func tgMessageCases() []tgMessageCase {
	const plain, keyboard = "sendMessage", "sendMessage+keyboard"
	modelList := deviceCall("GET", tgTestOpenAI, "/v1/models")
	return []tgMessageCase{
		{text: "/menu", send: keyboard, textHas: []string{"Tiiny Bridge Menu"}},
		{text: "/help", send: plain, textHas: []string{"Tiiny Bridge Bot Commands", "/status", "/models"}},
		{text: "/status", send: plain, textHas: []string{"reachable (HTTP 200)", "NPU status: " + served("GET", "/api/v1/npu/status")},
			calls: []string{modelList, deviceCall("GET", tgTestDevice, "/api/v1/npu/status")}},
		{text: "/models", send: plain, textHas: []string{"- model-a"}, calls: []string{deviceCall("GET", tgTestDevice, "/api/v1/models")}},
		{text: "/usage", send: plain, textHas: []string{"Token usage:", "- requests: 0", "- total_tokens: 0"}},
		{text: "/route", send: plain, textHas: []string{"Route: local"}},
		// Destructive commands only ask for confirmation; nothing may reach
		// the device before the button is pressed.
		{text: "/unload_all", send: keyboard, textHas: []string{"Confirm action: /unload_all"}},
		{text: "/tiiny_reboot", send: keyboard, textHas: []string{"Confirm action: /tiiny_reboot"}},
		{text: "/interrupt", send: plain, textHas: []string{"interrupt_all -> HTTP 200", served("POST", "/api/v1/models/interrupt_all")},
			calls: []string{deviceCall("POST", tgTestDevice, "/api/v1/models/interrupt_all {}")}},
		{text: "/vault question", send: plain, textHas: []string{served("GET", "/kb/query")},
			calls: []string{deviceCall("GET", "kb.tiiny.local", "/kb/query?question=question")}},
		{text: "/unknown", send: plain, textHas: []string{"Unknown command. Send /help or /menu"}},
		{text: "/errors", send: plain, textHas: []string{served("GET", "/router/logs")},
			calls: []string{bridgeCall("GET", "/router/logs?level=error&format=text&limit=25")}},
		{text: "plain message", send: plain, textHas: []string{"model answer"},
			calls: []string{modelList, deviceCall("GET", tgTestDevice, "/api/v1/models/running"), deviceCall("POST", tgTestOpenAI, "/v1/chat/completions ")}},
		// Admin commands are refused outside the admin's private chat and
		// for users who are not allowed at all, without touching anything.
		{name: "admin command in a group", text: "/logs", chat: -100200300, sender: tgTestChat, send: plain,
			textHas: []string{"only for bot admins"}},
		{name: "admin command from a stranger", text: "/tiiny_shutdown", chat: 900777, sender: 900777, send: plain,
			textHas: []string{"only for bot admins"}},
	}
}

func TestTGMessageDispatchMatrix(t *testing.T) {
	bridge, fake, client := newTGCommandBridge(t)
	commands := captureSystemCommands(t)
	for _, tc := range tgMessageCases() {
		if tc.name == "" {
			tc.name = tc.text
		}
		if tc.chat == 0 {
			tc.chat, tc.sender = tgTestChat, tgTestChat
		}
		t.Run(strings.ReplaceAll(tc.name, " ", "_"), func(t *testing.T) {
			bridge.handleTGMessage(context.Background(), client, &tgMessage{
				MessageID: 1,
				Chat:      tgChat{ID: tc.chat},
				From:      &tgUser{ID: tc.sender},
				Text:      tc.text,
			})
			sent, calls := fake.Take()
			if tc.knownBug != "" {
				t.Skip("known defect: " + tc.knownBug)
			}
			if len(sent) != 1 {
				t.Fatalf("bot sent %d messages, want 1: %q", len(sent), sent)
			}
			prefix := fmt.Sprintf("%s chat=%d: ", tc.send, tc.chat)
			if !strings.HasPrefix(sent[0], prefix) {
				t.Fatalf("bot call = %q, want prefix %q", sent[0], prefix)
			}
			assertContainsAll(t, "message", sent[0], tc.textHas)
			assertCalls(t, calls, tc.calls)
			if ran := commands.Calls(); len(ran) != 0 {
				t.Fatalf("message started host programs: %q", ran)
			}
		})
	}
}
