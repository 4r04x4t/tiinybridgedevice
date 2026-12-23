package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type cloudRouteTarget struct {
	base     *url.URL
	provider string
	path     string
	apiKey   string
}

var cloudAllowedPaths = map[string]bool{
	"/v1/chat/completions":                true,
	"/v1/responses":                       true,
	"/v1/completions":                     true,
	"/v1/embeddings":                      true,
	"/v1/models":                          true,
	"/anthropic/v1/messages":              true,
	"/anthropic/v1/messages/count_tokens": true,
	"/anthropic/v1/models":                true,
}

func (b *Bridge) cloudTarget(r *http.Request) (cloudRouteTarget, error) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/anthropic/"), strings.HasPrefix(strings.ToLower(r.Host), "anthropic."):
		base, err := url.Parse(strings.TrimRight(b.cfg.CloudAnthropicUpstream, "/"))
		if err != nil || base.Scheme == "" || base.Host == "" {
			return cloudRouteTarget{}, fmt.Errorf("cloud Anthropic upstream is not configured")
		}
		return cloudRouteTarget{
			base:     base,
			provider: "anthropic",
			path:     strings.TrimPrefix(r.URL.Path, "/anthropic"),
			apiKey:   b.cfg.CloudAnthropicAPIKey,
		}, nil
	case r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/"), strings.HasPrefix(strings.ToLower(r.Host), "openai."):
		base, err := url.Parse(strings.TrimRight(b.cfg.CloudOpenAIUpstream, "/"))
		if err != nil || base.Scheme == "" || base.Host == "" {
			return cloudRouteTarget{}, fmt.Errorf("cloud OpenAI upstream is not configured")
		}
		return cloudRouteTarget{
			base:     base,
			provider: "openai",
			path:     r.URL.Path,
			apiKey:   b.cfg.CloudOpenAIAPIKey,
		}, nil
	default:
		return cloudRouteTarget{}, fmt.Errorf("cloud routing is unsupported for %s", r.URL.Path)
	}
}

func (b *Bridge) cloudHTTPClient(base *url.URL) *http.Client {
	client := *b.httpClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if !strings.EqualFold(req.URL.Scheme, base.Scheme) || !strings.EqualFold(req.URL.Host, base.Host) {
			return fmt.Errorf("cloud redirect left configured origin")
		}
		return nil
	}
	return &client
}

func applyCloudHeaders(dst, src *http.Request, target cloudRouteTarget) {
	if ct := src.Header.Get("Content-Type"); ct != "" {
		dst.Header.Set("Content-Type", ct)
	}
	if accept := src.Header.Get("Accept"); accept != "" {
		dst.Header.Set("Accept", accept)
	}
	switch target.provider {
	case "anthropic":
		dst.Header.Set("x-api-key", target.apiKey)
		version := strings.TrimSpace(src.Header.Get("anthropic-version"))
		if version == "" {
			version = "2023-06-01"
		}
		dst.Header.Set("anthropic-version", version)
		// The body passes through unchanged; its beta fields need this header.
		for _, beta := range src.Header.Values("anthropic-beta") {
			dst.Header.Add("anthropic-beta", beta)
		}
	default:
		dst.Header.Set("Authorization", "Bearer "+target.apiKey)
	}
}

// copyAnthropicHeaders passes on the protocol headers of an Anthropic cloud
// reply, such as its rate limits.
func copyAnthropicHeaders(dst, src http.Header) {
	for name, values := range src {
		if strings.HasPrefix(strings.ToLower(name), "anthropic-") {
			dst[name] = append(dst[name], values...)
		}
	}
}

func (b *Bridge) applyLocalRouteAndCloudPassthrough(w http.ResponseWriter, r *http.Request, start time.Time) bool {
	if !cloudAllowedPaths[r.URL.Path] || !b.routesToCloud(r) {
		return false
	}
	if !b.clientAllowsCloud(r) {
		writeOpenAIError(w, http.StatusForbidden, "permission_error", "cloud_not_allowed", "this client token is not allowed to use cloud routing")
		recordAudit(r, "cloud_route", "denied", "scope")
		return true
	}
	if b.cloudDailyBudgetExceeded() {
		writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", "cloud_budget_exceeded", "daily cloud token budget is used up")
		recordAudit(r, "cloud_route", "denied", "budget")
		return true
	}
	target, err := b.cloudTarget(r)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "cloud_route_unsupported", err.Error())
		return true
	}
	if strings.TrimSpace(target.apiKey) == "" {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "cloud_api_key_missing", "cloud API key is not configured in bridge secrets")
		return true
	}

	targetURL := joinUpstreamURL(target.base, target.path, r.URL.RawQuery)
	body, contentLength, err := cloudRequestBody(r, target)
	if err != nil {
		if !writeCloudBodyTooLarge(w, r, err) {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "cloud_request_body", err.Error())
		}
		return true
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, body)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_request_error", err.Error())
		return true
	}
	applyCloudHeaders(upReq, r, target)
	upReq.ContentLength = contentLength

	resp, err := b.cloudHTTPClient(target.base).Do(upReq)
	if err != nil {
		if writeCloudBodyTooLarge(w, r, err) {
			return true
		}
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_upstream_error", err.Error())
		return true
	}
	defer resp.Body.Close()
	b.writeCloudResponse(w, r, resp, target.provider, start)
	return true
}

