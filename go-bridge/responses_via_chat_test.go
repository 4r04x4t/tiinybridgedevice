package main

// Characterization tests for the Responses-to-chat translation served by
// handleResponsesViaChat (ResponsesMode "translate"). Each case pins the
// chat-completions request the upstream receives and the status, headers and
// body the client gets back, so the handler can be restructured safely.
//
// Normalisation applied to client bodies before comparing:
//   - generated ids (resp_/msg_/fc_/call_ followed by 24 hex digits) become
//     "<prefix>_GEN<n>", numbered per prefix in order of first appearance, so
//     reuse of one id across fields and SSE events stays pinned;
//   - "created_at" becomes 0 (after checking it is a current Unix time);
//   - the httptest upstream address becomes "UPSTREAM".
//
// Client bodies are compared byte for byte after normalisation. Expected JSON
// literals are re-encoded with sorted keys first, so their key order and
// whitespace are free. Upstream requests are compared as decoded values.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	rvcDeviceToken = "test-token"
	rvcChatPath    = "/v1/chat/completions"
	// rvcNoEgress marks an upstream request that must carry no X-EGRESS header.
	// The default route mode is "local", which forces "X-EGRESS: local".
	rvcNoEgress = "<absent>"
	// rvcEscapedLT is "<" as encoding/json writes it inside a string.
	rvcEscapedLT = "\\" + "u003c"
)

// --- upstream double --------------------------------------------------------

type rvcReply struct {
	status int // 0 means 200
	header map[string]string
	body   string
}

type rvcSeen struct {
	method string
	path   string
	host   string
	header http.Header
	body   []byte
}

// rvcUpstream records every chat-completions request and answers with the
// canned replies in order; the last reply repeats.
type rvcUpstream struct {
	t       *testing.T
	mu      sync.Mutex
	seen    []rvcSeen
	replies []rvcReply
	// side serves non-chat device paths (login, running models) when set.
	side   func(w http.ResponseWriter, r *http.Request) bool
	server *httptest.Server
}

func newRVCUpstream(t *testing.T, replies ...rvcReply) *rvcUpstream {
	t.Helper()
	up := &rvcUpstream{t: t, replies: replies}
	up.server = httptest.NewServer(http.HandlerFunc(up.serve))
	t.Cleanup(up.server.Close)
	return up
}

func (up *rvcUpstream) addr() string {
	return up.server.Listener.Addr().String()
}

func (up *rvcUpstream) serve(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		if up.side == nil || !up.side(w, r) {
			up.t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
		return
	}
	raw, _ := io.ReadAll(r.Body)
	up.mu.Lock()
	index := len(up.seen)
	up.seen = append(up.seen, rvcSeen{r.Method, r.URL.Path, r.Host, r.Header.Clone(), raw})
	up.mu.Unlock()
	if len(up.replies) == 0 {
		up.t.Errorf("upstream was called but the case has no canned reply")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if index >= len(up.replies) {
		index = len(up.replies) - 1
	}
	writeRVCReply(w, up.replies[index])
}

func writeRVCReply(w http.ResponseWriter, reply rvcReply) {
	w.Header().Set("Content-Type", "application/json")
	for name, value := range reply.header {
		w.Header().Set(name, value)
	}
	status := reply.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, reply.body)
}

func (up *rvcUpstream) requests() []rvcSeen {
	up.mu.Lock()
	defer up.mu.Unlock()
	return append([]rvcSeen(nil), up.seen...)
}

// --- bridge and request helpers ---------------------------------------------

func newRVCBridge(t *testing.T, up *rvcUpstream, cfg Config) *Bridge {
	t.Helper()
	cfg.ResponsesMode = "translate"
	cfg.OpenAIUpstream = up.server.URL + "/v1"
	return newRouteTestBridge(t, cfg)
}

func rvcRequest(body string, header map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	for name, value := range header {
		req.Header.Set(name, value)
	}
	return req
}

func rvcServe(bridge *Bridge, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	bridge.ServeHTTP(rec, req)
	return rec
}

func rvcSSEBody(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// --- normalisation and JSON helpers -----------------------------------------

var (
	rvcGeneratedID = regexp.MustCompile(`(resp|msg|fc|call)_[0-9a-f]{24}`)
	rvcCreatedAt   = regexp.MustCompile(`"created_at":([0-9]+)`)
)

func rvcNormalise(body, upstreamAddr string) string {
	aliases := map[string]string{}
	counts := map[string]int{}
	body = rvcGeneratedID.ReplaceAllStringFunc(body, func(id string) string {
		if alias, ok := aliases[id]; ok {
			return alias
		}
		prefix := id[:strings.IndexByte(id, '_')]
		counts[prefix]++
		aliases[id] = fmt.Sprintf("%s_GEN%d", prefix, counts[prefix])
		return aliases[id]
	})
	body = rvcCreatedAt.ReplaceAllString(body, `"created_at":0`)
	return strings.ReplaceAll(body, upstreamAddr, "UPSTREAM")
}

func rvcDecode(t *testing.T, label, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("%s is not valid JSON: %v\n%s", label, err, raw)
	}
	return value
}

// rvcCanonical re-encodes a JSON literal the way encoding/json writes a
// map[string]any: sorted keys, no insignificant whitespace, HTML escaping.
func rvcCanonical(t *testing.T, raw string) string {
	t.Helper()
	out, err := json.Marshal(rvcDecode(t, "expected JSON", raw))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// --- expectations -----------------------------------------------------------

type rvcWantUpstream struct {
	bodies []string // expected chat-completions requests, in order
	path   string   // default rvcChatPath
	auth   string   // expected Authorization on every request
	auths  []string // per-request Authorization; overrides auth
	egress string   // expected X-EGRESS; "" means "local", see rvcNoEgress
}

func (up *rvcUpstream) assertRequests(t *testing.T, want rvcWantUpstream) {
	t.Helper()
	seen := up.requests()
	if len(seen) != len(want.bodies) {
		t.Fatalf("upstream got %d chat requests, want %d", len(seen), len(want.bodies))
	}
	if want.path == "" {
		want.path = rvcChatPath
	}
	if want.egress == "" {
		want.egress = "local"
	}
	want.egress = strings.TrimPrefix(want.egress, rvcNoEgress)
	for i, got := range seen {
		auth := want.auth
		if want.auths != nil {
			auth = want.auths[i]
		}
		wantMeta := []string{http.MethodPost, want.path, up.addr(), "application/json", auth, want.egress}
		gotMeta := []string{got.method, got.path, got.host, got.header.Get("Content-Type"),
			got.header.Get("Authorization"), got.header.Get("X-EGRESS")}
		if !reflect.DeepEqual(gotMeta, wantMeta) {
			t.Errorf("upstream request %d [method path host content-type authorization x-egress]\n got: %q\nwant: %q", i, gotMeta, wantMeta)
		}
		gotBody := rvcDecode(t, "upstream request body", string(got.body))
		if !reflect.DeepEqual(gotBody, rvcDecode(t, "expected upstream body", want.bodies[i])) {
			t.Errorf("upstream request %d body\n got: %s\nwant: %s", i, got.body, rvcCanonical(t, want.bodies[i]))
		}
	}
}

type rvcEvent struct {
	name string
	data string
}

// rvcWant describes the client-visible reply. Exactly one of events, json and
// raw applies: events for SSE, json for writeJSON output (canonical JSON plus
// a newline), raw for any other exact body (including an empty one).
type rvcWant struct {
	status int
	header map[string]string // "" means the header must be absent
	json   string
	raw    string
	events []rvcEvent
}

func assertRVCResponse(t *testing.T, rec *httptest.ResponseRecorder, up *rvcUpstream, want rvcWant) {
	t.Helper()
	if rec.Code != want.status {
		t.Errorf("status = %d, want %d", rec.Code, want.status)
	}
	for name, value := range want.header {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("header %s = %q, want %q", name, got, value)
		}
		if values := rec.Header().Values(name); len(values) > 1 {
			t.Errorf("header %s set %d times: %q", name, len(values), values)
		}
	}
	body := rvcNormalise(rec.Body.String(), up.addr())
	switch {
	case want.events != nil:
		if !rec.Flushed {
			t.Errorf("SSE events were not flushed")
		}
		assertRVCEvents(t, body, want.events)
	case want.json != "":
		assertRVCCreatedAt(t, rec.Body.String())
		assertRVCBody(t, body, rvcCanonical(t, want.json)+"\n")
	default:
		assertRVCBody(t, body, want.raw)
	}
}

func assertRVCBody(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("response body\n got: %q\nwant: %q", got, want)
	}
}

// assertRVCCreatedAt checks the timestamp that rvcNormalise replaces by 0.
func assertRVCCreatedAt(t *testing.T, rawBody string) {
	t.Helper()
	match := rvcCreatedAt.FindStringSubmatch(rawBody)
	if match == nil {
		return
	}
	created, _ := strconv.ParseInt(match[1], 10, 64)
	if delta := time.Now().Unix() - created; delta < 0 || delta > 60 {
		t.Errorf("created_at = %d is not the current Unix time", created)
	}
}

// parseRVCEvents accepts only the exact framing "event: <name>\ndata: <json>\n\n".
func parseRVCEvents(t *testing.T, body string) []rvcEvent {
	t.Helper()
	var events []rvcEvent
	for body != "" {
		frame, rest, ok := strings.Cut(body, "\n\n")
		if !ok {
			t.Fatalf("SSE body does not end with a blank line: %q", body)
		}
		body = rest
		nameLine, dataLine, ok := strings.Cut(frame, "\n")
		if !ok || !strings.HasPrefix(nameLine, "event: ") || !strings.HasPrefix(dataLine, "data: ") || strings.Contains(dataLine, "\n") {
			t.Fatalf("malformed SSE frame: %q", frame)
		}
		events = append(events, rvcEvent{strings.TrimPrefix(nameLine, "event: "), strings.TrimPrefix(dataLine, "data: ")})
	}
	return events
}

