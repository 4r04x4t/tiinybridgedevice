package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// The bridge is a small MCP client that speaks only Streamable HTTP. It
// offers the newest protocol version and accepts one older revision; the
// legacy HTTP+SSE transport (2024-11-05) is refused.
const (
	extProtoCurrent  = "2025-06-18"
	extProtoPrevious = "2025-03-26"

	maxExtReplyBytes    = 128 * 1024
	maxExtEventBytes    = 64 * 1024
	maxExtListPages     = 4
	maxExtListTools     = 32
	maxExtSchemaBytes   = 2 * 1024
	maxExtDescBytes     = 512
	maxExtCursorBytes   = 1024
	maxExtSessionID     = 128
	maxExtErrorText     = 256
	maxExtResultText    = 32 * 1024
	extServerReplyLimit = 5 * time.Second
)

var (
	errExtUnreachable = fmt.Errorf("%w: server unreachable", errExtMCPUpstream)
	errExtAuthFailed  = fmt.Errorf("%w: authentication failed", errExtMCPUpstream)
	// errExtCallTimeout: the request reached the server and the reply did not
	// come in time. It is a per-call error and does not back off the server.
	errExtCallTimeout    = fmt.Errorf("%w: tool timed out", errExtMCPUpstream)
	errExtSessionExpired = errors.New("session expired")
)

func extUpstream(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errExtMCPUpstream, fmt.Sprintf(format, args...))
}

// extSession is the per-server protocol state. It lives in memory only.
// lock lets one exchange at a time use the session.
type extSession struct {
	lock     chan struct{}
	mu       sync.Mutex
	id       string
	protocol string
	nextID   int64
}

func newExtSession() *extSession { return &extSession{lock: make(chan struct{}, 1)} }

func (s *extSession) acquire(ctx context.Context) error {
	select {
	case s.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return extUpstream("timed out waiting for the server session")
	}
}

func (s *extSession) release() { <-s.lock }

func (s *extSession) state() (id, protocol string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.protocol
}

func (s *extSession) set(id, protocol string) {
	s.mu.Lock()
	s.id, s.protocol = id, protocol
	s.mu.Unlock()
}

func (s *extSession) next() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	return s.nextID
}

// extConn is one use of a server: its entry, token, client and session.
type extConn struct {
	entry         extServerEntry
	token         string
	client        *http.Client
	sess          *extSession
	onListChanged func()
}

type extRPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

type extRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *extRPCError    `json:"error,omitempty"`
}

// call sends one request under the session lock, starting a session first
// when none is held. A 404 while a session is held means the server forgot
// it: start a new one and retry once.
func (c *extConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := c.sess.acquire(ctx); err != nil {
		return nil, err
	}
	defer c.sess.release()
	if _, protocol := c.sess.state(); protocol == "" {
		if err := c.initialize(ctx); err != nil {
			return nil, err
		}
	}
	result, _, err := c.exchange(ctx, method, params)
	if !errors.Is(err, errExtSessionExpired) {
		return result, err
	}
	c.sess.set("", "")
	if err := c.initialize(ctx); err != nil {
		return nil, err
	}
	result, _, err = c.exchange(ctx, method, params)
	if errors.Is(err, errExtSessionExpired) {
		return nil, extUpstream("session expired again")
	}
	return result, err
}

func (c *extConn) initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": extProtoCurrent,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "tiiny-bridge", "version": bridgeVersion},
	}
	result, header, err := c.exchange(ctx, "initialize", params)
	if errors.Is(err, errExtSessionExpired) {
		return extUpstream("HTTP 404")
	}
	if err != nil {
		return err
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(result, &init) != nil {
		return extUpstream("initialize reply is not valid")
	}
	if init.ProtocolVersion != extProtoCurrent && init.ProtocolVersion != extProtoPrevious {
		return extUpstream("unsupported protocol version %q", extSanitizeText(init.ProtocolVersion, 32))
	}
	sessionID := header.Get("Mcp-Session-Id")
	if !validExtSessionID(sessionID) {
		sessionID = ""
	}
	c.sess.set(sessionID, init.ProtocolVersion)
	return c.notify(ctx, "notifications/initialized")
}