func (b *Bridge) writeCloudResponse(w http.ResponseWriter, r *http.Request, resp *http.Response, provider string, start time.Time) {
	contentType := resp.Header.Get("Content-Type")
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	if provider == "anthropic" {
		copyAnthropicHeaders(w.Header(), resp.Header)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(normalizeErrorBytes(resp.StatusCode, raw))
		return
	}
	if isStreamingContentType(contentType) {
		w.Header().Set("X-Tiiny-Served-By", "cloud:"+provider)
		w.WriteHeader(resp.StatusCode)
		b.copyCloudStream(w, r, resp.Body, start)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil {
		logDisconnect(r, start, "cloud_read", err)
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_read_error", err.Error())
		return
	}
	if len(raw) > 4*1024*1024 {
		err := fmt.Errorf("response exceeded 4 MiB")
		logDisconnect(r, start, "cloud_response_limit", err)
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "cloud_response_too_large", err.Error())
		return
	}
	if strings.Contains(contentType, "application/json") {
		if inTok, outTok, ok := parseCloudUsage(raw); ok {
			b.recordCloudUsage(r, inTok, outTok)
		}
		b.tokens.RecordClientUsageFromBytes(detectClientName(r), raw)
	}
	// Only a reply from the cloud model names its provider; error replies do not.
	w.Header().Set("X-Tiiny-Served-By", "cloud:"+provider)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func isStreamingContentType(contentType string) bool {
	return strings.Contains(contentType, "text/event-stream") ||
		strings.Contains(contentType, "application/x-ndjson")
}

func (b *Bridge) copyCloudStream(w http.ResponseWriter, r *http.Request, src io.Reader, start time.Time) {
	usage := &cloudUsageLineRecorder{}
	_, err := copyAndFlush(w, io.TeeReader(src, usage))
	usage.Finish()
	if usage.found {
		b.recordCloudUsage(r, usage.inputTokens, usage.outputTokens)
	}
	if err != nil {
		logDisconnect(r, start, "cloud_stream", err)
	}
}

const maxCloudUsageLineBytes = 8 * 1024

// cloudUsageLineRecorder watches a streamed cloud response for token usage.
// It keeps at most 2*maxCloudUsageLineBytes of the current line; for longer
// lines only the tail survives, which is where providers put the usage object.
type cloudUsageLineRecorder struct {
	line         []byte
	truncated    bool
	found        bool
	inputTokens  int64
	outputTokens int64
}

func (r *cloudUsageLineRecorder) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' {
			r.consumeLine()
			continue
		}
		if len(r.line) >= 2*maxCloudUsageLineBytes {
			kept := copy(r.line, r.line[len(r.line)-maxCloudUsageLineBytes:])
			r.line = r.line[:kept]
			r.truncated = true
		}
		r.line = append(r.line, b)
	}
	return len(p), nil
}

func (r *cloudUsageLineRecorder) consumeLine() {
	var inTok, outTok int64
	ok := false
	switch {
	case r.truncated: // a cut line is not JSON; only its tail can hold the usage
		inTok, outTok, ok = parseCloudUsageTail(r.line)
	case bytes.Contains(r.line, []byte("usage")): // most stream lines carry none
		inTok, outTok, ok = parseCloudUsage(r.line)
	}
	if ok {
		r.found = true
		r.inputTokens = max(r.inputTokens, inTok)
		r.outputTokens = max(r.outputTokens, outTok)
	}
	r.line = r.line[:0]
	r.truncated = false
}

func (r *cloudUsageLineRecorder) Finish() {
	if len(r.line) > 0 {
		r.consumeLine()
	}
}

type cloudUsageValues struct {
	PromptTokens             int64 `json:"prompt_tokens"`
	CompletionTokens         int64 `json:"completion_tokens"`
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

// tokens returns billable input and output tokens. Anthropic reports prompt
// cache writes and reads separately from input_tokens, so they are added;
// OpenAI already includes cached tokens in prompt_tokens.
func (u cloudUsageValues) tokens() (int64, int64) {
	input := max(u.PromptTokens, u.InputTokens) + u.CacheCreationInputTokens + u.CacheReadInputTokens
	return input, max(u.CompletionTokens, u.OutputTokens)
}

type cloudUsageHolder struct {
	Usage *cloudUsageValues `json:"usage"`
}

// cloudUsageEnvelope covers the three places providers report usage:
// top level (OpenAI chat, Anthropic message_delta), "message" (Anthropic
// message_start) and "response" (OpenAI Responses events).
type cloudUsageEnvelope struct {
	Usage    *cloudUsageValues `json:"usage"`
	Message  *cloudUsageHolder `json:"message"`
	Response *cloudUsageHolder `json:"response"`
}

func (e cloudUsageEnvelope) usage() *cloudUsageValues {
	switch {
	case e.Usage != nil:
		return e.Usage
	case e.Message != nil && e.Message.Usage != nil:
		return e.Message.Usage
	case e.Response != nil:
		return e.Response.Usage
	}
	return nil
}

func parseCloudUsage(raw []byte) (int64, int64, bool) {
	payload := bytes.TrimSpace(raw)
	if bytes.HasPrefix(payload, []byte("data:")) {
		payload = bytes.TrimSpace(payload[len("data:"):])
	}
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return 0, 0, false
	}
	var envelope cloudUsageEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return 0, 0, false
	}
	usage := envelope.usage()
	if usage == nil {
		return 0, 0, false
	}
	inTok, outTok := usage.tokens()
	return inTok, outTok, true
}

// parseCloudUsageTail finds the last usage object in the tail of a line that
// was too long to keep whole (for example an OpenAI Responses
// "response.completed" event that repeats the full output).
func parseCloudUsageTail(tail []byte) (int64, int64, bool) {
	key := []byte(`"usage":`)
	at := bytes.LastIndex(tail, key)
	if at < 0 {
		return 0, 0, false
	}
	var usage cloudUsageValues
	if err := json.NewDecoder(bytes.NewReader(tail[at+len(key):])).Decode(&usage); err != nil {
		return 0, 0, false
	}
	inTok, outTok := usage.tokens()
	return inTok, outTok, true
}

const maxCloudRequestBytes = 4 * 1024 * 1024

var errCloudRequestTooLarge = fmt.Errorf("request body exceeds %d bytes", maxCloudRequestBytes)

// cloudStreamUsagePaths are OpenAI endpoints that report usage on a stream
// only when the request asks for it.
var cloudStreamUsagePaths = map[string]bool{
	"/v1/chat/completions": true,
	"/v1/completions":      true,
}