func assertRVCEvents(t *testing.T, body string, want []rvcEvent) {
	t.Helper()
	got := parseRVCEvents(t, body)
	for i := 0; i < len(got) || i < len(want); i++ {
		switch {
		case i >= len(got):
			t.Errorf("event %d missing, want %s", i, want[i].name)
		case i >= len(want):
			t.Errorf("unexpected extra event %d: %s %s", i, got[i].name, got[i].data)
		case got[i].name != want[i].name || got[i].data != rvcCanonical(t, want[i].data):
			t.Errorf("event %d\n got: %s %s\nwant: %s %s", i, got[i].name, got[i].data, want[i].name, rvcCanonical(t, want[i].data))
		}
	}
}

// rvcUsage is what the bridge token counter recorded for the request.
type rvcUsage struct {
	requests, prompt, completion, total int64
	trimmed                             int64 // requests whose context was trimmed
}

func assertRVCUsage(t *testing.T, bridge *Bridge, want rvcUsage) {
	t.Helper()
	stats := bridge.tokens.Snapshot()
	got := rvcUsage{stats["requests_total"], stats["prompt_tokens"], stats["completion_tokens"], stats["total_tokens"], stats["trimmed_requests"]}
	if got != want {
		t.Errorf("recorded usage = %+v, want %+v", got, want)
	}
}

func assertRVCCircuitFailures(t *testing.T, bridge *Bridge, up *rvcUpstream, want int) {
	t.Helper()
	if got := bridge.circuits.Snapshot()["http://"+up.addr()].Failures; got != want {
		t.Errorf("circuit failures = %d, want %d", got, want)
	}
}

// --- table runner -----------------------------------------------------------

type rvcCase struct {
	name string
	cfg  Config
	// noDeviceToken leaves the bridge without a Tiiny token; upstream.auth
	// then states which credential, if any, must reach the upstream.
	noDeviceToken   bool
	setup           func(t *testing.T, bridge *Bridge)
	header          map[string]string
	body            string
	replies         []rvcReply
	upstream        rvcWantUpstream
	want            rvcWant
	usage           rvcUsage
	circuitFailures int
}

func runRVCCases(t *testing.T, cases []rvcCase) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runRVCCase(t, tc) })
	}
}

func runRVCCase(t *testing.T, tc rvcCase) {
	up := newRVCUpstream(t, tc.replies...)
	cfg := tc.cfg
	wantUpstream := tc.upstream
	if !tc.noDeviceToken {
		cfg.TiinyAPIKey = rvcDeviceToken
		wantUpstream.auth = "Bearer " + rvcDeviceToken
	}
	bridge := newRVCBridge(t, up, cfg)
	if tc.setup != nil {
		tc.setup(t, bridge)
	}
	rec := rvcServe(bridge, rvcRequest(tc.body, tc.header))
	up.assertRequests(t, wantUpstream)
	assertRVCResponse(t, rec, up, tc.want)
	assertRVCUsage(t, bridge, tc.usage)
	assertRVCCircuitFailures(t, bridge, up, tc.circuitFailures)
}

// --- shared golden data -----------------------------------------------------