// validExtSessionID accepts 1-128 visible ASCII bytes; anything else is
// ignored and the bridge goes on without a session id.
func validExtSessionID(id string) bool {
	if id == "" || len(id) > maxExtSessionID {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// notify posts a notification; any 2xx is accepted.
func (c *extConn) notify(ctx context.Context, method string) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	resp, err := c.send(ctx, http.MethodPost, body)
	if err != nil {
		return err
	}
	defer extDrain(resp)
	return extCheckStatus(resp, false)
}

// exchange posts one request and reads the response with the same id.
func (c *extConn) exchange(ctx context.Context, method string, params any) (json.RawMessage, http.Header, error) {
	id := c.sess.next()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, nil, extUpstream("request could not be encoded")
	}
	resp, err := c.send(ctx, http.MethodPost, body)
	if err != nil {
		return nil, nil, err
	}
	defer extDrain(resp)
	sessionID, _ := c.sess.state()
	if err := extCheckStatus(resp, sessionID != ""); err != nil {
		return nil, nil, err
	}
	msg, err := c.readReply(ctx, resp, id)
	if err != nil {
		return nil, nil, err
	}
	if msg.Error != nil {
		return nil, nil, extUpstream("server error %d: %s", msg.Error.Code, extSanitizeText(msg.Error.Message, maxExtErrorText))
	}
	return msg.Result, resp.Header, nil
}

// send builds and sends one request with the session headers.
func (c *extConn) send(ctx context.Context, method string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.entry.URL, bytes.NewReader(body))
	if err != nil {
		return nil, extUpstream("request could not be built")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	sessionID, protocol := c.sess.state()
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	if protocol == extProtoCurrent {
		req.Header.Set("MCP-Protocol-Version", extProtoCurrent)
	}
	// Whether the request was written decides the error class: a failure
	// before that is a connect failure, a timeout after it is per call.
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) }}
	resp, err := c.client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		return nil, extTransportError(err, sent.Load())
	}
	return resp, nil
}

// extTransportError keeps the cause class only; the URL and the dial error
// text stay out of the reply. Only a failure before the request was sent
// (dial, connect, TLS) makes the server unreachable; once the server has the
// request, a deadline is a per-call timeout and other errors are per call too.
func extTransportError(err error, sent bool) error {
	var netErr net.Error
	timedOut := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
	switch {
	case errors.Is(err, context.Canceled):
		return extUpstream("request cancelled")
	case !sent && timedOut:
		return fmt.Errorf("%w (connect timed out)", errExtUnreachable)
	case !sent:
		return errExtUnreachable
	case timedOut:
		return errExtCallTimeout
	}
	return extUpstream("connection lost")
}

// extCheckStatus maps the HTTP status. A 404 with a session held is the
// spec's "session expired"; a redirect is never followed.
func extCheckStatus(resp *http.Response, sessionHeld bool) error {
	status := resp.StatusCode
	switch {
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		return extUpstream("redirect refused")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errExtAuthFailed
	case status == http.StatusNotFound && sessionHeld:
		return errExtSessionExpired
	case status >= 500:
		return fmt.Errorf("%w (HTTP %d)", errExtUnreachable, status)
	}
	return extUpstream("HTTP %d", status)
}

func extDrain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

// readReply reads a JSON or event-stream reply, bounded either way.
func (c *extConn) readReply(ctx context.Context, resp *http.Response, id int64) (extRPCMessage, error) {
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json":
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxExtReplyBytes+1))
		if err != nil {
			return extRPCMessage{}, extTransportError(err, true)
		}
		if len(raw) > maxExtReplyBytes {
			return extRPCMessage{}, extUpstream("reply larger than %d KiB", maxExtReplyBytes/1024)
		}
		msg, err := decodeExtMessage(raw)
		if err == nil && (msg.Method != "" || !extIDEquals(msg.ID, id)) {
			err = extUpstream("reply id does not match the request")
		}
		return msg, err
	case "text/event-stream":
		return readExtSSE(resp.Body, id, func(msg extRPCMessage) { c.onServerMessage(ctx, msg) })
	}
	return extRPCMessage{}, extUpstream("unexpected reply content type")
}

// decodeExtMessage decodes one JSON-RPC 2.0 message; batches are refused.
func decodeExtMessage(raw []byte) (extRPCMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return extRPCMessage{}, extUpstream("batch replies are not supported")
	}
	var msg extRPCMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil || msg.JSONRPC != "2.0" {
		return extRPCMessage{}, extUpstream("reply is not JSON-RPC 2.0")
	}
	return msg, nil
}

func extIDEquals(raw json.RawMessage, id int64) bool {
	got, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 64)
	return err == nil && got == id
}

// onServerMessage handles what a server sends on the stream besides our
// reply. A request (sampling, elicitation, roots) gets "method not found" so
// the server does not wait for it; notifications are ignored except
// tools/list_changed.
func (c *extConn) onServerMessage(ctx context.Context, msg extRPCMessage) {
	if len(msg.ID) > 0 && string(msg.ID) != "null" {
		c.replyNotSupported(ctx, msg.ID)
		return
	}
	if msg.Method == "notifications/tools/list_changed" && c.onListChanged != nil {
		c.onListChanged()
	}
}