// ensureCloudStreamUsage adds stream_options.include_usage to a streaming
// request so the response can be counted against the daily cloud budget.
// Anything that is not a streaming JSON object is returned unchanged.
func ensureCloudStreamUsage(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	var stream bool
	if err := json.Unmarshal(fields["stream"], &stream); err != nil || !stream {
		return raw
	}
	options := map[string]json.RawMessage{}
	if existing, ok := fields["stream_options"]; ok {
		if err := json.Unmarshal(existing, &options); err != nil {
			return raw
		}
		if options == nil {
			options = map[string]json.RawMessage{}
		}
	}
	options["include_usage"] = json.RawMessage("true")
	encodedOptions, err := json.Marshal(options)
	if err != nil {
		return raw
	}
	fields["stream_options"] = encodedOptions
	encoded, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return encoded
}

// cloudRequestBody returns the body to send to the cloud. Streaming OpenAI
// chat requests are read (bounded) and rewritten to ask for usage; everything
// else is passed through without buffering.
func cloudRequestBody(r *http.Request, target cloudRouteTarget) (io.Reader, int64, error) {
	if !cloudBuffersRequestBody(r, target) {
		return r.Body, r.ContentLength, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxCloudRequestBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > maxCloudRequestBytes {
		return nil, 0, errCloudRequestTooLarge
	}
	raw = ensureCloudStreamUsage(raw)
	return bytes.NewReader(raw), int64(len(raw)), nil
}

// copyAndFlush relays src to the client as it arrives. When reading src fails
// it aborts the reply, so the caller must not write to dst after an error.
func copyAndFlush(dst http.ResponseWriter, src io.Reader) (int64, error) {
	flusher, _ := dst.(http.Flusher)
	buffer := make([]byte, 32*1024)
	var total int64
	for {
		n, err := src.Read(buffer)
		if n > 0 {
			written, writeErr := dst.Write(buffer[:n])
			total += int64(written)
			if flusher != nil {
				flusher.Flush()
			}
			if writeErr != nil {
				return total, writeErr
			}
		}
		if err != nil {
			if err == io.EOF {
				return total, nil
			}
			abortCutReply(dst)
			return total, err
		}
	}
}

// abortCutReply tells the client that a reply was cut short after its headers
// were sent. A normal return would end the body like a complete one, so the
// connection is closed or, on HTTP/2 (which has no Hijack), the stream is reset
// by a write deadline in the past. In-process writers support neither and keep
// what they got; panic(http.ErrAbortHandler) would escape into their callers.
func abortCutReply(w http.ResponseWriter) {
	control := http.NewResponseController(w)
	if conn, _, err := control.Hijack(); err == nil {
		_ = conn.Close()
		return
	}
	_ = control.SetWriteDeadline(time.Unix(1, 0))
}

func (b *Bridge) handleAnthropicRoute(w http.ResponseWriter, r *http.Request, trimmed string, start time.Time) {
	switch {
	case trimmed == "/v1/messages" && r.Method == http.MethodPost:
		b.handleAnthropicMessages(w, r, start)
	case trimmed == "/v1/messages/count_tokens" && r.Method == http.MethodPost:
		b.handleAnthropicCountTokens(w, r)
	case trimmed == "/v1/models" && r.Method == http.MethodGet:
		b.handleAnthropicModels(w, r)
	case trimmed == "/api/hello" && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	default:
		b.proxyWithHost(w, r, b.anthroURL, b.anthroURL.Host, trimmed, start)
	}
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, msg string, retryAfterSec int) {
	if retryAfterSec > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	}
	writeJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

func extractAnthropicSystem(raw any) string {
	switch s := raw.(type) {
	case string:
		return s
	case []any:
		var parts []string
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				if txt, _ := m["text"].(string); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func convertAnthropicMessagesToOpenAI(system any, msgs []any) []map[string]any {
	var out []map[string]any
	if sys := extractAnthropicSystem(system); strings.TrimSpace(sys) != "" {
		out = append(out, map[string]any{"role": "system", "content": sys})
	}
	for _, item := range msgs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		switch c := m["content"].(type) {
		case string:
			out = append(out, map[string]any{"role": role, "content": c})
		case []any:
			out = append(out, convertAnthropicBlocks(role, c)...)
		}
	}
	return out
}

// anthropicTurn collects the OpenAI pieces of one Anthropic message.
type anthropicTurn struct {
	textParts    []string
	contentParts []map[string]any
	toolCalls    []map[string]any
	toolResults  []map[string]any
	hasImage     bool
}

func convertAnthropicBlocks(role string, blocks []any) []map[string]any {
	var turn anthropicTurn
	for _, raw := range blocks {
		if blk, ok := raw.(map[string]any); ok {
			turn.add(blk)
		}
	}
	return turn.messages(role)
}

func (t *anthropicTurn) add(blk map[string]any) {
	switch blk["type"] {
	case "text":
		txt, _ := blk["text"].(string)
		t.addText(txt)
	case "image":
		t.addImage(blk)
	case "document", "search_result":
		t.addText(anthropicDocumentText(blk))
	case "container_upload":
		t.addText(anthropicOmittedBlockNote(blk))
	case "tool_use":
		id, _ := blk["id"].(string)
		name, _ := blk["name"].(string)
		argBytes, _ := json.Marshal(blk["input"])
		t.toolCalls = append(t.toolCalls, map[string]any{
			"id":       id,
			"type":     "function",
			"function": map[string]any{"name": name, "arguments": string(argBytes)},
		})
	case "tool_result":
		id, _ := blk["tool_use_id"].(string)
		t.toolResults = append(t.toolResults, map[string]any{
			"role":         "tool",
			"tool_call_id": id,
			"content":      anthropicToolResultText(blk["content"]),
		})
	}
}

func (t *anthropicTurn) addText(text string) {
	t.textParts = append(t.textParts, text)
	t.contentParts = append(t.contentParts, map[string]any{"type": "text", "text": text})
}

func (t *anthropicTurn) addImage(blk map[string]any) {
	url := anthropicImageURL(blk)
	if url == "" {
		t.addText(anthropicOmittedBlockNote(blk))
		return
	}
	t.hasImage = true
	t.contentParts = append(t.contentParts, map[string]any{
		"type":      "image_url",
		"image_url": map[string]any{"url": url},
	})
}

// anthropicImageURL is the chat form of an image block's source: its own URL
// or a data URL. It is "" for a source only the cloud can read (a file id).
func anthropicImageURL(blk map[string]any) string {
	src, _ := blk["source"].(map[string]any)
	if src["type"] == "url" {
		url, _ := src["url"].(string)
		return url
	}
	mt, _ := src["media_type"].(string)
	data, _ := src["data"].(string)
	if mt == "" || data == "" {
		return ""
	}
	return "data:" + mt + ";base64," + data
}

// anthropicDocumentText is the text of a document or search_result block,
// after its title and context. A document without readable text (a PDF, a
// URL, a file id) gets a note instead, so that the model knows it is missing.
func anthropicDocumentText(blk map[string]any) string {
	content := blk["content"] // of a search_result
	if source, ok := blk["source"].(map[string]any); ok {
		content = source["content"]
		if source["type"] == "text" {
			content = source["data"]
		}
	}
	text, _ := content.(string)
	if blocks, isList := content.([]any); isList {
		// The API has no document inside a document: unfolding one would copy the
		// innermost text once per level.
		text = anthropicBlocksText(blocks, anthropicOmittedBlockNote)
	}
	if text == "" {
		text = anthropicOmittedBlockNote(blk)
	}
	var parts []string
	for _, key := range []string{"title", "context"} {
		if value, _ := blk[key].(string); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(append(parts, text), "\n")
}

// messages returns the turn in the order strict chat templates require: the
// tool results first (they answer the previous assistant turn), then the
// turn's own text, images and tool calls.
func (t *anthropicTurn) messages(role string) []map[string]any {
	out := t.toolResults
	if !t.hasImage && len(t.textParts) == 0 && len(t.toolCalls) == 0 {
		return out
	}
	msg := map[string]any{"role": role}
	if t.hasImage {
		msg["content"] = t.contentParts
	} else {
		msg["content"] = strings.Join(t.textParts, "\n")
	}
	if len(t.toolCalls) > 0 {
		msg["tool_calls"] = t.toolCalls
	}
	return append(out, msg)
}

// anthropicToolResultText flattens a tool_result's content to the plain text
// an OpenAI "tool" message carries, with the text of documents. Images and
// other binary blocks cannot be sent there; they become a short placeholder
// instead of their base64 data.
func anthropicToolResultText(content any) string {
	blocks, isList := content.([]any)
	if !isList {
		if text := extractAnthropicSystem(content); text != "" {
			return text
		}
		raw, _ := json.Marshal(content)
		return string(raw)
	}
	return anthropicBlocksText(blocks, anthropicDocumentText)
}

// anthropicBlocksText joins the text of blocks. documentText turns a document
// or search result among them into text.
func anthropicBlocksText(blocks []any, documentText func(map[string]any) string) string {
	parts := make([]string, 0, len(blocks))
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		text, _ := block["text"].(string)
		switch {
		case text != "":
			parts = append(parts, text)
		case block["type"] == "document", block["type"] == "search_result":
			parts = append(parts, documentText(block))
		case block["type"] != "text":
			parts = append(parts, anthropicOmittedBlockNote(block))
		}
	}
	return strings.Join(parts, "\n")
}

func anthropicOmittedBlockNote(block map[string]any) string {
	kind, _ := block["type"].(string)
	if kind == "" {
		kind = "unknown"
	}
	source, _ := block["source"].(map[string]any)
	if mediaType, _ := source["media_type"].(string); mediaType != "" {
		return "[" + kind + " omitted: " + mediaType + "]"
	}
	return "[" + kind + " content omitted]"
}

func convertAnthropicToolsToOpenAI(tools []any) []map[string]any {
	var out []map[string]any
	for _, raw := range tools {
		tm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tm["name"].(string)
		if name == "" {
			continue
		}
		fn := map[string]any{"name": name}
		if desc, _ := tm["description"].(string); desc != "" {
			fn["description"] = desc
		}
		if schema, ok := tm["input_schema"]; ok {
			fn["parameters"] = schema
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

func anthropicToOpenAIRequest(reqMap map[string]any, model string) map[string]any {
	msgsRaw, _ := reqMap["messages"].([]any)
	oai := map[string]any{
		"model":    model,
		"messages": convertAnthropicMessagesToOpenAI(reqMap["system"], msgsRaw),
	}
	if stream, ok := reqMap["stream"].(bool); ok {
		oai["stream"] = stream
	}
	if mt := intFromAnyClamped(reqMap["max_tokens"]); mt > 0 {
		oai["max_tokens"] = mt
	}
	if temp, ok := reqMap["temperature"]; ok {
		oai["temperature"] = temp
	}
	if stops, ok := reqMap["stop_sequences"]; ok {
		oai["stop"] = stops
	}
	if toolsRaw, ok := reqMap["tools"].([]any); ok && len(toolsRaw) > 0 {
		oai["tools"] = convertAnthropicToolsToOpenAI(toolsRaw)
	}
	if tc, ok := reqMap["tool_choice"].(map[string]any); ok {
		switch tc["type"] {
		case "auto":
			oai["tool_choice"] = "auto"
		case "any":
			oai["tool_choice"] = "required"
		case "tool":
			if name, _ := tc["name"].(string); name != "" {
				oai["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": name}}
			}
		}
	}
	return oai
}

// anthropicCompactKeep is how many of the most recent messages survive
// context compaction (more when that would cut a tool exchange in half).
const anthropicCompactKeep = 4

func (b *Bridge) applyAnthropicContextGuard(oai map[string]any) (int, error) {
	maxCtxChars := b.cfg.MaxContextChars
	if maxCtxChars <= 0 {
		maxCtxChars = 128000
	}
	msgs, _ := oai["messages"].([]map[string]any)
	size := anthropicPromptChars(msgs)
	if size <= maxCtxChars {
		return max(size/4, 1), nil
	}
	if compacted, tokens, ok := compactAnthropicMessages(msgs, maxCtxChars); ok {
		oai["messages"] = compacted
		return tokens, nil
	}
	return max(size/4, 1), fmt.Errorf("prompt exceeds local model context window (%d chars); please run /compact", maxCtxChars)
}

// anthropicPromptChars is the size of the message list as JSON, measured with
// messageChars so that pictures do not count as prompt text.
func anthropicPromptChars(msgs []map[string]any) int {
	total := 1 // the brackets, less the comma the last message does not have
	for _, msg := range msgs {
		total += messageChars(msg) + 1
	}
	return total
}

// compactAnthropicMessages keeps the system prompt and the most recent
// messages. The kept tail never starts on a "tool" message: a tool result
// without the assistant turn that requested it breaks strict chat templates.
// It first tries to reach back to that assistant turn and, when that does not
// fit, drops the orphaned tool results instead. It returns the token estimate
// of the result.
func compactAnthropicMessages(msgs []map[string]any, maxChars int) ([]map[string]any, int, bool) {
	if len(msgs) <= anthropicCompactKeep+1 {
		return nil, 0, false
	}
	first := 0
	if msgs[0]["role"] == "system" {
		first = 1
	}
	start := len(msgs) - anthropicCompactKeep
	back, forward := start, start
	for back > first && msgs[back]["role"] == "tool" {
		back--
	}
	for forward < len(msgs)-1 && msgs[forward]["role"] == "tool" {
		forward++
	}
	for _, from := range []int{back, forward} {
		if msgs[from]["role"] == "tool" {
			continue
		}
		compacted := append(append([]map[string]any{}, msgs[:first]...), msgs[from:]...)
		if size := anthropicPromptChars(compacted); size <= maxChars {
			return compacted, max(size/4, 1), true
		}
	}
	return nil, 0, false
}

func readLimitedJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	// ServeHTTP already applies the configured body cap; this one bounds a
	// direct call and keeps the old 4 MiB maximum for this route.
	body, err := readRequestBody(http.MaxBytesReader(w, r.Body, defaultMaxBodyBytes), r.ContentLength)
	if limit, tooLarge := bodyTooLarge(err); tooLarge {
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "request_too_large", bodyTooLargeMessage(limit), 0)
		return nil, false
	}
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body", 0)
		return nil, false
	}
	return body, true
}

func (b *Bridge) handleAnthropicMessages(w http.ResponseWriter, r *http.Request, start time.Time) {
	// The body is read before the route (local, cloud, agent) is known, so it
	// waits for room in the in-flight body budget instead of the NPU slot.
	releaseBudget, ok := b.acquireBodyBudget(r)
	if !ok {
		writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "request cancelled while waiting to be read", 5)
		return
	}
	defer releaseBudget()
	body, ok := readLimitedJSONBody(w, r)
	if !ok {
		return
	}
	if b.refuseTooManyJSONValues(w, r, body) {
		return
	}
	var reqMap map[string]any
	if err := json.Unmarshal(body, &reqMap); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body", 0)
		return
	}
	if _, hasMsgs := reqMap["messages"]; !hasMsgs && b.anthroURL != nil {
		b.proxyWithHostBody(w, r, b.anthroURL, b.anthroURL.Host, "/v1/messages", body, start)
		return
	}

	model := b.resolveSmartModel(w, r, reqMap)
	// Smart routing sets the served-by header while resolving the model; it is
	// set again once a model reply is actually being written.
	w.Header().Del("X-Tiiny-Served-By")
	client := b.clientTokenName(r)
	if aliased, ok := b.routes.ResolveAlias(client, model); ok {
		model = aliased
	}
	if hasSubscriptionOAuthToken(r) {
		writeAnthropicError(w, http.StatusForbidden, "permission_error", "claude.ai subscription OAuth tokens are never proxied; use an Anthropic API key in bridge secrets", 0)
		return
	}
	if isCloudClaudeModel(model) {
		if b.requestWantsLocalEgress(r) {
			b.refuseClaudeModelLocally(w, r, client)
			return
		}
		b.handleAnthropicCloudPassthrough(w, r, body, model, releaseBudget)
		return
	}
	if agentName, isAgent := parseTiinyAgentModel(model); isAgent {
		b.handleAnthropicAgentChat(w, r, reqMap, agentName)
		return
	}
	if model == "" {
		model = b.tgPickModel(r.Context())
	}
	if model == "" {
		model = b.cfg.DefaultModel
	}
	if model == "" {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "model is required", 0)
		return
	}

	oai := anthropicToOpenAIRequest(reqMap, model)
	applyTokenGuardrails(oai, b.cfg.MaxOutputTokens, 0) // the context size is up to applyAnthropicContextGuard
	inTokens, err := b.applyAnthropicContextGuard(oai)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), 0)
		return
	}

	targetURL, targetHost, authKind := b.resolveInferenceTarget(model, "/v1/chat/completions")
	if targetURL == "" {
		targetURL, targetHost = b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")
		authKind = "tiiny"
	}
	if targetURL == "" {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", "no inference upstream configured", 0)
		return
	}
	if authKind == "tiiny" && !b.cfg.OfflineMode {
		b.ensureModelRunning(r.Context(), model)
	}
	release, ok := b.acquireInferenceSlot(r.Context())
	if !ok {
		writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "inference queue busy; retry shortly", 5)
		return
	}
	defer release()

	oaiBody, _ := json.Marshal(oai)
	resp, ok := b.sendAnthropicLocalChat(w, r, targetURL, targetHost, authKind, oaiBody)
	if !ok {
		return
	}
	defer resp.Body.Close()
	if authKind == "openwebui" {
		b.dropRejectedOpenWebUIToken(resp) // the next request signs in again
	}
	if detail := b.closedDiskDetail(resp.StatusCode); detail != "" {
		writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", detail, 0)
		return
	}
	if resp.StatusCode == 529 || resp.StatusCode >= 400 {
		writeAnthropicUpstreamError(w, resp, model, authKind)
		return
	}

	if stream, _ := oai["stream"].(bool); stream {
		w.Header().Set("X-Tiiny-Served-By", "local:"+model)
		b.streamOpenAIToAnthropicSSE(w, resp.Body, detectClientName(r), model, inTokens)
		return
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 0)
		return
	}
	b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
	w.Header().Set("X-Tiiny-Served-By", "local:"+model)
	writeJSON(w, http.StatusOK, openAIRespToAnthropic(rawResp, model, inTokens))
}