const (
	rvcReplyHi = `{"id":"chatcmpl-1","object":"chat.completion","model":"upstream-model",
		"choices":[{"index":0,"message":{"role":"assistant","content":"Hi there"},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	rvcResponseHi = `{"id":"resp_GEN1","object":"response","created_at":0,"status":"completed","model":"upstream-model",
		"output":[{"id":"msg_GEN1","type":"message","status":"completed","role":"assistant",
			"content":[{"type":"output_text","text":"Hi there","annotations":[]}]}],
		"output_text":"Hi there",
		"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`
	rvcReplyOK = `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}]}`
	// rvcResponseOKFmt takes the model, which falls back to the request model
	// because rvcReplyOK carries none; usage is null because the reply has none.
	rvcResponseOKFmt = `{"id":"resp_GEN1","object":"response","created_at":0,"status":"completed","model":%q,
		"output":[{"id":"msg_GEN1","type":"message","status":"completed","role":"assistant",
			"content":[{"type":"output_text","text":"ok","annotations":[]}]}],
		"output_text":"ok",
		"usage":{"input_tokens":null,"output_tokens":null,"total_tokens":null}}`
	rvcHelloChat = `{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":false}`
)

var (
	rvcUsageHi    = rvcUsage{requests: 1, prompt: 3, completion: 2, total: 5}
	rvcJSONHeader = map[string]string{
		"Content-Type":      "application/json",
		"X-Tiiny-Served-By": "local:test-model",
		"X-Tiiny-Degraded":  "",
	}
)

func rvcWantHi(servedBy string) rvcWant {
	return rvcWant{
		status: http.StatusOK,
		header: map[string]string{"Content-Type": "application/json", "X-Tiiny-Served-By": servedBy, "X-Tiiny-Degraded": ""},
		json:   rvcResponseHi,
	}
}

// --- non-streaming request and reply translation ------------------------------

func rvcInputCases() []rvcCase {
	return []rvcCase{
		{
			name:     "plain string input with upstream usage",
			cfg:      Config{Debug: true},
			body:     `{"model":"test-model","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			// Bare strings become user turns, "developer" maps to "system", a
			// missing role defaults to "user", text-only parts are joined with "\n",
			// a message with an image keeps its parts in chat form, non-object
			// items are skipped.
			name: "array input with message items and content parts",
			body: `{"model":"test-model","input":[
				"bare string item",
				{"role":"developer","content":"Be brief."},
				{"type":"message","role":"user","content":[
					{"type":"input_text","text":"part one"},
					{"type":"input_image","image_url":"data:image/png;base64,AAAA"},
					"bare part",
					{"type":"input_text","text":"part two"}]},
				{"role":"assistant","content":[{"type":"output_text","text":"earlier"},"answer"]},
				{"content":"no role"},
				{"role":"user","content":[]},
				42]}`,
			replies: []rvcReply{{body: rvcReplyOK}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"messages":[
				{"role":"user","content":"bare string item"},
				{"role":"system","content":"Be brief."},
				{"role":"user","content":[
					{"type":"text","text":"part one"},
					{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},
					{"type":"text","text":"bare part"},
					{"type":"text","text":"part two"}]},
				{"role":"assistant","content":"earlier\nanswer"},
				{"role":"user","content":"no role"},
				{"role":"user","content":""}]}`}},
			want: rvcWant{status: http.StatusOK, header: rvcJSONHeader, json: fmt.Sprintf(rvcResponseOKFmt, "test-model")},
		},
		{
			name:    "instructions become a leading system message",
			body:    `{"model":"test-model","instructions":"You are terse.","input":"Hello"}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"messages":[
				{"role":"system","content":"You are terse."},
				{"role":"user","content":"Hello"}]}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			name:     "blank instructions are ignored",
			body:     `{"model":"test-model","instructions":"   ","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			// An empty input list is forwarded as an empty list, never as null.
			name:     "empty input array",
			body:     `{"model":"test-model","instructions":"You are terse.","input":[]}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"system","content":"You are terse."}],"stream":false}`}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			// A function_call item becomes an assistant turn with tool_calls;
			// its function_call_output becomes the matching "tool" message.
			name: "function call and its output",
			body: `{"model":"test-model","input":[
				{"role":"user","content":"Weather?"},
				{"type":"function_call","call_id":"call_abc","name":"get_weather","arguments":"{\"city\":\"Paris\"}"},
				{"type":"function_call_output","call_id":"call_abc","output":"{\"temp_c\":21}"}]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"messages":[
				{"role":"user","content":"Weather?"},
				{"role":"assistant","content":null,"tool_calls":[
					{"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},
				{"role":"tool","tool_call_id":"call_abc","content":"{\"temp_c\":21}"}]}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			// A chat "tool" message carries plain text only: output parts are
			// joined like message parts, and a note replaces an image or a file.
			name: "function call output given as content parts",
			body: `{"model":"test-model","input":[
				{"role":"user","content":"List the files"},
				{"type":"function_call","call_id":"call_a","name":"list_files","arguments":"{}"},
				{"type":"function_call","call_id":"call_b","name":"screenshot","arguments":"{}"},
				{"type":"function_call","call_id":"call_c","name":"touch","arguments":"{}"},
				{"type":"function_call_output","call_id":"call_a","output":[
					{"type":"input_text","text":"a.go"},
					{"type":"input_text","text":"b.go"}]},
				{"type":"function_call_output","call_id":"call_b","output":[
					{"type":"input_text","text":"taken"},
					{"type":"input_image","image_url":"data:image/png;base64,AAAA"},
					{"type":"input_file","filename":"log.txt","file_data":"AAAA"}]},
				{"type":"function_call_output","call_id":"call_c","output":[{"type":"input_text","text":""}]}]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"messages":[
				{"role":"user","content":"List the files"},
				{"role":"assistant","content":null,"tool_calls":[
					{"id":"call_a","type":"function","function":{"name":"list_files","arguments":"{}"}},
					{"id":"call_b","type":"function","function":{"name":"screenshot","arguments":"{}"}},
					{"id":"call_c","type":"function","function":{"name":"touch","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"call_a","content":"a.go\nb.go"},
				{"role":"tool","tool_call_id":"call_b","content":"taken\n[input_image content omitted]\n[input_file content omitted]"},
				{"role":"tool","tool_call_id":"call_c","content":""}]}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			// Consecutive function_call items share one assistant turn, joining
			// the assistant text right before them. Arguments always go out as a
			// string. Items with no chat equivalent (reasoning) are skipped.
			name: "consecutive function calls share one assistant message",
			body: `{"model":"test-model","input":[
				{"role":"user","content":"Weather and time?"},
				{"type":"reasoning","id":"rs_1","summary":[]},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking both."}]},
				{"type":"function_call","id":"fc_1","call_id":"call_a","name":"get_weather","arguments":"{\"city\":\"Paris\"}"},
				{"type":"function_call","call_id":"call_b","name":"get_time","arguments":{"zone":"CET"}},
				{"type":"function_call","id":"call_c","name":"ping"},
				{"type":"function_call_output","call_id":"call_a","output":"sunny"},
				{"type":"function_call_output","call_id":"call_b","output":"noon"},
				{"type":"function_call_output","call_id":"call_c","output":"pong"},
				{"type":"function_call","call_id":"call_d","name":"get_time","arguments":"{}"},
				{"type":"function_call_output","call_id":"call_d","output":"one"}]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"messages":[
				{"role":"user","content":"Weather and time?"},
				{"role":"assistant","content":"Checking both.","tool_calls":[
					{"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}},
					{"id":"call_b","type":"function","function":{"name":"get_time","arguments":"{\"zone\":\"CET\"}"}},
					{"id":"call_c","type":"function","function":{"name":"ping","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"call_a","content":"sunny"},
				{"role":"tool","tool_call_id":"call_b","content":"noon"},
				{"role":"tool","tool_call_id":"call_c","content":"pong"},
				{"role":"assistant","content":null,"tool_calls":[
					{"id":"call_d","type":"function","function":{"name":"get_time","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"call_d","content":"one"}]}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
	}
}

func rvcParameterCases() []rvcCase {
	return []rvcCase{
		{
			// Flat Responses tools are wrapped, nested ones pass through, other
			// tool types and non-objects are dropped, a string tool_choice passes through.
			// Function call items get an fc_ id and keep the upstream call id (one
			// is generated when missing); a call without a function has an empty
			// name and arguments. The reply has no text, so no message item.
			name: "tools and tool call reply",
			body: `{"model":"test-model","input":"What is the weather in Paris?","tool_choice":"auto","tools":[
				{"type":"function","name":"get_weather","description":"Look up weather",
					"parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}},
				{"type":"function","function":{"name":"get_time","parameters":{"type":"object"}}},
				{"type":"function","name":"bare"},
				{"type":"web_search"},
				"not-a-tool"]}`,
			replies: []rvcReply{{body: `{"model":"test-model","choices":[{"finish_reason":"tool_calls","message":{
				"role":"assistant","content":null,"tool_calls":[
					{"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}},
					{"type":"function","function":{"name":"get_time","arguments":"{}"}},
					"junk",
					{"id":"call_nofn"}]}}],
				"usage":{"prompt_tokens":10,"completion_tokens":7}}`}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,
				"messages":[{"role":"user","content":"What is the weather in Paris?"}],
				"tool_choice":"auto",
				"tools":[
					{"type":"function","function":{"name":"get_weather","description":"Look up weather",
						"parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}},
					{"type":"function","function":{"name":"get_time","parameters":{"type":"object"}}},
					{"type":"function","function":{"name":"bare","description":null,"parameters":null}}]}`}},
			want: rvcWant{status: http.StatusOK, header: rvcJSONHeader, json: `{
				"id":"resp_GEN1","object":"response","created_at":0,"status":"completed","model":"test-model",
				"output":[
					{"id":"fc_GEN1","type":"function_call","call_id":"call_abc","name":"get_weather","arguments":"{\"city\":\"Paris\"}","status":"completed"},
					{"id":"fc_GEN2","type":"function_call","call_id":"call_GEN1","name":"get_time","arguments":"{}","status":"completed"},
					{"id":"fc_GEN3","type":"function_call","call_id":"call_nofn","name":"","arguments":"","status":"completed"}],
				"output_text":"",
				"usage":{"input_tokens":10,"output_tokens":7,"total_tokens":null}}`},
			usage: rvcUsage{requests: 1, prompt: 10, completion: 7, total: 17},
		},
		{
			// max_output_tokens is renamed to max_tokens; a non-boolean stream
			// counts as false; with no function tools left, tools, tool_choice
			// and parallel_tool_calls are all omitted (chat rejects them without
			// tools). Empty choices give an empty output list.
			name:     "temperature and max_output_tokens passthrough",
			body:     `{"model":"test-model","input":"Hi","temperature":0.2,"max_output_tokens":256,"stream":"true","tools":[{"type":"web_search"}],"tool_choice":"required","parallel_tool_calls":true}`,
			replies:  []rvcReply{{body: `{"choices":[]}`}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"user","content":"Hi"}],"stream":false,"temperature":0.2,"max_tokens":256}`}},
			want: rvcWant{status: http.StatusOK, header: rvcJSONHeader, json: `{
				"id":"resp_GEN1","object":"response","created_at":0,"status":"completed","model":"test-model",
				"output":[],"output_text":"",
				"usage":{"input_tokens":null,"output_tokens":null,"total_tokens":null}}`},
		},
		{
			// Sampling fields pass through under the same name; a Responses
			// function tool_choice and a json_schema text.format are reshaped
			// for chat; fields with no chat equivalent (store, reasoning) are
			// not forwarded.
			name: "sampling, tool_choice and json_schema format fields",
			body: `{"model":"test-model","input":"Hello","top_p":0.9,"parallel_tool_calls":false,"user":"user-1","seed":7,
				"presence_penalty":0.5,"frequency_penalty":0.25,"stop":["END"],
				"tool_choice":{"type":"function","name":"get_weather"},
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"text":{"verbosity":"low","format":{"type":"json_schema","name":"weather","description":"A report",
					"schema":{"type":"object","properties":{"temp_c":{"type":"number"}}},"strict":true}},
				"store":false,"reasoning":{"effort":"low"}}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":false,
				"top_p":0.9,"parallel_tool_calls":false,"user":"user-1","seed":7,
				"presence_penalty":0.5,"frequency_penalty":0.25,"stop":["END"],
				"tool_choice":{"type":"function","function":{"name":"get_weather"}},
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"response_format":{"type":"json_schema","json_schema":{"name":"weather","description":"A report",
					"schema":{"type":"object","properties":{"temp_c":{"type":"number"}}},"strict":true}}}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			// A tool_choice already in chat shape passes through, one naming a
			// hosted tool is dropped; json_object and text formats keep only
			// their type.
			name: "chat-shaped tool_choice and json_object format",
			body: `{"model":"test-model","input":"Hello",
				"tool_choice":{"type":"function","function":{"name":"get_weather"}},
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"text":{"format":{"type":"json_object","name":"ignored"}}}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":false,
				"tool_choice":{"type":"function","function":{"name":"get_weather"}},
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"response_format":{"type":"json_object"}}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			name: "hosted tool_choice is dropped and text format passes by type",
			body: `{"model":"test-model","input":"Hello","top_p":null,"stop":null,
				"tool_choice":{"type":"web_search"},
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"text":{"format":{"type":"text"}}}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":false,
				"tools":[{"type":"function","function":{"name":"get_weather"}}],
				"response_format":{"type":"text"}}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
		{
			name:     "unknown text format is not forwarded",
			body:     `{"model":"test-model","input":"Hello","text":{"format":{"type":"grammar"}}}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			name:     "null temperature and max_output_tokens are omitted",
			body:     `{"model":"test-model","input":"Hello","temperature":null,"max_output_tokens":null,"stream":false}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
	}
}

func TestResponsesViaChatNonStreaming(t *testing.T) {
	runRVCCases(t, rvcInputCases())
	runRVCCases(t, rvcParameterCases())
}

// --- model, alias, auth and guardrail handling --------------------------------

func rvcSetAliases(client string, aliases map[string]string) func(*testing.T, *Bridge) {
	return func(t *testing.T, bridge *Bridge) {
		t.Helper()
		if err := bridge.routes.SetAliases(client, aliases); err != nil {
			t.Fatal(err)
		}
	}
}

func rvcSetAutoRoute(client string) func(*testing.T, *Bridge) {
	return func(t *testing.T, bridge *Bridge) {
		t.Helper()
		setTestRouteMode(t, bridge, client, routeModeAuto)
	}
}

func rvcChatFor(model string) rvcWantUpstream {
	return rvcWantUpstream{bodies: []string{fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"Hello"}],"stream":false}`, model)}}
}

func rvcModelCases() []rvcCase {
	return []rvcCase{
		{
			name:     "missing model uses the default model",
			cfg:      Config{DefaultModel: "default-model"},
			body:     `{"input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("default-model"),
			want:     rvcWantHi("local:default-model"),
			usage:    rvcUsageHi,
		},
		{
			name:     "helper keyword selects the helper model",
			cfg:      Config{HelperModel: "helper-model"},
			body:     `{"model":"helper","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("helper-model"),
			want:     rvcWantHi("local:helper-model"),
			usage:    rvcUsageHi,
		},
		{
			name:     "model map rewrites the model",
			cfg:      Config{ModelMap: "gpt-*=mapped-model"},
			body:     `{"model":"gpt-5","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("mapped-model"),
			want:     rvcWantHi("local:mapped-model"),
			usage:    rvcUsageHi,
		},
		{
			name:     "tiiny-auto sends a short prompt to the helper model",
			cfg:      Config{DefaultModel: "big-model", HelperModel: "fast-helper"},
			body:     `{"model":"tiiny-auto","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("fast-helper"),
			want: rvcWant{status: http.StatusOK, json: rvcResponseHi,
				header: map[string]string{"X-Tiiny-Served-By": "local:fast-helper", "X-Tiiny-Quality-Guard": ""}},
			usage: rvcUsageHi,
		},
		{
			name:    "tiiny-auto keeps the default model when tools are present",
			cfg:     Config{DefaultModel: "big-model", HelperModel: "fast-helper"},
			body:    `{"model":"tiiny-auto","input":"Hello","tools":[{"type":"function","function":{"name":"get_weather"}}]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"big-model","messages":[{"role":"user","content":"Hello"}],"stream":false,
				"tools":[{"type":"function","function":{"name":"get_weather"}}]}`}},
			want:  rvcWantHi("local:big-model"),
			usage: rvcUsageHi,
		},
		{
			// An image part keeps the message content as chat parts, so smart
			// routing sees it and picks the vision model.
			name: "tiiny-auto sends an image prompt to the vision model",
			cfg:  Config{DefaultModel: "big-model", HelperModel: "fast-helper", VisionModel: "vision-model"},
			body: `{"model":"tiiny-auto","input":[{"role":"user","content":[
				{"type":"input_text","text":"What is this?"},
				{"type":"input_image","image_url":"data:image/png;base64,AAAA","detail":"low"}]}]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"vision-model","stream":false,"messages":[{"role":"user","content":[
				{"type":"text","text":"What is this?"},
				{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA","detail":"low"}}]}]}`}},
			want:  rvcWantHi("local:vision-model"),
			usage: rvcUsageHi,
		},
	}
}

func rvcClientCases() []rvcCase {
	longTurns := `{"role":"system","content":"You are terse."},
		{"role":"user","content":"first question with some length"},
		{"role":"assistant","content":"first answer with some length"},
		{"role":"user","content":"second question with some length"}`
	return []rvcCase{
		{
			// The client token authenticates against the bridge only; with no
			// device token the upstream request carries no credential at all.
			name:          "scoped client token alias",
			cfg:           Config{ClientTokens: "codex=client-token"},
			noDeviceToken: true,
			setup:         rvcSetAliases("codex", map[string]string{"sonnet*": "local-coder"}),
			header:        map[string]string{"Authorization": "Bearer client-token"},
			body:          `{"model":"sonnet-4","input":"Hello"}`,
			replies:       []rvcReply{{body: rvcReplyHi}},
			upstream:      rvcChatFor("local-coder"),
			want:          rvcWantHi("local:local-coder"),
			usage:         rvcUsageHi,
		},
		{
			// Smart routing and the handler agree on one served-by value, for a
			// named client as for an anonymous one.
			name:     "tiiny-auto with a scoped client token",
			cfg:      Config{ClientTokens: "codex=client-token", DefaultModel: "big-model", HelperModel: "fast-helper"},
			header:   map[string]string{"Authorization": "Bearer client-token"},
			body:     `{"model":"tiiny-auto","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("fast-helper"),
			want:     rvcWantHi("local:fast-helper"),
			usage:    rvcUsageHi,
		},
		{
			name:     "admin X-Tiiny-Client alias",
			cfg:      Config{BridgeToken: "admin-token"},
			setup:    rvcSetAliases("codex-laptop", map[string]string{"sonnet*": "local-coder"}),
			header:   map[string]string{"Authorization": "Bearer admin-token", "X-Tiiny-Client": "codex-laptop"},
			body:     `{"model":"sonnet-4","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcChatFor("local-coder"),
			want:     rvcWantHi("local:local-coder"),
			usage:    rvcUsageHi,
		},
		{
			name:          "x-api-key forwarded as device key in open mode",
			noDeviceToken: true,
			header:        map[string]string{"x-api-key": "client-key"},
			body:          `{"model":"test-model","input":"Hello"}`,
			replies:       []rvcReply{{body: rvcReplyHi}},
			upstream:      rvcWantUpstream{auth: "Bearer client-key", bodies: []string{rvcHelloChat}},
			want:          rvcWantHi("local:test-model"),
			usage:         rvcUsageHi,
		},
		{
			// Outside the default "local" route mode the bridge does not force
			// X-EGRESS, so the upstream sees the client's header or none.
			name:     "X-EGRESS header is forwarded in auto route mode",
			cfg:      Config{ClientTokens: "codex=client-token"},
			setup:    rvcSetAutoRoute("codex"),
			header:   map[string]string{"Authorization": "Bearer client-token", "X-EGRESS": "wan"},
			body:     `{"model":"test-model","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{egress: "wan", bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			name:     "no X-EGRESS header in auto route mode",
			cfg:      Config{ClientTokens: "codex=client-token"},
			setup:    rvcSetAutoRoute("codex"),
			header:   map[string]string{"Authorization": "Bearer client-token"},
			body:     `{"model":"test-model","input":"Hello"}`,
			replies:  []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{egress: rvcNoEgress, bodies: []string{rvcHelloChat}},
			want:     rvcWantHi("local:test-model"),
			usage:    rvcUsageHi,
		},
		{
			// The output cap applies and MaxContextChars drops the oldest
			// non-system turns, keeping the system prompt and the last turn.
			name:    "guardrails cap max_tokens and trim old turns",
			cfg:     Config{MaxOutputTokens: 100, MaxContextChars: 10},
			body:    `{"model":"test-model","max_output_tokens":500,"input":[` + longTurns + `]}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","stream":false,"max_tokens":100,"messages":[
				{"role":"system","content":"You are terse."},
				{"role":"user","content":"second question with some length"}]}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsage{requests: 1, prompt: 3, completion: 2, total: 5, trimmed: 1},
		},
		{
			name:    "output token guardrail adds max_tokens",
			cfg:     Config{MaxOutputTokens: 100},
			body:    `{"model":"test-model","input":"Hello"}`,
			replies: []rvcReply{{body: rvcReplyHi}},
			upstream: rvcWantUpstream{bodies: []string{
				`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":false,"max_tokens":100}`}},
			want:  rvcWantHi("local:test-model"),
			usage: rvcUsageHi,
		},
	}
}

func TestResponsesViaChatModelAndClientHandling(t *testing.T) {
	runRVCCases(t, rvcModelCases())
	runRVCCases(t, rvcClientCases())
}

// With X-Tiiny-RAG: vault the bridge asks the device knowledge base about the
// last user message and prepends the answer as a system message. The upstream
// double stands in for the device, so no real device is needed.
func TestResponsesViaChatVaultRAGUsesLastUserMessage(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{body: rvcReplyHi})
	var vaultQuery atomic.Value
	up.side = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "/kb/query") {
			return false
		}
		vaultQuery.Store(r.URL.Path + "?" + r.URL.RawQuery)
		_, _ = io.WriteString(w, `{"answer":"The vault says 42."}`)
		return true
	}
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	body := `{"model":"test-model","input":[
		{"role":"user","content":"first question"},
		{"role":"assistant","content":"first answer"},
		{"role":"user","content":"what is in the vault"}]}`

	rec := rvcServe(bridge, rvcRequest(body, map[string]string{"X-Tiiny-RAG": "vault"}))

	if got, _ := vaultQuery.Load().(string); !strings.Contains(got, "question="+url.QueryEscape("what is in the vault")) {
		t.Errorf("vault query = %q, want the last user message", got)
	}
	up.assertRequests(t, rvcWantUpstream{auth: "Bearer " + rvcDeviceToken, bodies: []string{`{"model":"test-model","stream":false,"messages":[
		{"role":"system","content":"Vault KB Context:\nThe vault says 42."},
		{"role":"user","content":"first question"},
		{"role":"assistant","content":"first answer"},
		{"role":"user","content":"what is in the vault"}]}`}})
	assertRVCResponse(t, rec, up, rvcWantHi("local:test-model"))
}

// --- error mapping ----------------------------------------------------------

// rvcErrorWant is an error reply. No error reply carries the served-by or
// degraded header: those describe a reply that a model actually served.
func rvcErrorWant(status int, body string) rvcWant {
	return rvcWant{
		status: status,
		header: map[string]string{"Content-Type": "application/json", "X-Tiiny-Served-By": "", "X-Tiiny-Degraded": ""},
		raw:    body,
	}
}

func rvcErrorCases() []rvcCase {
	hello := `{"model":"test-model","input":"Hello"}`
	sent := rvcWantUpstream{bodies: []string{rvcHelloChat}}
	return []rvcCase{
		{
			name: "invalid JSON request body",
			body: `{"model":`,
			want: rvcErrorWant(http.StatusBadRequest,
				`{"error":{"code":"http_400","message":"Invalid JSON: unexpected end of JSON input","type":"invalid_request_error"}}`),
		},
		{
			// Requests the bridge cannot translate are rejected before anything
			// is sent upstream.
			name: "missing input",
			body: `{"model":"test-model","instructions":"You are terse."}`,
			want: rvcErrorWant(http.StatusBadRequest,
				`{"error":{"code":"missing_input","message":"input is required","type":"invalid_request_error"}}`+"\n"),
		},
		{
			name: "null input",
			body: `{"model":"test-model","input":null}`,
			want: rvcErrorWant(http.StatusBadRequest,
				`{"error":{"code":"missing_input","message":"input is required","type":"invalid_request_error"}}`+"\n"),
		},
		{
			name: "input of the wrong type",
			body: `{"model":"test-model","input":42}`,
			want: rvcErrorWant(http.StatusBadRequest,
				`{"error":{"code":"invalid_input","message":"input must be a string or an array of input items","type":"invalid_request_error"}}`+"\n"),
		},
		{
			name: "missing model without a default model",
			body: `{"input":"Hello"}`,
			want: rvcErrorWant(http.StatusBadRequest,
				`{"error":{"code":"missing_model","message":"model is required: the request names no model and the bridge has no default model","type":"invalid_request_error"}}`+"\n"),
		},
		{
			// An upstream error already in OpenAI shape is relayed byte for byte.
			name:     "upstream 400 in OpenAI error shape",
			body:     hello,
			replies:  []rvcReply{{status: http.StatusBadRequest, body: `{ "error": { "message": "tools are not supported", "type": "invalid_request_error", "code": "unsupported" } }`}},
			upstream: sent,
			want: rvcErrorWant(http.StatusBadRequest,
				`{ "error": { "message": "tools are not supported", "type": "invalid_request_error", "code": "unsupported" } }`),
		},
		{
			// No device password is configured, so a 401 is not retried.
			name:     "upstream 401 without a device password",
			body:     hello,
			replies:  []rvcReply{{status: http.StatusUnauthorized, body: `{"error":"expired"}`}},
			upstream: sent,
			want: rvcErrorWant(http.StatusUnauthorized,
				`{"error":{"code":"expired","message":"expired","type":"authentication_error"}}`),
		},
		{
			name:     "upstream 429 plain text",
			body:     hello,
			replies:  []rvcReply{{status: http.StatusTooManyRequests, header: map[string]string{"Content-Type": "text/plain"}, body: "slow down\n"}},
			upstream: sent,
			want: rvcErrorWant(http.StatusTooManyRequests,
				`{"error":{"code":"http_429","message":"slow down","type":"rate_limit_error"}}`),
		},
		{
			name:     "upstream 500 with detail",
			body:     hello,
			replies:  []rvcReply{{status: http.StatusInternalServerError, body: `{"detail":"model crashed"}`}},
			upstream: sent,
			want: rvcErrorWant(http.StatusInternalServerError,
				`{"error":{"code":"http_500","message":"model crashed","type":"server_error"}}`),
			circuitFailures: 1,
		},
		{
			// The served-by header that smart routing sets early is also kept
			// off an error reply.
			name:     "upstream 500 for a tiiny-auto request",
			cfg:      Config{DefaultModel: "big-model", HelperModel: "fast-helper"},
			body:     `{"model":"tiiny-auto","input":"Hello"}`,
			replies:  []rvcReply{{status: http.StatusInternalServerError, body: `{"detail":"model crashed"}`}},
			upstream: rvcChatFor("fast-helper"),
			want: rvcErrorWant(http.StatusInternalServerError,
				`{"error":{"code":"http_500","message":"model crashed","type":"server_error"}}`),
			circuitFailures: 1,
		},
		{
			name:     "upstream 503 with empty body",
			body:     hello,
			replies:  []rvcReply{{status: http.StatusServiceUnavailable}},
			upstream: sent,
			want: rvcErrorWant(http.StatusServiceUnavailable,
				`{"error":{"code":"http_503","message":"Upstream HTTP 503","type":"server_error"}}`),
			circuitFailures: 1,
		},
		{
			// A failed streaming request is answered as JSON, not as SSE.
			name:    "upstream 500 for a streaming request",
			body:    `{"model":"test-model","input":"Hello","stream":true}`,
			replies: []rvcReply{{status: http.StatusInternalServerError, body: `{"message":"overheated","reason":"npu_fault"}`}},
			upstream: rvcWantUpstream{bodies: []string{
				`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":true}`}},
			want: rvcErrorWant(http.StatusInternalServerError,
				`{"error":{"code":"npu_fault","message":"overheated","type":"server_error"}}`),
			circuitFailures: 1,
		},
		{
			name:     "upstream 200 that is not JSON",
			body:     hello,
			replies:  []rvcReply{{header: map[string]string{"Content-Type": "text/html"}, body: `<html>busy</html>`}},
			upstream: sent,
			want: rvcErrorWant(http.StatusBadGateway,
				`{"error":{"code":"http_502","message":"invalid character '`+rvcEscapedLT+`' looking for beginning of value","type":"server_error"}}`),
		},
		{
			// An error inside a 200 reply is not an empty answer.
			name:     "upstream 200 that carries an error",
			body:     hello,
			replies:  []rvcReply{{body: `{"error":{"message":"NPU out of memory","type":"server_error","code":500}}`}},
			upstream: sent,
			want: rvcErrorWant(http.StatusBadGateway,
				`{"error":{"code":"upstream_error","message":"upstream error: NPU out of memory","type":"server_error"}}`+"\n"),
		},
		{
			name:     "upstream 200 that carries an error for a streaming request",
			body:     `{"model":"test-model","input":"Hello","stream":true}`,
			replies:  []rvcReply{{body: `{"error":"engine crashed"}`}},
			upstream: rvcWantUpstream{bodies: []string{rvcStreamChat}},
			want: rvcErrorWant(http.StatusBadGateway,
				`{"error":{"code":"upstream_error","message":"upstream error: engine crashed","type":"server_error"}}`+"\n"),
		},
	}
}

func TestResponsesViaChatErrors(t *testing.T) {
	runRVCCases(t, rvcErrorCases())
}

type rvcFailingBody struct{}

func (rvcFailingBody) Read([]byte) (int, error) {
	return 0, errors.New("simulated body read failure")
}

func TestResponsesViaChatBodyReadError(t *testing.T) {
	up := newRVCUpstream(t)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	req := rvcRequest("", nil)
	req.Body = io.NopCloser(rvcFailingBody{})

	rec := rvcServe(bridge, req)

	up.assertRequests(t, rvcWantUpstream{})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusBadRequest,
		`{"error":{"code":"http_400","message":"simulated body read failure","type":"invalid_request_error"}}`))
}

