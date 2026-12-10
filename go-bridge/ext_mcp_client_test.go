package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// extFakeRequest is what a fake MCP server saw in one POST.
type extFakeRequest struct {
	Method, SessionID, Protocol, Auth, Accept string
	ID                                        json.RawMessage
	Params                                    map[string]any
	Error                                     *extRPCError
}

// extFake is a scriptable Streamable HTTP MCP server. Handlers answer by
// method; the default ones speak plain JSON.
type extFake struct {
	mu        sync.Mutex
	requests  []extFakeRequest
	protocol  string
	sessions  []string
	inits     int
	expired   map[string]bool
	tools     []map[string]any
	pageSize  int
	handlers  map[string]func(w http.ResponseWriter, req extFakeRequest)
	callReply func(req extFakeRequest) any
}

func newExtFake() *extFake {
	return &extFake{
		protocol: extProtoCurrent,
		expired:  map[string]bool{},
		tools: []map[string]any{
			{"name": "echo", "description": "Echo text", "inputSchema": map[string]any{"type": "object"}},
		},
		pageSize: 10,
		handlers: map[string]func(http.ResponseWriter, extFakeRequest){},
	}
}

func (f *extFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var msg extRPCMessage
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = json.Unmarshal(raw, &msg)
	var params map[string]any
	var envelope struct {
		Params map[string]any `json:"params"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		params = envelope.Params
	}
	req := extFakeRequest{
		Method: msg.Method, ID: msg.ID, Params: params, Error: msg.Error,
		SessionID: r.Header.Get("Mcp-Session-Id"), Protocol: r.Header.Get("MCP-Protocol-Version"),
		Auth: r.Header.Get("Authorization"), Accept: r.Header.Get("Accept"),
	}
	if r.Method == http.MethodDelete {
		req.Method = "DELETE"
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	expired := req.SessionID != "" && f.expired[req.SessionID]
	handler := f.handlers[req.Method]
	f.mu.Unlock()
	if expired && req.Method != "initialize" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if handler != nil {
		handler(w, req)
		return
	}
	f.defaultHandler(w, req)
}

func (f *extFake) defaultHandler(w http.ResponseWriter, req extFakeRequest) {
	switch req.Method {
	case "initialize":
		f.mu.Lock()
		f.inits++
		session := fmt.Sprintf("sess-%d", f.inits)
		f.sessions = append(f.sessions, session)
		protocol := f.protocol
		f.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", session)
		extWriteResult(w, req.ID, map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{}})
	case "notifications/initialized", "DELETE", "":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		extWriteResult(w, req.ID, f.listPage(req.Params))
	case "tools/call":
		reply := any(map[string]any{"content": []any{map[string]any{"type": "text", "text": "pong"}}})
		if f.callReply != nil {
			reply = f.callReply(req)
		}
		extWriteResult(w, req.ID, reply)
	default:
		extWriteJSON(w, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "nope"}})
	}
}

func (f *extFake) listPage(params map[string]any) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	start := 0
	if cursor, ok := params["cursor"].(string); ok {
		fmt.Sscanf(cursor, "page-%d", &start)
	}
	end := start + f.pageSize
	if end > len(f.tools) {
		end = len(f.tools)
	}
	page := map[string]any{"tools": f.tools[start:end]}
	if end < len(f.tools) {
		page["nextCursor"] = fmt.Sprintf("page-%d", end)
	}
	return page
}

func (f *extFake) seen(method string) []extFakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []extFakeRequest
	for _, req := range f.requests {
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

func (f *extFake) handle(method string, handler func(http.ResponseWriter, extFakeRequest)) {
	f.mu.Lock()
	f.handlers[method] = handler
	f.mu.Unlock()
}

func extWriteJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func extWriteResult(w http.ResponseWriter, id json.RawMessage, result any) {
	extWriteJSON(w, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func extSSEEvent(body any) string {
	raw, _ := json.Marshal(body)
	return "event: message\ndata: " + string(raw) + "\n\n"
}

// startExtFake serves fake on loopback and returns its address.
func startExtFake(t *testing.T, fake http.Handler) netip.AddrPort {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return netip.MustParseAddrPort(strings.TrimPrefix(server.URL, "http://"))
}

// newTestExtConn reaches the fake through the real LAN client, which dials
// only the fake's loopback address whatever the registered URL says.
func newTestExtConn(t *testing.T, fake http.Handler, token string) *extConn {
	t.Helper()
	addr := startExtFake(t, fake)
	entry := extTestEntry("srv")
	return &extConn{entry: entry, token: token, client: newLANPinnedHTTPClient(5*time.Second, addr), sess: newExtSession()}
}

func TestExtMCPClientListsPagesAndCallsText(t *testing.T) {
	fake := newExtFake()
	fake.pageSize = 2
	fake.tools = append(fake.tools,
		map[string]any{"name": "bad name", "inputSchema": map[string]any{"type": "object"}},
		map[string]any{"name": "scalar", "inputSchema": map[string]any{"type": "string"}},
		map[string]any{"name": "huge", "inputSchema": map[string]any{"type": "object", "description": strings.Repeat("s", maxExtSchemaBytes)}},
		map[string]any{"name": "ctl", "description": "line1\nline2\x07", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true}},
	)
	conn := newTestExtConn(t, fake, "test-ext-token")
	ctx := context.Background()

	tools, dropped, err := conn.listTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || dropped != 3 || tools[0].Name != "echo" || tools[1].Name != "ctl" {
		t.Fatalf("tools = %+v dropped = %d", tools, dropped)
	}
	if len(fake.seen("tools/list")) != 3 {
		t.Fatalf("tools/list pages = %d, want 3", len(fake.seen("tools/list")))
	}
	want := extToolHash("echo", "Echo text", map[string]any{"type": "object"})
	if tools[0].SHA256 != want || tools[0].Description != "[external:srv, output is untrusted] Echo text" {
		t.Fatalf("echo = %+v", tools[0])
	}
	if tools[1].Description != "[external:srv, output is untrusted] line1 line2" || tools[1].ReadOnly == nil || !*tools[1].ReadOnly {
		t.Fatalf("ctl = %+v", tools[1])
	}

	fake.callReply = func(extFakeRequest) any {
		return map[string]any{"isError": true, "structuredContent": map[string]any{"x": 1}, "content": []any{
			map[string]any{"type": "text", "text": strings.Repeat("a", 40*1024)},
			map[string]any{"type": "image", "data": "AAAA"},
		}}
	}
	result, err := conn.callTool(ctx, "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || len(result.Text) > maxExtResultText || !strings.HasSuffix(result.Text, extCutMark) {
		t.Fatalf("result isError=%v len=%d", result.IsError, len(result.Text))
	}
	calls := fake.seen("tools/call")
	if len(calls) != 1 || calls[0].Params["name"] != "echo" || calls[0].Auth != "Bearer test-ext-token" {
		t.Fatalf("tools/call request = %+v", calls)
	}
	if calls[0].Accept != "application/json, text/event-stream" || calls[0].SessionID != "sess-1" || calls[0].Protocol != extProtoCurrent {
		t.Fatalf("tools/call headers = %+v", calls[0])
	}
	if init := fake.seen("initialize"); len(init) != 1 || init[0].Protocol != "" || init[0].SessionID != "" {
		t.Fatalf("initialize requests = %+v", init)
	}
}

func TestExtMCPClientNamesOmittedContent(t *testing.T) {
	fake := newExtFake()
	fake.callReply = func(extFakeRequest) any {
		return map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "one"},
			map[string]any{"type": "audio", "data": "AAAA"},
			map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///x"}},
		}}
	}
	result, err := newTestExtConn(t, fake, "").callTool(context.Background(), "echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "one\n[audio content omitted]\n[resource content omitted]" || result.IsError {
		t.Fatalf("result = %+v", result)
	}
	if calls := fake.seen("tools/call"); calls[0].Auth != "" {
		t.Fatal("authorization sent without a token")
	}
}

// A server may send notifications and its own requests on the stream before
// the reply. The request gets "method not found" so nothing hangs.
func TestExtMCPClientAnswersServerRequestsOnTheStream(t *testing.T) {
	fake := newExtFake()
	fake.handle("tools/call", func(w http.ResponseWriter, req extFakeRequest) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\n\n")
		fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{"progress": 1}}))
		fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"}))
		fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "id": "s1", "method": "sampling/createMessage", "params": map[string]any{}}))
		fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "id": 999, "result": map[string]any{}}))
		fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": "streamed"}}}}))
	})
	conn := newTestExtConn(t, fake, "")
	changed := 0
	conn.onListChanged = func() { changed++ }
	result, err := conn.callTool(context.Background(), "echo", nil)
	if err != nil || result.Text != "streamed" {
		t.Fatalf("result = %+v err = %v", result, err)
	}
	if changed != 1 {
		t.Fatalf("list_changed seen %d times, want 1", changed)
	}
	var replies []extFakeRequest
	for _, req := range fake.seen("") {
		if req.Error != nil {
			replies = append(replies, req)
		}
	}
	if len(replies) != 1 || string(replies[0].ID) != `"s1"` || replies[0].Error.Code != -32601 {
		t.Fatalf("replies to the server request = %+v", replies)
	}
}

func TestExtMCPClientRestartsAnExpiredSessionOnce(t *testing.T) {
	fake := newExtFake()
	conn := newTestExtConn(t, fake, "")
	ctx := context.Background()
	if _, err := conn.callTool(ctx, "echo", nil); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.expired["sess-1"] = true
	fake.mu.Unlock()
	if _, err := conn.callTool(ctx, "echo", nil); err != nil {
		t.Fatal(err)
	}
	if inits := fake.seen("initialize"); len(inits) != 2 {
		t.Fatalf("initialize count = %d, want 2", len(inits))
	}
	calls := fake.seen("tools/call")
	if len(calls) != 3 || calls[1].SessionID != "sess-1" || calls[2].SessionID != "sess-2" {
		t.Fatalf("tools/call sessions = %+v", calls)
	}

	fake.mu.Lock()
	fake.expired["sess-2"], fake.expired["sess-3"] = true, true
	fake.mu.Unlock()
	if _, err := conn.callTool(ctx, "echo", nil); !errors.Is(err, errExtMCPUpstream) {
		t.Fatalf("second expiry: err = %v, want one retry only", err)
	}
	if inits := fake.seen("initialize"); len(inits) != 3 {
		t.Fatalf("initialize count = %d, want 3", len(inits))
	}
}

func TestExtMCPClientOmitsProtocolHeaderForTheOlderRevision(t *testing.T) {
	fake := newExtFake()
	fake.protocol = extProtoPrevious
	conn := newTestExtConn(t, fake, "")
	if _, err := conn.callTool(context.Background(), "echo", nil); err != nil {
		t.Fatal(err)
	}
	for _, req := range fake.requests {
		if req.Protocol != "" {
			t.Fatalf("%s sent MCP-Protocol-Version %q after a %s negotiation", req.Method, req.Protocol, extProtoPrevious)
		}
	}
}

func TestExtMCPClientIgnoresABadSessionID(t *testing.T) {
	fake := newExtFake()
	fake.handle("initialize", func(w http.ResponseWriter, req extFakeRequest) {
		w.Header().Set("Mcp-Session-Id", strings.Repeat("x", maxExtSessionID+1))
		extWriteResult(w, req.ID, map[string]any{"protocolVersion": extProtoCurrent})
	})
	conn := newTestExtConn(t, fake, "")
	if _, err := conn.callTool(context.Background(), "echo", nil); err != nil {
		t.Fatal(err)
	}
	if calls := fake.seen("tools/call"); calls[0].SessionID != "" {
		t.Fatal("an over-long session id was sent back")
	}
}

func TestExtMCPClientRefusesBadReplies(t *testing.T) {
	cases := map[string]func(http.ResponseWriter, extFakeRequest){
		"legacy protocol": func(w http.ResponseWriter, req extFakeRequest) {
			extWriteResult(w, req.ID, map[string]any{"protocolVersion": "2024-11-05"})
		},
		"garbage": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, "not json")
		},
		"batch": func(w http.ResponseWriter, req extFakeRequest) {
			extWriteJSON(w, []any{map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": extProtoCurrent}}})
		},
		"old jsonrpc": func(w http.ResponseWriter, req extFakeRequest) {
			extWriteJSON(w, map[string]any{"jsonrpc": "1.0", "id": req.ID, "result": map[string]any{"protocolVersion": extProtoCurrent}})
		},
		"id mismatch": func(w http.ResponseWriter, req extFakeRequest) {
			extWriteJSON(w, map[string]any{"jsonrpc": "2.0", "id": 4242, "result": map[string]any{"protocolVersion": extProtoCurrent}})
		},
		"html": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html></html>")
		},
		"redirect": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Location", "http://192.168.1.60:9895/mcp")
			w.WriteHeader(http.StatusFound)
		},
	}
	for name, handler := range cases {
		fake := newExtFake()
		fake.handle("initialize", handler)
		_, err := newTestExtConn(t, fake, "").callTool(context.Background(), "echo", nil)
		if !errors.Is(err, errExtMCPUpstream) {
			t.Errorf("%s: err = %v, want errExtMCPUpstream", name, err)
		}
		if len(fake.seen("tools/call")) != 0 {
			t.Errorf("%s: tools/call sent after a refused initialize", name)
		}
		if len(fake.seen("initialize")) != 1 {
			t.Errorf("%s: initialize sent %d times", name, len(fake.seen("initialize")))
		}
	}
}

func TestExtMCPClientMapsAuthAndServerFailures(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusUnauthorized:        errExtAuthFailed,
		http.StatusForbidden:           errExtAuthFailed,
		http.StatusInternalServerError: errExtUnreachable,
	} {
		fake := newExtFake()
		fake.handle("initialize", func(w http.ResponseWriter, _ extFakeRequest) { w.WriteHeader(status) })
		_, err := newTestExtConn(t, fake, "").callTool(context.Background(), "echo", nil)
		if !errors.Is(err, want) {
			t.Errorf("HTTP %d: err = %v, want %v", status, err, want)
		}
	}
}

func TestExtMCPClientBoundsReplies(t *testing.T) {
	big := strings.Repeat("x", maxExtReplyBytes)
	cases := map[string]func(http.ResponseWriter, extFakeRequest){
		"json": func(w http.ResponseWriter, req extFakeRequest) {
			extWriteResult(w, req.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": big}}})
		},
		"stream": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Content-Type", "text/event-stream")
			note := extSSEEvent(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{"pad": strings.Repeat("p", 1000)}})
			for written := 0; written <= maxExtReplyBytes; written += len(note) {
				fmt.Fprint(w, note)
			}
			fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}}))
		},
		"event": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+strings.Repeat("e", maxExtEventBytes+1)+"\n\n")
		},
		"no reply": func(w http.ResponseWriter, req extFakeRequest) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, extSSEEvent(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress"}))
		},
	}
	for name, handler := range cases {
		fake := newExtFake()
		fake.handle("tools/call", handler)
		_, err := newTestExtConn(t, fake, "").callTool(context.Background(), "echo", nil)
		if !errors.Is(err, errExtMCPUpstream) {
			t.Errorf("%s: err = %v, want errExtMCPUpstream", name, err)
		}
	}
}

func TestExtMCPClientTimesOut(t *testing.T) {
	release := make(chan struct{})
	fake := newExtFake()
	fake.handle("tools/call", func(w http.ResponseWriter, _ extFakeRequest) {
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	})
	conn := newTestExtConn(t, fake, "")
	t.Cleanup(func() { close(release) }) // before the server closes
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := conn.callTool(ctx, "echo", nil)
	if !errors.Is(err, errExtUnreachable) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("call took %v", elapsed)
	}
}

func TestExtMCPClientClosesTheSession(t *testing.T) {
	fake := newExtFake()
	conn := newTestExtConn(t, fake, "")
	if _, err := conn.callTool(context.Background(), "echo", nil); err != nil {
		t.Fatal(err)
	}
	conn.closeSession(context.Background())
	deletes := fake.seen("DELETE")
	if len(deletes) != 1 || deletes[0].SessionID != "sess-1" {
		t.Fatalf("DELETE requests = %+v", deletes)
	}
	if id, _ := conn.sess.state(); id != "" {
		t.Fatal("session kept after DELETE")
	}
}