// refuseClaudeModelLocally answers a claude-* request that must not leave the
// bridge. Such a model has no local counterpart unless an alias maps it to
// one, so refuse rather than send the prompt to the cloud or answer with a
// different model.
func (b *Bridge) refuseClaudeModelLocally(w http.ResponseWriter, r *http.Request, client string) {
	reason, message := "local_mode:", fmt.Sprintf(
		"client %q is in local route mode, so claude-* models are not sent to the cloud; set the route of %q to auto or cloud, or add an alias that maps the model to a local one",
		client, client)
	if !b.routeModeIsLocal(r) {
		reason, message = "local_egress:", "the request sent X-EGRESS: local, so claude-* models are not sent to the cloud; send it without that header, or add an alias that maps the model to a local one"
	}
	recordAudit(r, "cloud_route", "denied", reason+client)
	writeAnthropicError(w, http.StatusForbidden, "permission_error", message, 0)
}

func mapStopReason(finish string) string {
	switch finish {
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

func openAIRespToAnthropic(raw []byte, model string, fallbackInTokens int) map[string]any {
	var parsed struct {
		ID      string `json:"id"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(raw, &parsed)

	var content []map[string]any
	stopReason := "end_turn"
	if len(parsed.Choices) > 0 {
		ch := parsed.Choices[0]
		stopReason = mapStopReason(ch.FinishReason)
		if ch.Message.Content != "" {
			content = append(content, map[string]any{"type": "text", "text": ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			var inputObj any = map[string]any{}
			if tc.Function.Arguments != "" {
				_ = json.Unmarshal([]byte(tc.Function.Arguments), &inputObj)
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Function.Name,
				"input": inputObj,
			})
		}
	}
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}
	inTok := parsed.Usage.PromptTokens
	if inTok == 0 {
		inTok = fallbackInTokens
	}
	outTok := parsed.Usage.CompletionTokens
	if outTok == 0 {
		outTok = 1
	}
	msgID := parsed.ID
	if msgID == "" {
		msgID = fmt.Sprintf("msg_%d", time.Now().UnixNano())
	}
	return map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  inTok,
			"output_tokens": outTok,
		},
	}
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(b))
	if flusher != nil {
		flusher.Flush()
	}
}

// openAIStreamChunk is one "data:" payload of an OpenAI chat completion stream.
type openAIStreamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content   string                 `json:"content"`
			ToolCalls []openAIStreamToolCall `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

type openAIStreamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// anthropicStreamWriter turns OpenAI stream chunks into Anthropic SSE events
// and remembers which content blocks are open and at which index.
type anthropicStreamWriter struct {
	w          http.ResponseWriter
	flusher    http.Flusher
	textIndex  int         // index of the open text block, -1 when none is open
	nextIndex  int         // index the next opened block gets
	toolBlocks map[int]int // upstream tool-call index -> content block index
	stopReason string
	outChars   int
	finished   bool // the upstream announced the end of the reply
}

func (s *anthropicStreamWriter) emit(event string, payload map[string]any) {
	payload["type"] = event
	writeSSEEvent(s.w, s.flusher, event, payload)
}

// newAnthropicStreamWriter starts an event stream: the SSE headers, then
// message_start and a ping.
func newAnthropicStreamWriter(w http.ResponseWriter, model string, inTokens int) *anthropicStreamWriter {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	stream := &anthropicStreamWriter{w: w, flusher: flusher, textIndex: -1, toolBlocks: make(map[int]int), stopReason: "end_turn"}

	stream.emit("message_start", map[string]any{
		"message": map[string]any{
			"id":            fmt.Sprintf("msg_%d", time.Now().UnixNano()),
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         map[string]any{"input_tokens": inTokens, "output_tokens": 0},
		},
	})
	stream.emit("ping", map[string]any{})
	return stream
}

// messageDelta is the event that ends a complete reply, for finish.
func (s *anthropicStreamWriter) messageDelta(outTokens int) map[string]any {
	return map[string]any{
		"delta": map[string]any{"stop_reason": s.stopReason, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": outTokens},
	}
}

func (s *anthropicStreamWriter) finish(messageDelta map[string]any) {
	s.closeBlocks()
	s.emit("message_delta", messageDelta)
	s.emit("message_stop", map[string]any{})
}

// fail ends a failed or truncated reply. It must not end like a finished one:
// the client gets an error event and no message_stop.
func (s *anthropicStreamWriter) fail(message string) {
	s.emit("error", map[string]any{"error": map[string]any{"type": "api_error", "message": message}})
}

func (b *Bridge) streamOpenAIToAnthropicSSE(w http.ResponseWriter, body io.Reader, client, model string, inTokens int) {
	stream := newAnthropicStreamWriter(w, model, inTokens)
	streamErr := stream.consume(body)

	outTok := stream.outChars / 4
	if outTok < 1 {
		outTok = 1
	}
	b.tokens.RecordClientUsageFromBytes(client, []byte(fmt.Sprintf(`{"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, inTokens, outTok, inTokens+outTok)))
	if streamErr != nil {
		log.Printf("[anthropic] local stream ended early: %v", streamErr)
		stream.fail(streamErr.Error())
		return
	}
	stream.finish(stream.messageDelta(outTok))
}

// consume translates the upstream stream until it ends. It returns an error
// when the upstream reported one, the read failed, or the stream stopped
// without either a finish_reason or the [DONE] marker.
func (s *anthropicStreamWriter) consume(body io.Reader) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		data, isData := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "data:")
		if !isData {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			return nil
		}
		if err := s.handleChunk(data); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("upstream stream failed: %w", err)
	}
	if !s.finished {
		return errors.New("upstream stream ended before the reply was complete")
	}
	return nil
}

func (s *anthropicStreamWriter) handleChunk(data string) error {
	var chunk openAIStreamChunk
	if json.Unmarshal([]byte(data), &chunk) != nil {
		return nil
	}
	if message := openAIStreamErrorMessage(chunk.Error); message != "" {
		return errors.New("upstream error: " + message)
	}
	if len(chunk.Choices) == 0 {
		return nil
	}
	choice := chunk.Choices[0]
	if choice.FinishReason != "" {
		s.stopReason = mapStopReason(choice.FinishReason)
		s.finished = true
	}
	if choice.Delta.Content != "" {
		s.writeText(choice.Delta.Content)
	}
	for _, call := range choice.Delta.ToolCalls {
		s.writeToolCall(call)
	}
	return nil
}

// openAIStreamErrorMessage extracts the message of an in-stream
// {"error": ...} value, which is an object or a plain string. It returns ""
// when the chunk carries no error.
func openAIStreamErrorMessage(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var detail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &detail) == nil && detail.Message != "" {
		return detail.Message
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		return text
	}
	if len(raw) > 300 {
		raw = raw[:300]
	}
	return string(raw)
}

func (s *anthropicStreamWriter) writeText(text string) {
	if s.textIndex < 0 {
		s.textIndex = s.nextIndex
		s.nextIndex++
		s.emit("content_block_start", map[string]any{
			"index":         s.textIndex,
			"content_block": map[string]any{"type": "text", "text": ""},
		})
	}
	s.outChars += len(text)
	s.emit("content_block_delta", map[string]any{
		"index": s.textIndex,
		"delta": map[string]any{"type": "text_delta", "text": text},
	})
}

func (s *anthropicStreamWriter) closeText() {
	if s.textIndex < 0 {
		return
	}
	s.emit("content_block_stop", map[string]any{"index": s.textIndex})
	s.textIndex = -1
}

func (s *anthropicStreamWriter) writeToolCall(call openAIStreamToolCall) {
	s.closeText()
	blockIndex, open := s.toolBlocks[call.Index]
	if !open {
		blockIndex = s.nextIndex
		s.nextIndex++
		s.toolBlocks[call.Index] = blockIndex
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("toolu_%d_%d", time.Now().UnixNano(), call.Index)
		}
		s.emit("content_block_start", map[string]any{
			"index":         blockIndex,
			"content_block": map[string]any{"type": "tool_use", "id": id, "name": call.Function.Name, "input": map[string]any{}},
		})
	}
	if call.Function.Arguments == "" {
		return
	}
	s.outChars += len(call.Function.Arguments)
	s.emit("content_block_delta", map[string]any{
		"index": blockIndex,
		"delta": map[string]any{"type": "input_json_delta", "partial_json": call.Function.Arguments},
	})
}

// closeBlocks stops every block that is still open, in ascending index
// order: clients finalise blocks in the order the stops arrive.
func (s *anthropicStreamWriter) closeBlocks() {
	open := make([]int, 0, len(s.toolBlocks)+1)
	for _, blockIndex := range s.toolBlocks {
		open = append(open, blockIndex)
	}
	if s.textIndex >= 0 {
		open = append(open, s.textIndex)
		s.textIndex = -1
	}
	sort.Ints(open)
	for _, blockIndex := range open {
		s.emit("content_block_stop", map[string]any{"index": blockIndex})
	}
}

// handleAnthropicCountTokens estimates the tokens of a request. It reads the
// body under the body budget, as /v1/messages does, and only validates it:
// decoding it into a map would cost many times the body size for nothing.
func (b *Bridge) handleAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	releaseBudget, ok := b.acquireBodyBudget(r)
	if !ok {
		writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "request cancelled while waiting to be read", 5)
		return
	}
	defer releaseBudget()
	defer b.heap.afterRequest() // this route never takes the inference slot
	body, ok := readLimitedJSONBody(w, r)
	if !ok {
		return
	}
	if trimmed := bytes.TrimSpace(body); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body", 0)
		return
	}
	tok := estimateTokenCount(string(body))
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": tok})
}

func (b *Bridge) handleAnthropicModels(w http.ResponseWriter, r *http.Request) {
	rec := httptest.NewRecorder()
	b.handleUnifiedModels(rec, r)
	var parsed struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	var out []map[string]any
	for _, m := range parsed.Data {
		id, _ := m["id"].(string)
		if id == "" {
			continue
		}
		out = append(out, map[string]any{
			"id":           id,
			"type":         "model",
			"display_name": id,
			"created_at":   "2026-01-01T00:00:00Z",
		})
	}
	if loadUpstreamCloudKey("ANTHROPIC_UPSTREAM_API_KEY") != "" {
		for _, cid := range []string{"claude-opus-4-20250514", "claude-sonnet-4-20250514", "claude-haiku-4-20250514"} {
			out = append(out, map[string]any{
				"id":           cid,
				"type":         "model",
				"display_name": cid + " (cloud, unsupported gateway)",
				"created_at":   "2026-01-01T00:00:00Z",
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "has_more": false})
}

func isCloudClaudeModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "claude-")
}

func hasSubscriptionOAuthToken(r *http.Request) bool {
	auth := strings.ToLower(r.Header.Get("Authorization"))
	xkey := strings.ToLower(r.Header.Get("x-api-key"))
	return strings.Contains(auth, "sk-ant-oat") || strings.Contains(xkey, "sk-ant-oat")
}

func (b *Bridge) cloudDailyBudgetExceeded() bool {
	limit := cloudDailyTokenBudget()
	if limit == 0 {
		return false
	}
	return b.tokens.cloudTotal() >= limit
}

// handleAnthropicCloudPassthrough sends a claude-* request to the cloud. sent runs
// once the cloud has the request, so the caller can give back its body budget
// while the reply streams; the buffered body is dropped at the same point.
func (b *Bridge) handleAnthropicCloudPassthrough(w http.ResponseWriter, r *http.Request, body []byte, model string, sent func()) {
	if !b.clientAllowsCloud(r) {
		writeAnthropicError(w, http.StatusForbidden, "permission_error", "client token does not have cloud permission", 0)
		return
	}
	if b.cloudDailyBudgetExceeded() {
		writeAnthropicError(w, http.StatusTooManyRequests, "rate_limit_error", "daily cloud token budget exceeded", 60)
		return
	}
	upKey := loadUpstreamCloudKey("ANTHROPIC_UPSTREAM_API_KEY")
	if upKey == "" {
		writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", "ANTHROPIC_UPSTREAM_API_KEY is not configured in bridge secrets", 0)
		return
	}
	cloudBase := strings.TrimRight(strings.TrimSpace(os.Getenv("TIINY_ANTHROPIC_CLOUD_URL")), "/")
	if cloudBase == "" {
		cloudBase = "https://api.anthropic.com"
	}
	upReq, releaseBody, err := newBufferedUpstreamRequest(r, http.MethodPost, cloudBase+"/v1/messages", body)
	if err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 0)
		return
	}
	applyCloudHeaders(upReq, r, cloudRouteTarget{provider: "anthropic", apiKey: upKey})
	upReq.Header.Set("Content-Type", "application/json")
	resp, err := b.cloudHTTPClient(upReq.URL).Do(upReq)
	releaseBody()
	sent()
	if err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", err.Error(), 2)
		return
	}
	defer resp.Body.Close()

	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	copyAnthropicHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if isStreamingContentType(resp.Header.Get("Content-Type")) {
		b.copyCloudStream(w, r, resp.Body, time.Now())
		return
	}
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if inTok, outTok, ok := parseCloudUsage(rawResp); ok && (inTok > 0 || outTok > 0) {
		b.recordCloudUsage(r, inTok, outTok)
	}
	_, _ = w.Write(rawResp)
}

// handleAnthropicAgentChat runs a "tiiny-agent:<name>" model for a request in
// the Anthropic format: the conversation is passed to the agent and a failed
// run is reported as an error instead of an empty successful message.
func (b *Bridge) handleAnthropicAgentChat(w http.ResponseWriter, r *http.Request, reqMap map[string]any, agentName string) {
	body, _ := json.Marshal(anthropicAgentChatBody(reqMap))
	request, err := parseAgentChatRequest(body)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), 0)
		return
	}
	request.input.RequestID = w.Header().Get("X-Tiiny-Request-Id")
	if request.stream {
		b.streamAnthropicAgentChat(w, r, agentName, request.input)
		return
	}
	trace, _ := b.runAgent(r.Context(), agentName, request.input, nil)
	if trace.Status == "failed" {
		writeAnthropicAgentError(w, trace)
		return
	}
	writeJSON(w, http.StatusOK, addToolsUnavailable(map[string]any{
		"id":          trace.ID,
		"type":        "message",
		"role":        "assistant",
		"model":       "tiiny-agent:" + agentName,
		"content":     []map[string]any{{"type": "text", "text": trace.Result}},
		"stop_reason": mapStopReason(agentFinishReason(trace)),
		"usage":       map[string]any{"input_tokens": 1, "output_tokens": trace.TotalTokens},
	}, trace))
}

func writeAnthropicAgentError(w http.ResponseWriter, trace *AgentRunTrace) {
	writeAnthropicError(w, http.StatusBadGateway, "api_error", "agent run failed: "+trace.Error, 0)
}

// streamAnthropicAgentChat answers a streaming agent request. The stream
// starts with the first step, so a run that fails before it produced anything
// still gets a real HTTP error status (as in streamAgentChat). Every step
// sends a ping, and the answer follows as one text block.
func (b *Bridge) streamAnthropicAgentChat(w http.ResponseWriter, r *http.Request, agentName string, input agentRunInput) {
	var stream *anthropicStreamWriter
	start := func() {
		if stream == nil {
			stream = newAnthropicStreamWriter(w, "tiiny-agent:"+agentName, 1)
		}
	}
	trace, _ := b.runAgent(r.Context(), agentName, input, func(st AgentStep) {
		if st.Kind == "notice" { // comes before the first model call
			return
		}
		start()
		stream.emit("ping", map[string]any{})
	})
	if trace.Status == "failed" {
		if stream == nil {
			writeAnthropicAgentError(w, trace)
			return
		}
		stream.fail("agent run failed: " + trace.Error)
		return
	}
	start()
	stream.stopReason = mapStopReason(agentFinishReason(trace))
	stream.writeText(trace.Result)
	stream.finish(addToolsUnavailable(stream.messageDelta(trace.TotalTokens), trace))
}

// anthropicAgentChatBody turns an Anthropic request into the chat form the
// agent chat parser reads.
func anthropicAgentChatBody(reqMap map[string]any) map[string]any {
	messages, _ := reqMap["messages"].([]any)
	return map[string]any{
		"messages":   convertAnthropicMessagesToOpenAI(reqMap["system"], messages),
		"max_tokens": reqMap["max_tokens"],
		"stream":     reqMap["stream"],
	}
}

// cloudBuffersRequestBody reports whether cloudRequestBody reads the body
// into memory (to ask a streaming OpenAI request for usage).
func cloudBuffersRequestBody(r *http.Request, target cloudRouteTarget) bool {
	return target.provider == "openai" && r.Method == http.MethodPost && cloudStreamUsagePaths[target.path]
}

// cloudStreamsRequestBody reports whether route mode "cloud" will pass the
// body of r to the cloud as it arrives, without holding it in memory.
func (b *Bridge) cloudStreamsRequestBody(r *http.Request) bool {
	if !cloudAllowedPaths[r.URL.Path] || !b.routesToCloud(r) {
		return false
	}
	target, err := b.cloudTarget(r)
	return err == nil && !cloudBuffersRequestBody(r, target)
}

// writeCloudBodyTooLarge answers 413 when err comes from a body over the cap
// and reports whether it did.
func writeCloudBodyTooLarge(w http.ResponseWriter, r *http.Request, err error) bool {
	limit, tooLarge := bodyTooLarge(err)
	if !tooLarge && errors.Is(err, errCloudRequestTooLarge) {
		limit, tooLarge = maxCloudRequestBytes, true
	}
	if tooLarge {
		writeBodyTooLarge(w, r, limit)
	}
	return tooLarge
}