// rvcQemuRefusedErrno matches a refused connect as Go prints it under qemu-user
// on an x86 or arm host: the host ECONNREFUSED (111), untranslated.
var rvcQemuRefusedErrno = regexp.MustCompile(`connect: errno 111"`)

func TestResponsesViaChatUpstreamUnreachable(t *testing.T) {
	up := newRVCUpstream(t)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	up.server.Close()

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))
	// qemu-user passes the host errno of a refused connect through untranslated
	// (111 on x86 where MIPS uses 146), so Go under qemu-mips prints "errno 111"
	// instead of "connection refused". Treat only that spelling as the same
	// refusal; any other dial error still fails the exact body check below.
	body := rvcQemuRefusedErrno.ReplaceAllString(rec.Body.String(), `connect: connection refused"`)
	rec.Body.Reset()
	rec.Body.WriteString(body)

	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusBadGateway,
		`{"error":{"code":"http_502","message":"Post \"http://UPSTREAM/v1/chat/completions\": dial tcp UPSTREAM: connect: connection refused","type":"server_error"}}`))
	assertRVCCircuitFailures(t, bridge, up, 1)
}

func TestResponsesViaChatQueueWaitCancelled(t *testing.T) {
	up := newRVCUpstream(t)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	bridge.npuSem <- struct{}{} // another inference holds the NPU slot
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil).WithContext(ctx))

	up.assertRequests(t, rvcWantUpstream{})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusServiceUnavailable,
		`{"error":{"code":"request_cancelled","message":"Request cancelled while waiting in NPU queue","type":"server_error"}}`))
}