func (c *extConn) replyNotSupported(ctx context.Context, id json.RawMessage) {
	ctx, cancel := context.WithTimeout(ctx, extServerReplyLimit)
	defer cancel()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32601, "message": "not supported"},
	})
	if err != nil {
		return
	}
	if resp, err := c.send(ctx, http.MethodPost, body); err == nil {
		extDrain(resp)
	}
}

// closeSession ends a held session with DELETE, best effort.
func (c *extConn) closeSession(ctx context.Context) {
	if sessionID, _ := c.sess.state(); sessionID == "" {
		return
	}
	if resp, err := c.send(ctx, http.MethodDelete, nil); err == nil {
		extDrain(resp)
	}
	c.sess.set("", "")
}

// extSanitizeText keeps remote text short and free of control characters.
func extSanitizeText(text string, limit int) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	if len(clean) > limit {
		clean = strings.ToValidUTF8(clean[:limit], "")
	}
	return clean
}

// extListedTool is one offered tool after the checks: sanitized text,
// compact schema and the hash of the raw definition.
type extListedTool struct {
	Name        string
	Description string
	Schema      []byte
	SHA256      string
	ReadOnly    *bool
}

// listTools follows nextCursor for at most 4 pages and considers at most 32
// tools. A tool with a bad name or schema is dropped and counted.
func (c *extConn) listTools(ctx context.Context) ([]extListedTool, int, error) {
	var tools []extListedTool
	dropped, considered, cursor := 0, 0, ""
	for page := 0; page < maxExtListPages && considered < maxExtListTools; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, 0, err
		}
		var reply struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &reply) != nil {
			return nil, 0, extUpstream("tools/list reply is not valid")
		}
		for _, item := range reply.Tools {
			if considered >= maxExtListTools {
				dropped++
				continue
			}
			considered++
			if tool, ok := parseExtTool(c.entry.Name, item); ok {
				tools = append(tools, tool)
			} else {
				dropped++
			}
		}
		if reply.NextCursor == "" || len(reply.NextCursor) > maxExtCursorBytes {
			break
		}
		cursor = reply.NextCursor
	}
	return tools, dropped, nil
}

func parseExtTool(server string, raw json.RawMessage) (extListedTool, bool) {
	var tool struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
		Annotations struct {
			ReadOnlyHint *bool `json:"readOnlyHint"`
		} `json:"annotations"`
	}
	if json.Unmarshal(raw, &tool) != nil || !extToolNameRE.MatchString(tool.Name) {
		return extListedTool{}, false
	}
	var compact bytes.Buffer
	if json.Compact(&compact, tool.InputSchema) != nil || compact.Len() > maxExtSchemaBytes {
		return extListedTool{}, false
	}
	var schema map[string]any
	if json.Unmarshal(compact.Bytes(), &schema) != nil || schema["type"] != "object" {
		return extListedTool{}, false
	}
	return extListedTool{
		Name:        tool.Name,
		Description: sanitizeExtDescription(server, tool.Description),
		Schema:      compact.Bytes(),
		SHA256:      extToolHash(tool.Name, tool.Description, schema),
		ReadOnly:    tool.Annotations.ReadOnlyHint,
	}, true
}

// extToolHash is the pin of a definition: sha256 over the canonical JSON of
// the raw name, description and input schema.
func extToolHash(name, description string, schema any) string {
	raw, _ := json.Marshal(map[string]any{"name": name, "description": description, "inputSchema": schema})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sanitizeExtDescription(server, description string) string {
	return "[external:" + server + ", output is untrusted] " + extSanitizeText(description, maxExtDescBytes)
}

// callTool runs tools/call and keeps only text content.
func (c *extConn) callTool(ctx context.Context, tool string, args map[string]any) (extCallResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return extCallResult{}, err
	}
	return mapExtCallResult(raw)
}

// mapExtCallResult joins text items and names the others; structured
// content is dropped and isError is forwarded. The text is capped at 32 KiB.
func mapExtCallResult(raw json.RawMessage) (extCallResult, error) {
	var reply struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return extCallResult{}, extUpstream("tools/call reply is not valid")
	}
	var text strings.Builder
	for i, item := range reply.Content {
		if text.Len() > maxExtResultText {
			break
		}
		if i > 0 {
			text.WriteByte('\n')
		}
		if item.Type == "text" {
			text.WriteString(item.Text)
		} else {
			text.WriteString("[" + extSanitizeText(item.Type, 16) + " content omitted]")
		}
	}
	return extCallResult{Text: extClip(text.String(), maxExtResultText), IsError: reply.IsError}, nil
}

const extCutMark = "\n[output truncated]"

// extClip cuts text to at most limit bytes on a rune boundary, mark included.
func extClip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit-len(extCutMark)], "") + extCutMark
}