// --- retries: 529 and device auth refresh -------------------------------------

func TestResponsesViaChatRetriesAfter529(t *testing.T) {
	overloaded := rvcReply{status: 529, header: map[string]string{"Retry-After": "1"}, body: "overloaded"}
	up := newRVCUpstream(t, overloaded, rvcReply{body: rvcReplyHi})
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer " + rvcDeviceToken, bodies: []string{rvcHelloChat, rvcHelloChat}})
	assertRVCResponse(t, rec, up, rvcWantHi("local:test-model"))
	assertRVCUsage(t, bridge, rvcUsageHi)
	assertRVCCircuitFailures(t, bridge, up, 0)
}

func TestResponsesViaChatGivesUpAfterThree529(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: 529, header: map[string]string{"Retry-After": "1"}, body: "overloaded"})
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer " + rvcDeviceToken, bodies: []string{rvcHelloChat, rvcHelloChat, rvcHelloChat}})
	assertRVCResponse(t, rec, up, rvcErrorWant(529,
		`{"error":{"code":"http_529","message":"overloaded","type":"server_error"}}`))
	assertRVCCircuitFailures(t, bridge, up, 0)
}

// rvcCancelAfterRoundTrip cancels the client request once the upstream reply
// headers are in, so the handler deterministically sees a gone client while
// it waits to retry a 529.
type rvcCancelAfterRoundTrip struct {
	inner  http.RoundTripper
	cancel context.CancelFunc
}

func (rt rvcCancelAfterRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := rt.inner.RoundTrip(req)
	rt.cancel()
	return resp, err
}

// When the client goes away during the 529 back-off the handler stops
// retrying, answers with a normalized 503 (so status and logs never show an
// empty 200) and counts the disconnect.
func TestResponsesViaChatClientGoneDuring529Wait(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: 529, header: map[string]string{"Retry-After": "15"}, body: "overloaded"})
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bridge.httpClient.Transport = rvcCancelAfterRoundTrip{inner: bridge.httpClient.Transport, cancel: cancel}
	before := disconnectStatsSnapshot()["client_canceled"]

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil).WithContext(ctx))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer " + rvcDeviceToken, bodies: []string{rvcHelloChat}})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusServiceUnavailable,
		`{"error":{"code":"request_cancelled","message":"Request cancelled while waiting to retry an overloaded upstream","type":"server_error"}}`))
	if got := disconnectStatsSnapshot()["client_canceled"] - before; got != 1 {
		t.Errorf("client_canceled disconnects recorded = %d, want 1", got)
	}
}

const (
	rvcLoginPath     = "/v1/api/v1/account/auth"
	rvcExpiredReply  = `{"error":"expired"}`
	rvcExpiredClient = `{"error":{"code":"expired","message":"expired","type":"authentication_error"}}`
)

// rvcLoginSide answers device logins with a fresh token and counts them.
func rvcLoginSide(logins *atomic.Int32) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != rvcLoginPath {
			return false
		}
		logins.Add(1)
		_, _ = io.WriteString(w, `{"token":"fresh-test-token"}`)
		return true
	}
}

func assertRVCLogins(t *testing.T, logins *atomic.Int32, want int32) {
	t.Helper()
	if got := logins.Load(); got != want {
		t.Errorf("device logins = %d, want %d", got, want)
	}
}

func TestResponsesViaChatRefreshesDeviceAuthOn401(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: http.StatusUnauthorized, body: rvcExpiredReply}, rvcReply{body: rvcReplyHi})
	var logins atomic.Int32
	up.side = rvcLoginSide(&logins)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: "stale-test-token", TiinyPassword: "test-password"})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{
		auths:  []string{"Bearer stale-test-token", "Bearer fresh-test-token"},
		bodies: []string{rvcHelloChat, rvcHelloChat},
	})
	assertRVCResponse(t, rec, up, rvcWantHi("local:test-model"))
	assertRVCLogins(t, &logins, 1)
}

// The retry after an auth refresh does not count as one of the three
// attempts: two 529 back-offs still fit after it.
func TestResponsesViaChatAuthRefreshDoesNotUseAnAttempt(t *testing.T) {
	overloaded := rvcReply{status: 529, header: map[string]string{"Retry-After": "1"}, body: "overloaded"}
	up := newRVCUpstream(t, rvcReply{status: http.StatusUnauthorized, body: rvcExpiredReply}, overloaded, overloaded, rvcReply{body: rvcReplyHi})
	var logins atomic.Int32
	up.side = rvcLoginSide(&logins)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: "stale-test-token", TiinyPassword: "test-password"})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{
		auths:  []string{"Bearer stale-test-token", "Bearer fresh-test-token", "Bearer fresh-test-token", "Bearer fresh-test-token"},
		bodies: []string{rvcHelloChat, rvcHelloChat, rvcHelloChat, rvcHelloChat},
	})
	assertRVCResponse(t, rec, up, rvcWantHi("local:test-model"))
	assertRVCLogins(t, &logins, 1)
}

func TestResponsesViaChatSecond401AfterRefreshIsReturned(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: http.StatusUnauthorized, body: rvcExpiredReply})
	var logins atomic.Int32
	up.side = rvcLoginSide(&logins)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: "stale-test-token", TiinyPassword: "test-password"})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{
		auths:  []string{"Bearer stale-test-token", "Bearer fresh-test-token"},
		bodies: []string{rvcHelloChat, rvcHelloChat},
	})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusUnauthorized, rvcExpiredClient))
	assertRVCLogins(t, &logins, 1)
}

// With a device password but no token yet, the bridge logs in before the
// first upstream call.
func TestResponsesViaChatLogsInBeforeFirstCall(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{body: rvcReplyHi})
	var logins atomic.Int32
	up.side = rvcLoginSide(&logins)
	bridge := newRVCBridge(t, up, Config{TiinyPassword: "test-password"})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer fresh-test-token", bodies: []string{rvcHelloChat}})
	assertRVCResponse(t, rec, up, rvcWantHi("local:test-model"))
	assertRVCLogins(t, &logins, 1)
}

func TestResponsesViaChatDeviceAuthRefreshFailure(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: http.StatusUnauthorized, body: `{"error":"expired"}`})
	up.side = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != rvcLoginPath {
			return false
		}
		// Drop the connection without answering so the login call fails.
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return true
	}
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: "stale-test-token", TiinyPassword: "test-password"})

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer stale-test-token", bodies: []string{rvcHelloChat}})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusBadGateway,
		`{"error":{"code":"http_502","message":"Post \"http://UPSTREAM/v1/api/v1/account/auth\": EOF","type":"server_error"}}`))
}

// --- circuit breaker, degraded fallback and hf.co routing ---------------------

func rvcOpenCircuit(bridge *Bridge, target string) {
	for i := 0; i < circuitFailureThreshold; i++ {
		bridge.circuits.Record(target, false)
	}
}

const rvcCircuitOpenBody = `{"error":{"code":"circuit_open","message":"upstream circuit is open: http://UPSTREAM","type":"server_error"}}` + "\n"

func TestResponsesViaChatCircuitOpen(t *testing.T) {
	up := newRVCUpstream(t)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	rvcOpenCircuit(bridge, up.server.URL+rvcChatPath)

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusServiceUnavailable, rvcCircuitOpenBody))
}

// The fallback model shares the open upstream, so the request still fails;
// the error reply names no serving model and is not marked degraded.
func TestResponsesViaChatCircuitOpenFallbackOnSameUpstream(t *testing.T) {
	up := newRVCUpstream(t)
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken, FallbackChain: "test-model > backup-model"})
	rvcOpenCircuit(bridge, up.server.URL+rvcChatPath)

	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusServiceUnavailable, rvcCircuitOpenBody))
}

const rvcHFModel = "hf.co/acme/tiny-GGUF:Q4"

func TestResponsesViaChatRoutesHFModelToOllama(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{body: rvcReplyHi})
	_, port, _ := net.SplitHostPort(up.addr())
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken, DeviceIP: up.addr(), OllamaPort: port})
	bridge.owuiSessionToken = "test-owui-token"

	rec := rvcServe(bridge, rvcRequest(`{"model":"`+rvcHFModel+`","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{
		path:   "/ollama/v1/chat/completions",
		auth:   "Bearer test-owui-token",
		bodies: rvcChatFor(rvcHFModel).bodies,
	})
	assertRVCResponse(t, rec, up, rvcWantHi("local:"+rvcHFModel))
}

// A 401 from the OpenWebUI-authenticated hf.co route does not trigger a Tiiny
// login (the upstream double fails the test on any login request).
func TestResponsesViaChatNoAuthRefreshOnHFRoute(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{status: http.StatusUnauthorized, body: rvcExpiredReply})
	_, port, _ := net.SplitHostPort(up.addr())
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: "stale-test-token", TiinyPassword: "test-password", DeviceIP: up.addr(), OllamaPort: port})
	bridge.owuiSessionToken = "test-owui-token"

	rec := rvcServe(bridge, rvcRequest(`{"model":"`+rvcHFModel+`","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{
		path:   "/ollama/v1/chat/completions",
		auth:   "Bearer test-owui-token",
		bodies: rvcChatFor(rvcHFModel).bodies,
	})
	assertRVCResponse(t, rec, up, rvcErrorWant(http.StatusUnauthorized, rvcExpiredClient))
}

func TestResponsesViaChatDegradedFallbackToLocalModel(t *testing.T) {
	up := newRVCUpstream(t, rvcReply{body: rvcReplyOK})
	up.side = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/models/running" {
			return false
		}
		_, _ = io.WriteString(w, `{"running":["backup-model"]}`)
		return true
	}
	host, _, _ := net.SplitHostPort(up.addr())
	// Port 1 is never contacted: its circuit is open before the request.
	bridge := newRVCBridge(t, up, Config{
		TiinyAPIKey: rvcDeviceToken, DeviceIP: up.addr(), OllamaPort: "1",
		FallbackChain: rvcHFModel + " > backup-model",
	})
	rvcOpenCircuit(bridge, "http://"+net.JoinHostPort(host, "1")+"/ollama/v1/chat/completions")

	rec := rvcServe(bridge, rvcRequest(`{"model":"`+rvcHFModel+`","input":"Hello"}`, nil))

	up.assertRequests(t, rvcWantUpstream{auth: "Bearer " + rvcDeviceToken, bodies: rvcChatFor("backup-model").bodies})
	assertRVCResponse(t, rec, up, rvcWant{
		status: http.StatusOK,
		header: map[string]string{"X-Tiiny-Served-By": "local:backup-model", "X-Tiiny-Degraded": "true"},
		json:   fmt.Sprintf(rvcResponseOKFmt, "backup-model"),
	})
}

// --- streaming --------------------------------------------------------------

const rvcStreamChat = `{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"stream":true}`

var (
	rvcSSEReplyHeader = map[string]string{"Content-Type": "text/event-stream"}
	rvcSSEWantHeader  = map[string]string{
		"Content-Type":      "text/event-stream; charset=utf-8",
		"Cache-Control":     "no-cache",
		"X-Tiiny-Served-By": "local:test-model",
	}
	rvcEventType = regexp.MustCompile(`^\{"type":"([a-z_.]+)"`)
)

// rvcEvents turns event payloads into the expected SSE sequence: the event
// name is the payload's "type" and sequence_number counts up from 0.
func rvcEvents(payloads ...string) []rvcEvent {
	events := make([]rvcEvent, 0, len(payloads))
	for i, payload := range payloads {
		name := rvcEventType.FindStringSubmatch(payload)[1]
		events = append(events, rvcEvent{name, fmt.Sprintf(`{"sequence_number":%d,%s`, i, payload[1:])})
	}
	return events
}

// The builders below spell out the Responses streaming event schema once.

func rvcOpening(model string) []string {
	response := fmt.Sprintf(`"response":{"id":"resp_GEN1","object":"response","created_at":0,"status":"in_progress","model":%q,"output":[]}}`, model)
	return []string{`{"type":"response.created",` + response, `{"type":"response.in_progress",` + response}
}

func rvcCompleted(model, usage string, items ...string) string {
	if usage != "" {
		usage = `,"usage":` + usage
	}
	return fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_GEN1","object":"response","created_at":0,"status":"completed","model":%q,"output":[%s]%s}}`,
		model, strings.Join(items, ","), usage)
}

// rvcIncomplete is the closing event of a reply cut at the token limit.
func rvcIncomplete(model, usage string, items ...string) string {
	return fmt.Sprintf(`{"type":"response.incomplete","response":{"id":"resp_GEN1","object":"response","created_at":0,"status":"incomplete",
		"incomplete_details":{"reason":"max_output_tokens"},"model":%q,"output":[%s],"usage":%s}}`, model, strings.Join(items, ","), usage)
}

// rvcCut gives the item that the token limit cut, in its closing events or in
// the output list, the status "incomplete".
func rvcCut(payloads ...string) []string {
	cut := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		cut = append(cut, strings.Replace(payload, `"status":"completed"`, `"status":"incomplete"`, 1))
	}
	return cut
}

func rvcMessageItem(text string) string {
	return fmt.Sprintf(`{"id":"msg_GEN1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%q,"annotations":[]}]}`, text)
}

func rvcMessageOpen(index int) []string {
	return []string{
		fmt.Sprintf(`{"type":"response.output_item.added","output_index":%d,"item":{"id":"msg_GEN1","type":"message","status":"in_progress","role":"assistant","content":[]}}`, index),
		fmt.Sprintf(`{"type":"response.content_part.added","item_id":"msg_GEN1","output_index":%d,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`, index),
	}
}

func rvcTextDelta(index int, delta string) string {
	return fmt.Sprintf(`{"type":"response.output_text.delta","item_id":"msg_GEN1","output_index":%d,"content_index":0,"delta":%q}`, index, delta)
}

func rvcMessageClose(index int, text string) []string {
	return []string{
		fmt.Sprintf(`{"type":"response.output_text.done","item_id":"msg_GEN1","output_index":%d,"content_index":0,"text":%q}`, index, text),
		fmt.Sprintf(`{"type":"response.content_part.done","item_id":"msg_GEN1","output_index":%d,"content_index":0,"part":{"type":"output_text","text":%q,"annotations":[]}}`, index, text),
		fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":%s}`, index, rvcMessageItem(text)),
	}
}

// rvcCall describes one streamed function call: its fc_ item id, the upstream
// (or generated) call id, the function name and the full arguments.
type rvcCall struct {
	item, call, name, args string
}

func (c rvcCall) json(status, args string) string {
	return fmt.Sprintf(`{"id":%q,"type":"function_call","status":%q,"call_id":%q,"name":%q,"arguments":%q}`, c.item, status, c.call, c.name, args)
}

func (c rvcCall) open(index int) string {
	return fmt.Sprintf(`{"type":"response.output_item.added","output_index":%d,"item":%s}`, index, c.json("in_progress", ""))
}

func (c rvcCall) delta(index int, delta string) string {
	return fmt.Sprintf(`{"type":"response.function_call_arguments.delta","item_id":%q,"output_index":%d,"delta":%q}`, c.item, index, delta)
}

func (c rvcCall) close(index int) []string {
	return []string{
		fmt.Sprintf(`{"type":"response.function_call_arguments.done","item_id":%q,"output_index":%d,"arguments":%q}`, c.item, index, c.args),
		fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":%s}`, index, c.json("completed", c.args)),
	}
}

func rvcJoin(groups ...[]string) []string {
	var all []string
	for _, group := range groups {
		all = append(all, group...)
	}
	return all
}

func rvcStreamCase(name, upstreamSSE string, usage rvcUsage, payloads []string) rvcCase {
	return rvcCase{
		name:     name,
		body:     `{"model":"test-model","input":"Hello","stream":true}`,
		replies:  []rvcReply{{header: rvcSSEReplyHeader, body: upstreamSSE}},
		upstream: rvcWantUpstream{bodies: []string{rvcStreamChat}},
		want:     rvcWant{status: http.StatusOK, header: rvcSSEWantHeader, events: rvcEvents(payloads...)},
		usage:    usage,
	}
}

// Comment lines, other SSE fields, CRLF endings, "data:" without a space,
// invalid JSON, role-only or empty deltas and usage-only chunks produce no
// event; everything after [DONE] is ignored. Text is HTML-escaped by
// encoding/json. The usage chunk ends up in response.completed.
func rvcTextStreamCase() rvcCase {
	upstream := rvcSSEBody(
		`: keepalive`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`+"\r",
		"\r",
		`data:{"id":"c1","choices":[{"index":0,"delta":{"content":"Hél"}}]}`,
		``,
		`event: ping`,
		`data: not-json`,
		``,
		`data: {"id":"c1","choices":["junk"]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"lo <b>"}}]}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		``,
		`data: [DONE]`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"ignored after DONE"}}]}`,
		``,
	)
	tc := rvcStreamCase("text deltas", upstream, rvcUsage{requests: 1, prompt: 4, completion: 3, total: 7}, rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, "Hél"), rvcTextDelta(0, "lo <b>")},
		rvcMessageClose(0, "Héllo <b>"),
		[]string{rvcCompleted("test-model", `{"input_tokens":4,"output_tokens":3,"total_tokens":7}`, rvcMessageItem("Héllo <b>"))},
	))
	tc.cfg = Config{Debug: true}
	return tc
}

// A tool-only reply has no message item. Each tool call index opens a
// function_call item; a missing call id is generated, a missing function
// gives an empty name, non-object entries are skipped. The usage chunk has no
// total, so the total is the sum.
func rvcToolStreamCase() rvcCase {
	upstream := rvcSSEBody(
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}},"junk",{"index":1,"type":"function","function":{"name":"get_time","arguments":"{}"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":2}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":9,"completion_tokens":5}}`,
		``,
		`data: [DONE]`,
		``,
	)
	weather := rvcCall{"fc_GEN1", "call_abc", "get_weather", `{"city":"Paris"}`}
	clock := rvcCall{"fc_GEN2", "call_GEN1", "get_time", `{}`}
	unnamed := rvcCall{"fc_GEN3", "call_GEN2", "", ``}
	return rvcStreamCase("tool calls only", upstream, rvcUsage{requests: 1, prompt: 9, completion: 5, total: 14}, rvcJoin(
		rvcOpening("test-model"),
		[]string{
			weather.open(0), weather.delta(0, `{"city":`), weather.delta(0, `"Paris"}`),
			clock.open(1), clock.delta(1, `{}`),
			unnamed.open(2),
		},
		weather.close(0), clock.close(1), unnamed.close(2),
		[]string{rvcCompleted("test-model", `{"input_tokens":9,"output_tokens":5,"total_tokens":14}`,
			weather.json("completed", weather.args), clock.json("completed", clock.args), unnamed.json("completed", ""))},
	))
}

// Text and tool calls interleave in upstream order; within one chunk the text
// delta comes first. Output indexes follow first appearance, not the upstream
// tool index (a missing index counts as 0). Items are closed in output order
// once the stream ends.
func rvcMixedStreamCase() rvcCase {
	upstream := rvcSSEBody(
		`data: {"choices":[{"delta":{"content":"Let me check. ","tool_calls":[{"index":1,"id":"call_second","function":{"name":"get_time","arguments":"{"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_first","function":{"name":"get_weather"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"}"}},{"index":0,"function":{"arguments":"{\"city\":\"Paris\"}"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"Done."}}]}`,
		``,
		`data: [DONE]`,
	)
	clock := rvcCall{"fc_GEN1", "call_second", "get_time", `{}`}
	weather := rvcCall{"fc_GEN2", "call_first", "get_weather", `{"city":"Paris"}`}
	return rvcStreamCase("text and tool calls interleaved", upstream, rvcUsage{}, rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{
			rvcTextDelta(0, "Let me check. "),
			clock.open(1), clock.delta(1, `{`),
			weather.open(2),
			clock.delta(1, `}`), weather.delta(2, `{"city":"Paris"}`),
			rvcTextDelta(0, "Done."),
		},
		rvcMessageClose(0, "Let me check. Done."), clock.close(1), weather.close(2),
		[]string{rvcCompleted("test-model", "", rvcMessageItem("Let me check. Done."),
			clock.json("completed", clock.args), weather.json("completed", weather.args))},
	))
}

// When the tool call comes first it gets output index 0 and the message 1.
func rvcToolThenTextStreamCase() rvcCase {
	upstream := rvcSSEBody(
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_abc","function":{"name":"get_time","arguments":"{}"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"Asking the clock."}}]}`,
		``,
		`data: [DONE]`,
	)
	clock := rvcCall{"fc_GEN1", "call_abc", "get_time", `{}`}
	return rvcStreamCase("tool call before text", upstream, rvcUsage{}, rvcJoin(
		rvcOpening("test-model"),
		[]string{clock.open(0), clock.delta(0, `{}`)},
		rvcMessageOpen(1),
		[]string{rvcTextDelta(1, "Asking the clock.")},
		clock.close(0), rvcMessageClose(1, "Asking the clock."),
		[]string{rvcCompleted("test-model", "", clock.json("completed", clock.args), rvcMessageItem("Asking the clock."))},
	))
}

// A stream with no content completes with an empty output list.
func rvcEmptyStreamCase() rvcCase {
	upstream := rvcSSEBody(`data: {"choices":[{"delta":{"role":"assistant"},"finish_reason":"stop"}]}`, ``, `data: [DONE]`)
	return rvcStreamCase("empty reply", upstream, rvcUsage{}, rvcJoin(
		rvcOpening("test-model"),
		[]string{rvcCompleted("test-model", "")},
	))
}

// An upstream that answers a streaming request with one plain JSON completion
// still yields the full event sequence, text and tool calls included. The
// event model is the resolved request model.
func rvcJSONReplyStreamCase() rvcCase {
	weather := rvcCall{"fc_GEN1", "call_abc", "get_weather", `{"city":"Paris"}`}
	clock := rvcCall{"fc_GEN2", "call_GEN1", "get_time", `{"zone":"CET"}`}
	reply := `{"model":"upstream-model","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"Checking.","tool_calls":[
		{"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}},
		"junk",
		{"type":"function","function":{"name":"get_time","arguments":{"zone":"CET"}}}]}}],
		"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`
	return rvcCase{
		name:     "upstream answers a streaming request with plain JSON",
		cfg:      Config{DefaultModel: "default-model"},
		body:     `{"input":"Hello","stream":true}`,
		replies:  []rvcReply{{body: "\n  " + reply + "\n"}},
		upstream: rvcWantUpstream{bodies: []string{`{"model":"default-model","messages":[{"role":"user","content":"Hello"}],"stream":true}`}},
		want: rvcWant{
			status: http.StatusOK,
			header: map[string]string{"Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-cache", "X-Tiiny-Served-By": "local:default-model"},
			events: rvcEvents(rvcJoin(
				rvcOpening("default-model"),
				rvcMessageOpen(0),
				[]string{
					rvcTextDelta(0, "Checking."),
					weather.open(1), weather.delta(1, weather.args),
					clock.open(2), clock.delta(2, clock.args),
				},
				rvcMessageClose(0, "Checking."), weather.close(1), clock.close(2),
				[]string{rvcCompleted("default-model", `{"input_tokens":2,"output_tokens":1,"total_tokens":3}`,
					rvcMessageItem("Checking."), weather.json("completed", weather.args), clock.json("completed", clock.args))},
			)...),
		},
		usage: rvcUsage{requests: 1, prompt: 2, completion: 1, total: 3},
	}
}

// A finish reason marks the reply complete even without a [DONE] line.
func rvcFinishWithoutDoneStreamCase() rvcCase {
	upstream := rvcSSEBody(
		`data: {"choices":[{"delta":{"content":"All of it."}}]}`,
		``,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
	)
	return rvcStreamCase("finish reason without DONE", upstream, rvcUsage{}, rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, "All of it.")},
		rvcMessageClose(0, "All of it."),
		[]string{rvcCompleted("test-model", "", rvcMessageItem("All of it."))},
	))
}

func rvcFailed(model, message string) string {
	return fmt.Sprintf(`{"type":"response.failed","response":{"id":"resp_GEN1","object":"response","created_at":0,"status":"failed","model":%q,"output":[],
		"error":{"code":"upstream_stream_error","message":%q}}}`, model, message)
}

// A streaming request that the upstream answers with a broken JSON body is
// refused before any event is sent.
func rvcBrokenJSONReplyStreamCase() rvcCase {
	return rvcCase{
		name:     "upstream answers a streaming request with broken JSON",
		body:     `{"model":"test-model","input":"Hello","stream":true}`,
		replies:  []rvcReply{{body: `{"choices":`}},
		upstream: rvcWantUpstream{bodies: []string{rvcStreamChat}},
		want: rvcErrorWant(http.StatusBadGateway,
			`{"error":{"code":"http_502","message":"unexpected end of JSON input","type":"server_error"}}`),
	}
}

func TestResponsesViaChatStreaming(t *testing.T) {
	runRVCCases(t, []rvcCase{
		rvcTextStreamCase(),
		rvcToolStreamCase(),
		rvcMixedStreamCase(),
		rvcToolThenTextStreamCase(),
		rvcEmptyStreamCase(),
		rvcFinishWithoutDoneStreamCase(),
		rvcJSONReplyStreamCase(),
		rvcBrokenJSONReplyStreamCase(),
	})
}

// Finish reason "length" means the reply was cut at the token limit, which
// the Responses API reports as "incomplete", never as a finished answer.
func TestResponsesViaChatReplyCutAtTheTokenLimitIsIncomplete(t *testing.T) {
	const (
		chatReply = `{"choices":[{"message":{"role":"assistant","content":"Once upon a"},"finish_reason":"length"}],
			"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`
		usageJSON = `{"input_tokens":3,"output_tokens":4,"total_tokens":7}`
	)
	usage := rvcUsage{requests: 1, prompt: 3, completion: 4, total: 7}
	cutMessage := rvcCut(rvcMessageItem("Once upon a"))[0]
	events := rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, "Once upon a")},
		rvcCut(rvcMessageClose(0, "Once upon a")...),
		[]string{rvcIncomplete("test-model", usageJSON, cutMessage)},
	)
	jsonAsStream := rvcStreamCase("JSON reply to a streaming request", "", usage, events)
	jsonAsStream.replies = []rvcReply{{body: chatReply}}
	runRVCCases(t, []rvcCase{
		{
			name:     "non-streaming",
			body:     `{"model":"test-model","input":"Hello","max_output_tokens":4}`,
			replies:  []rvcReply{{body: chatReply}},
			upstream: rvcWantUpstream{bodies: []string{`{"model":"test-model","messages":[{"role":"user","content":"Hello"}],"max_tokens":4,"stream":false}`}},
			want: rvcWant{status: http.StatusOK, header: rvcJSONHeader, json: `{"id":"resp_GEN1","object":"response","created_at":0,
				"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"test-model",
				"output":[` + cutMessage + `],"output_text":"Once upon a","usage":` + usageJSON + `}`},
			usage: usage,
		},
		rvcStreamCase("streaming", rvcSSEBody(
			`data: {"choices":[{"delta":{"content":"Once upon a"}}]}`,
			``,
			`data: {"choices":[{"delta":{},"finish_reason":"length"}]}`,
			``,
			`data: {"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`,
			``,
			`data: [DONE]`,
		), usage, events),
		jsonAsStream,
	})
}

// The token limit cuts the last output item. Its status must say so: a client
// that runs a tool call as soon as the item is done must not take half of its
// arguments for a complete call. The items before it are complete.
func TestResponsesViaChatItemCutAtTheTokenLimitIsIncomplete(t *testing.T) {
	const (
		text      = "Looking it up."
		usageJSON = `{"input_tokens":3,"output_tokens":4,"total_tokens":7}`
		usageChat = `"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}`
		chatReply = `{"choices":[{"message":{"role":"assistant","content":"Looking it up.","tool_calls":[
			{"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Par"}}]},
			"finish_reason":"length"}],` + usageChat + `}`
	)
	usage := rvcUsage{requests: 1, prompt: 3, completion: 4, total: 7}
	call := rvcCall{"fc_GEN1", "call_abc", "get_weather", `{"city":"Par`}
	cutCall := call.json("incomplete", call.args)
	events := rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, text), call.open(1), call.delta(1, call.args)},
		rvcMessageClose(0, text),
		rvcCut(call.close(1)...),
		[]string{rvcIncomplete("test-model", usageJSON, rvcMessageItem(text), cutCall)},
	)
	jsonAsStream := rvcStreamCase("JSON reply to a streaming request", "", usage, events)
	jsonAsStream.replies = []rvcReply{{body: chatReply}}
	runRVCCases(t, []rvcCase{
		{
			name:     "non-streaming",
			body:     `{"model":"test-model","input":"Hello"}`,
			replies:  []rvcReply{{body: chatReply}},
			upstream: rvcChatFor("test-model"),
			want: rvcWant{status: http.StatusOK, header: rvcJSONHeader, json: `{"id":"resp_GEN1","object":"response","created_at":0,
				"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"test-model",
				"output":[` + rvcMessageItem(text) + "," + cutCall + `],"output_text":"Looking it up.","usage":` + usageJSON + `}`},
			usage: usage,
		},
		rvcStreamCase("streaming", rvcSSEBody(
			`data: {"choices":[{"delta":{"content":"Looking it up."}}]}`,
			``,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_abc","function":{"name":"get_weather","arguments":"{\"city\":\"Par"}}]}}]}`,
			``,
			`data: {"choices":[{"delta":{},"finish_reason":"length"}],`+usageChat+`}`,
			``,
			`data: [DONE]`,
		), usage, events),
		jsonAsStream,
	})
}

// rvcServeStream sends the standard streaming request and returns the reply
// plus how many disconnects of the given category it added to the counters.
func rvcServeStream(t *testing.T, upstreamSSE, category string) (*httptest.ResponseRecorder, *rvcUpstream, int64) {
	t.Helper()
	up := newRVCUpstream(t, rvcReply{header: rvcSSEReplyHeader, body: upstreamSSE})
	bridge := newRVCBridge(t, up, Config{TiinyAPIKey: rvcDeviceToken})
	before := disconnectStatsSnapshot()[category]
	rec := rvcServe(bridge, rvcRequest(`{"model":"test-model","input":"Hello","stream":true}`, nil))
	return rec, up, disconnectStatsSnapshot()[category] - before
}

// A stream that stops without [DONE] or a finish reason was cut short: the
// client is told it failed and the cut is counted as a disconnect.
func TestResponsesViaChatTruncatedStreamFails(t *testing.T) {
	upstream := rvcSSEBody(`data: {"choices":[{"delta":{"content":"Half an ans"}}]}`, ``)

	rec, up, disconnects := rvcServeStream(t, upstream, "unexpected_eof")

	assertRVCResponse(t, rec, up, rvcWant{status: http.StatusOK, header: rvcSSEWantHeader, events: rvcEvents(rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, "Half an ans"), rvcFailed("test-model", "upstream stream ended before completion")},
	)...)})
	if disconnects != 1 {
		t.Errorf("unexpected_eof disconnects recorded = %d, want 1", disconnects)
	}
}

// A model server that fails after the 200 headers reports it as an error
// chunk, usually followed by [DONE]. The client gets that error, never a
// completed reply, and the failure is logged.
func TestResponsesViaChatUpstreamErrorChunkFailsTheStream(t *testing.T) {
	errorChunk := []string{`data: {"error":{"message":"NPU out of memory","type":"server_error","code":500}}`, ``, `data: [DONE]`}
	failed := rvcFailed("test-model", "upstream error: NPU out of memory")
	cases := []struct {
		name     string
		upstream []string
		events   []string
	}{
		{"before any text", errorChunk, rvcJoin(rvcOpening("test-model"), []string{failed})},
		{
			"after some text",
			rvcJoin([]string{`data: {"choices":[{"delta":{"content":"Half an ans"}}]}`, ``}, errorChunk),
			rvcJoin(rvcOpening("test-model"), rvcMessageOpen(0), []string{rvcTextDelta(0, "Half an ans"), failed}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, up, disconnects := rvcServeStream(t, rvcSSEBody(tc.upstream...), "io_error")
			assertRVCResponse(t, rec, up, rvcWant{status: http.StatusOK, header: rvcSSEWantHeader, events: rvcEvents(tc.events...)})
			if disconnects != 1 {
				t.Errorf("io_error disconnects recorded = %d, want 1", disconnects)
			}
		})
	}
}

// An upstream line beyond the 4 MB scanner limit ends the stream as failed.
func TestResponsesViaChatOverlongStreamLineFails(t *testing.T) {
	upstream := rvcSSEBody(
		`data: {"choices":[{"delta":{"content":"Start"}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"`+strings.Repeat("x", 4*1024*1024)+`"}}]}`,
		``,
		`data: [DONE]`,
	)

	rec, up, disconnects := rvcServeStream(t, upstream, "io_error")

	assertRVCResponse(t, rec, up, rvcWant{status: http.StatusOK, header: rvcSSEWantHeader, events: rvcEvents(rvcJoin(
		rvcOpening("test-model"),
		rvcMessageOpen(0),
		[]string{rvcTextDelta(0, "Start"), rvcFailed("test-model", "upstream stream could not be read: bufio.Scanner: token too long")},
	)...)})
	if disconnects != 1 {
		t.Errorf("io_error disconnects recorded = %d, want 1", disconnects)
	}
}
