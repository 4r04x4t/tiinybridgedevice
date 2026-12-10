package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// Helpers behind handleResponsesViaChat: the OpenAI Responses API served by
// translating to and from the local chat-completions upstream.

const responsesChatMaxAttempts = 3

// responsesChatCall is the translated chat-completions request plus the
// upstream it is currently aimed at; a degraded fallback re-aims it.
type responsesChatCall struct {
	chatReq        map[string]any
	chatBytes      []byte
	targetURL      string
	hostHeader     string
	baseTargetURL  string
	baseHostHeader string
	authKind       string
	authRefreshed  bool
	degraded       bool
}

// model is the model the call currently targets; a degraded fallback changes it.
func (call *responsesChatCall) model() string {
	model, _ := call.chatReq["model"].(string)
	return model
}

// markServed sets the routing headers. It runs only when a reply from the
// model is about to be written, so error replies never carry them.
func (call *responsesChatCall) markServed(w http.ResponseWriter) {
	w.Header().Set("X-Tiiny-Served-By", "local:"+call.model())
	if call.degraded {
		w.Header().Set("X-Tiiny-Degraded", "true")
	}
}

// readResponsesRequest reads and decodes the request; a body with more than
// maxValues JSON values gets 413 and is not decoded.
func readResponsesRequest(w http.ResponseWriter, r *http.Request, maxValues int) (map[string]any, bool) {
	rawReq, err := io.ReadAll(r.Body)
	if err != nil {
		writeBodyReadError(w, err)
		return nil, false
	}
	if jsonValueCountExceeds(rawReq, maxValues) {
		writeTooManyJSONValues(w, r, maxValues)
		return nil, false
	}
	var reqMap map[string]any
	if err := json.Unmarshal(rawReq, &reqMap); err != nil {
		writeProxyNormalizedError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return nil, false
	}
	if !validateResponsesInput(w, reqMap) {
		return nil, false
	}
	return reqMap, true
}

// validateResponsesInput rejects requests whose input cannot become chat
// messages; forwarding them would only produce an opaque upstream error.
func validateResponsesInput(w http.ResponseWriter, reqMap map[string]any) bool {
	switch reqMap["input"].(type) {
	case string, []any:
		return true
	case nil:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_input", "input is required")
	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_input", "input must be a string or an array of input items")
	}
	return false
}

// newResponsesChatCall translates the request and resolves its model and
// upstream. It returns false, with a 400 written, when no model results.
func (b *Bridge) newResponsesChatCall(w http.ResponseWriter, r *http.Request, reqMap map[string]any) (*responsesChatCall, bool) {
	chatReq := responsesToChatRequest(reqMap)
	b.prepareInferenceMapWithWriter(w, r, chatReq)
	model, _ := chatReq["model"].(string)
	if model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_model",
			"model is required: the request names no model and the bridge has no default model")
		return nil, false
	}
	// Smart routing sets the served-by header while resolving the model; it is
	// set again by markServed, once a model reply is actually being written.
	w.Header().Del("X-Tiiny-Served-By")
	targetURL, hostHeader := b.effectiveTarget(b.openaiURL, "/v1/chat/completions", "")
	call := &responsesChatCall{
		chatReq:        chatReq,
		targetURL:      targetURL,
		hostHeader:     hostHeader,
		baseTargetURL:  targetURL,
		baseHostHeader: hostHeader,
		authKind:       "tiiny",
	}
	if routedURL, routedHost, routedAuth := b.resolveInferenceTarget(model, "/v1/responses"); routedURL != "" {
		call.targetURL, call.hostHeader, call.authKind = routedURL, routedHost, routedAuth
	}
	call.chatBytes, _ = json.Marshal(chatReq)
	return call, true
}

// sendResponsesChatCall returns the final upstream reply (any status). It
// returns false when the request ended here and an error reply has been
// written; that includes a client that went away while waiting to retry, so
// the recorded status is never an empty 200.
func (b *Bridge) sendResponsesChatCall(w http.ResponseWriter, r *http.Request, call *responsesChatCall, start time.Time) (*http.Response, bool) {
	for attempt := 1; attempt <= responsesChatMaxAttempts; attempt++ {
		if !b.allowResponsesChatTarget(w, r, call) {
			return nil, false
		}
		resp, ok := b.doResponsesChatAttempt(w, r, call, start)
		if !ok {
			return nil, false
		}
		retry, ok := b.refreshResponsesChatAuth(w, r, call, resp)
		if !ok {
			return nil, false
		}
		if retry {
			attempt-- // the auth refresh does not use up an attempt
			continue
		}
		if resp.StatusCode != 529 || attempt >= responsesChatMaxAttempts {
			return resp, true
		}
		if !waitResponsesChatRetry(r, resp) {
			logDisconnect(r, start, "retry_backoff", r.Context().Err())
			writeProxyNormalizedError(w, http.StatusServiceUnavailable,
				`{"error":"request_cancelled","message":"Request cancelled while waiting to retry an overloaded upstream"}`)
			return nil, false
		}
	}
	return nil, false // unreachable: the last attempt always returns above
}

// allowResponsesChatTarget checks the circuit breaker and, once per request,
// moves to the next fallback model when the target's circuit is open.
func (b *Bridge) allowResponsesChatTarget(w http.ResponseWriter, r *http.Request, call *responsesChatCall) bool {
	allowed, circuitName := b.circuits.Allow(call.targetURL)
	if !allowed && !call.degraded && b.degradeResponsesChatCall(w, r, call) {
		allowed, circuitName = b.circuits.Allow(call.targetURL)
	}
	if !allowed {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "circuit_open", "upstream circuit is open: "+circuitName)
		return false
	}
	return true
}

func (b *Bridge) degradeResponsesChatCall(w http.ResponseWriter, r *http.Request, call *responsesChatCall) bool {
	targetURL, hostHeader, authKind, _, chatBytes, ok :=
		b.switchToDegradedModel(r.Context(), r, call.chatReq, call.baseTargetURL, call.baseHostHeader)
	if !ok {
		return false
	}
	call.targetURL, call.hostHeader, call.authKind, call.chatBytes = targetURL, hostHeader, authKind, chatBytes
	call.degraded = true
	return true
}

func (b *Bridge) doResponsesChatAttempt(w http.ResponseWriter, r *http.Request, call *responsesChatCall, start time.Time) (*http.Response, bool) {
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, call.targetURL, bytes.NewReader(call.chatBytes))
	if err != nil {
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return nil, false
	}
	upReq.Host = call.hostHeader
	upReq.Header.Set("Content-Type", "application/json")
	if egress := r.Header.Get("X-EGRESS"); egress != "" {
		upReq.Header.Set("X-EGRESS", egress)
	}
	b.applyTargetAuth(upReq, r, call.authKind)

	resp, err := b.httpClient.Do(upReq)
	if err != nil {
		// A client that left says nothing about the upstream's health.
		b.circuits.RecordError(r.Context(), call.targetURL, err)
		logDisconnect(r, start, "upstream_do", err)
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return nil, false
	}
	b.circuits.Record(call.targetURL, circuitResponseHealthy(resp.StatusCode))
	return resp, true
}

// refreshResponsesChatAuth handles a 401 from the Tiiny upstream by logging in
// again, at most once per request. retry means resp was closed and the call
// should be re-sent; ok is false when an error reply has been written.
func (b *Bridge) refreshResponsesChatAuth(w http.ResponseWriter, r *http.Request, call *responsesChatCall, resp *http.Response) (retry, ok bool) {
	if call.authKind == "openwebui" && !call.authRefreshed && b.renewOpenWebUISession(r.Context(), resp) {
		_ = resp.Body.Close()
		call.authRefreshed = true
		return true, true
	}
	if resp.StatusCode != http.StatusUnauthorized || call.authKind != "tiiny" || call.authRefreshed {
		return false, true
	}
	refreshed, err := b.refreshTiinyAuth(r.Context(), b.auth.Get())
	if err != nil {
		_ = resp.Body.Close()
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return false, false
	}
	if !refreshed {
		return false, true
	}
	_ = resp.Body.Close()
	call.authRefreshed = true
	return true, true
}

// waitResponsesChatRetry closes an overloaded (529) reply and waits for its
// Retry-After. It returns false when the client went away first.
func waitResponsesChatRetry(r *http.Request, resp *http.Response) bool {
	delay := parseRetryAfter(resp.Header.Get("Retry-After"))
	_ = resp.Body.Close()
	select {
	case <-r.Context().Done():
		return false
	case <-time.After(delay):
		return true
	}
}

// readResponsesChatReply reads a complete chat reply. It has to be held in
// memory to be translated, so it is limited like the replies the chat path
// inspects; a larger one can be neither translated nor passed through and is
// refused. It returns false when an error reply has been written.
func readResponsesChatReply(w http.ResponseWriter, body io.Reader) (map[string]any, []byte, bool) {
	rawResp, err := io.ReadAll(io.LimitReader(body, maxProxyJSONResponseBytes+1))
	if err != nil {
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return nil, nil, false
	}
	if len(rawResp) > maxProxyJSONResponseBytes {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "upstream_response_too_large",
			fmt.Sprintf("upstream reply exceeded %d bytes", maxProxyJSONResponseBytes))
		return nil, nil, false
	}
	var chatResp map[string]any
	if err := json.Unmarshal(rawResp, &chatResp); err != nil {
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return nil, nil, false
	}
	return chatResp, rawResp, true
}

func (b *Bridge) writeResponsesJSONReply(w http.ResponseWriter, r *http.Request, resp *http.Response, call *responsesChatCall, start time.Time) {
	chatResp, rawResp, ok := readResponsesChatReply(w, resp.Body)
	if !ok {
		return
	}
	b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
	call.markServed(w)
	writeJSON(w, http.StatusOK, chatToResponsesResponse(chatResp, call.model()))
	if b.cfg.Debug {
		log.Printf("POST /v1/responses(->chat) -> 200 (%s)", time.Since(start).Round(time.Millisecond))
	}
}

// streamResponsesReply answers a streaming request. Until the first event is
// sent the reply can still be an error status; after that a failure can only
// be reported in-band, as response.failed.
func (b *Bridge) streamResponsesReply(w http.ResponseWriter, r *http.Request, resp *http.Response, call *responsesChatCall, start time.Time) {
	body := bufio.NewReaderSize(resp.Body, 64*1024)
	if chatReplyIsJSON(resp, body) {
		b.streamResponsesJSONReply(w, r, body, call, start)
		return
	}
	call.markServed(w)
	stream := newResponsesStream(w, call.model())
	stream.sendOpening()
	if failure, cause := b.pumpResponsesStream(r, stream, body); cause != nil {
		logDisconnect(r, start, "sse_stream", cause)
		stream.sendFailed(failure)
		return
	}
	stream.sendClosing()
	if b.cfg.Debug {
		log.Printf("POST /v1/responses(->chat) SSE -> 200 (%s)", time.Since(start).Round(time.Millisecond))
	}
}

// chatReplyIsJSON reports whether the upstream answered a streaming request
// with a plain JSON body. An event-stream reply is never inspected, so its
// first event is not held back waiting for upstream bytes.
func chatReplyIsJSON(resp *http.Response, body *bufio.Reader) bool {
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return false
	}
	for {
		next, err := body.Peek(1)
		if err != nil {
			return false
		}
		if !strings.ContainsRune(" \t\r\n", rune(next[0])) {
			return next[0] == '{'
		}
		_, _ = body.Discard(1)
	}
}

// streamResponsesJSONReply replays a complete chat reply as the event
// sequence a streaming client expects.
func (b *Bridge) streamResponsesJSONReply(w http.ResponseWriter, r *http.Request, body io.Reader, call *responsesChatCall, start time.Time) {
	chatResp, rawResp, ok := readResponsesChatReply(w, body)
	if !ok {
		return
	}
	b.tokens.RecordClientUsageFromBytes(detectClientName(r), rawResp)
	call.markServed(w)
	stream := newResponsesStream(w, call.model())
	stream.sendOpening()
	stream.handleChatMessage(chatResponseMessage(chatResp))
	stream.usage = responsesStreamUsage(mapFromAny(chatResp["usage"]))
	stream.sendClosing()
	if b.cfg.Debug {
		log.Printf("POST /v1/responses(->chat) JSON as SSE -> 200 (%s)", time.Since(start).Round(time.Millisecond))
	}
}

// pumpResponsesStream feeds upstream SSE lines to the stream until [DONE] or
// the end of the body. When the upstream was cut short it returns the message
// for the client and the cause for the disconnect log.
func (b *Bridge) pumpResponsesStream(r *http.Request, stream *responsesStream, body io.Reader) (failure string, cause error) {
	clientName := detectClientName(r)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		b.tokens.RecordStreamLineUsage(clientName, []byte(line))
		if !stream.handleLine(line) {
			return "", nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "upstream stream could not be read: " + err.Error(), err
	}
	if !stream.finished {
		return "upstream stream ended before completion", io.ErrUnexpectedEOF
	}
	return "", nil
}

// --- Responses output items and usage -----------------------------------------

func responsesOutputMessage(id, status string, content []any) map[string]any {
	return map[string]any{"id": id, "type": "message", "status": status, "role": "assistant", "content": content}
}

func responsesOutputText(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
}

// responsesOutputFunctionCall builds a function_call item. The item id is the
// bridge's own (fc_ prefix); call_id is the upstream tool call id that the
// client echoes back in function_call_output.
func responsesOutputFunctionCall(itemID, callID, name, arguments, status string) map[string]any {
	return map[string]any{
		"id":        itemID,
		"type":      "function_call",
		"status":    status,
		"call_id":   callID,
		"name":      name,
		"arguments": arguments,
	}
}

// chatResponseMessage returns the first choice's message, or nil.
func chatResponseMessage(chatResp map[string]any) map[string]any {
	choices, _ := chatResp["choices"].([]any)
	if len(choices) == 0 {
		return nil
	}
	choice, _ := choices[0].(map[string]any)
	return mapFromAny(choice["message"])
}

// responsesOutputToolCalls converts the tool calls of a complete chat message
// into function_call items; a call without an id gets a generated one.
func responsesOutputToolCalls(msg map[string]any) []any {
	toolCalls, _ := msg["tool_calls"].([]any)
	var items []any
	for _, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]any)
		if !ok {
			continue
		}
		callID, _ := toolCall["id"].(string)
		if callID == "" {
			callID = randID("call")
		}
		fn, _ := toolCall["function"].(map[string]any)
		name, _ := fn["name"].(string)
		items = append(items, responsesOutputFunctionCall(randID("fc"), callID, name, chatToolCallArguments(fn["arguments"]), "completed"))
	}
	return items
}

// chatToolCallArguments returns the arguments string of an upstream tool call;
// an upstream that sends a JSON object instead of a string is tolerated.
func chatToolCallArguments(arguments any) string {
	if arguments == nil {
		return ""
	}
	return responsesArgumentsString(arguments)
}

// responsesStreamUsage converts chat usage for response.completed. It returns
// nil when the upstream reported none; a missing total is the sum.
func responsesStreamUsage(usage map[string]any) map[string]any {
	if len(usage) == 0 {
		return nil
	}
	input := int64FromAny(usage["prompt_tokens"])
	output := int64FromAny(usage["completion_tokens"])
	total := int64FromAny(usage["total_tokens"])
	if total == 0 {
		total = input + output
	}
	return map[string]any{"input_tokens": input, "output_tokens": output, "total_tokens": total}
}

// --- streaming: chat-completions chunks -> Responses events -------------------

// responsesStreamItem is an output item being streamed. close emits its
// closing events and returns the completed item for response.completed.
type responsesStreamItem interface {
	close(s *responsesStream) map[string]any
}

// responsesStreamMessage is the assistant text item; it is opened by the
// first text delta, so a tool-only reply has none.
type responsesStreamMessage struct {
	outIdx int
	itemID string
	text   strings.Builder
}

// responsesStreamToolCall accumulates one streamed function call.
type responsesStreamToolCall struct {
	outIdx int
	itemID string
	callID string
	name   string
	args   strings.Builder
}

// responsesStream turns chat-completions SSE chunks into Responses events.
// Items get their output_index in the order they first appear upstream.
type responsesStream struct {
	w         http.ResponseWriter
	flusher   http.Flusher
	respID    string
	model     string
	createdAt int64
	sequence  int
	message   *responsesStreamMessage
	toolCalls map[int]*responsesStreamToolCall // by upstream tool call index
	items     []responsesStreamItem            // by output_index
	usage     map[string]any
	finished  bool // the upstream sent a finish reason or [DONE]
}

// newResponsesStream commits the 200 SSE response; errors can no longer be
// reported as a status after this.
func newResponsesStream(w http.ResponseWriter, model string) *responsesStream {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	return &responsesStream{
		w:         w,
		flusher:   flusher,
		respID:    randID("resp"),
		model:     model,
		createdAt: time.Now().Unix(),
		toolCalls: map[int]*responsesStreamToolCall{},
	}
}

// send writes one event; every event carries the next sequence_number.
func (s *responsesStream) send(event string, data map[string]any) {
	data["type"] = event
	data["sequence_number"] = s.sequence
	s.sequence++
	payload, _ := json.Marshal(data)
	_, _ = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, payload)
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

func (s *responsesStream) response(status string, output []any) map[string]any {
	return map[string]any{
		"id":         s.respID,
		"object":     "response",
		"created_at": s.createdAt,
		"status":     status,
		"model":      s.model,
		"output":     output,
	}
}

func (s *responsesStream) sendOpening() {
	s.send("response.created", map[string]any{"response": s.response("in_progress", []any{})})
	s.send("response.in_progress", map[string]any{"response": s.response("in_progress", []any{})})
}

// handleLine consumes one upstream SSE line. It returns false at [DONE];
// lines that are not a usable data chunk are skipped. A finish reason or
// [DONE] marks the reply as complete.
func (s *responsesStream) handleLine(line string) bool {
	if !strings.HasPrefix(line, "data:") {
		return true
	}
	dataStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if dataStr == "[DONE]" {
		s.finished = true
		return false
	}
	var chunk map[string]any
	if err := json.Unmarshal([]byte(dataStr), &chunk); err != nil {
		return true
	}
	if usage := responsesStreamUsage(mapFromAny(chunk["usage"])); usage != nil {
		s.usage = usage
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return true
	}
	c0, _ := choices[0].(map[string]any)
	if reason, _ := c0["finish_reason"].(string); reason != "" {
		s.finished = true
	}
	s.handleDelta(mapFromAny(c0["delta"]))
	return true
}

func mapFromAny(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func (s *responsesStream) handleDelta(delta map[string]any) {
	if textDelta, ok := delta["content"].(string); ok && textDelta != "" {
		s.handleTextDelta(textDelta)
	}
	toolCalls, _ := delta["tool_calls"].([]any)
	for _, rawToolCall := range toolCalls {
		if toolCall, ok := rawToolCall.(map[string]any); ok {
			s.handleToolCallDelta(toolCall)
		}
	}
}

func (s *responsesStream) handleTextDelta(textDelta string) {
	if s.message == nil {
		s.openMessage()
	}
	s.message.text.WriteString(textDelta)
	s.send("response.output_text.delta", map[string]any{
		"item_id":       s.message.itemID,
		"output_index":  s.message.outIdx,
		"content_index": 0,
		"delta":         textDelta,
	})
}

func (s *responsesStream) openMessage() {
	msg := &responsesStreamMessage{outIdx: len(s.items), itemID: randID("msg")}
	s.message = msg
	s.items = append(s.items, msg)
	s.send("response.output_item.added", map[string]any{
		"output_index": msg.outIdx,
		"item":         responsesOutputMessage(msg.itemID, "in_progress", []any{}),
	})
	s.send("response.content_part.added", map[string]any{
		"item_id":       msg.itemID,
		"output_index":  msg.outIdx,
		"content_index": 0,
		"part":          responsesOutputText(""),
	})
}

func (msg *responsesStreamMessage) close(s *responsesStream) map[string]any {
	text := msg.text.String()
	s.send("response.output_text.done", map[string]any{
		"item_id":       msg.itemID,
		"output_index":  msg.outIdx,
		"content_index": 0,
		"text":          text,
	})
	s.send("response.content_part.done", map[string]any{
		"item_id":       msg.itemID,
		"output_index":  msg.outIdx,
		"content_index": 0,
		"part":          responsesOutputText(text),
	})
	item := responsesOutputMessage(msg.itemID, "completed", []any{responsesOutputText(text)})
	s.send("response.output_item.done", map[string]any{"output_index": msg.outIdx, "item": item})
	return item
}

func (s *responsesStream) handleToolCallDelta(toolCall map[string]any) {
	idx := intFromAnyClamped(toolCall["index"])
	st, exists := s.toolCalls[idx]
	if !exists {
		st = s.openToolCall(idx, toolCall)
	}
	fn, _ := toolCall["function"].(map[string]any)
	argDelta, _ := fn["arguments"].(string)
	if argDelta == "" {
		return
	}
	st.args.WriteString(argDelta)
	s.send("response.function_call_arguments.delta", map[string]any{
		"item_id":      st.itemID,
		"output_index": st.outIdx,
		"delta":        argDelta,
	})
}

func (s *responsesStream) openToolCall(idx int, toolCall map[string]any) *responsesStreamToolCall {
	callID, _ := toolCall["id"].(string)
	if callID == "" {
		callID = randID("call")
	}
	fn, _ := toolCall["function"].(map[string]any)
	fnName, _ := fn["name"].(string)
	st := &responsesStreamToolCall{outIdx: len(s.items), itemID: randID("fc"), callID: callID, name: fnName}
	s.toolCalls[idx] = st
	s.items = append(s.items, st)
	s.send("response.output_item.added", map[string]any{
		"output_index": st.outIdx,
		"item":         responsesOutputFunctionCall(st.itemID, st.callID, st.name, "", "in_progress"),
	})
	return st
}

func (st *responsesStreamToolCall) close(s *responsesStream) map[string]any {
	arguments := st.args.String()
	s.send("response.function_call_arguments.done", map[string]any{
		"item_id":      st.itemID,
		"output_index": st.outIdx,
		"arguments":    arguments,
	})
	item := responsesOutputFunctionCall(st.itemID, st.callID, st.name, arguments, "completed")
	s.send("response.output_item.done", map[string]any{"output_index": st.outIdx, "item": item})
	return item
}

// handleChatMessage replays a complete chat message as one delta, so a
// non-streamed reply produces the same events as a streamed one.
func (s *responsesStream) handleChatMessage(msg map[string]any) {
	toolCalls, _ := msg["tool_calls"].([]any)
	deltas := make([]any, 0, len(toolCalls))
	for index, rawToolCall := range toolCalls {
		toolCall, ok := rawToolCall.(map[string]any)
		if !ok {
			continue
		}
		fn := mapFromAny(toolCall["function"])
		deltas = append(deltas, map[string]any{
			"index":    index,
			"id":       toolCall["id"],
			"function": map[string]any{"name": fn["name"], "arguments": chatToolCallArguments(fn["arguments"])},
		})
	}
	s.handleDelta(map[string]any{"content": msg["content"], "tool_calls": deltas})
}

// sendFailed ends a stream whose upstream was cut short. Open items are not
// closed: the client must not take the partial output for a complete reply.
func (s *responsesStream) sendFailed(message string) {
	response := s.response("failed", []any{})
	response["error"] = map[string]any{"code": "upstream_stream_error", "message": message}
	s.send("response.failed", map[string]any{"response": response})
}

// sendClosing closes every open item in output order and completes the
// response with the full output list and, when reported, the usage.
func (s *responsesStream) sendClosing() {
	output := []any{}
	for _, item := range s.items {
		output = append(output, item.close(s))
	}
	response := s.response("completed", output)
	if s.usage != nil {
		response["usage"] = s.usage
	}
	s.send("response.completed", map[string]any{"response": response})
}

// --- Responses input -> chat messages ---------------------------------------

// responsesInputMessages returns the chat messages as []any, the shape the
// shared request helpers (smart routing, context trimming, vault RAG) expect
// from a decoded chat request.
func responsesInputMessages(req map[string]any) []any {
	messages := []any{} // never nil: a nil slice would be sent as JSON null
	if inst, ok := req["instructions"].(string); ok && strings.TrimSpace(inst) != "" {
		messages = append(messages, map[string]any{"role": "system", "content": inst})
	}
	switch input := req["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": input})
	case []any:
		for _, item := range input {
			messages = appendResponsesInputItem(messages, item)
		}
	}
	return messages
}

func appendResponsesInputItem(messages []any, item any) []any {
	switch it := item.(type) {
	case string:
		return append(messages, map[string]any{"role": "user", "content": it})
	case map[string]any:
		return appendResponsesInputObject(messages, it)
	}
	return messages
}

func appendResponsesInputObject(messages []any, item map[string]any) []any {
	itemType, _ := item["type"].(string)
	_, hasRole := item["role"].(string)
	switch {
	case itemType == "function_call_output":
		return append(messages, map[string]any{
			"role":         "tool",
			"tool_call_id": item["call_id"],
			"content":      item["output"],
		})
	case itemType == "function_call":
		return appendResponsesFunctionCall(messages, item)
	case itemType == "" || itemType == "message" || hasRole:
		return append(messages, responsesMessageItem(item))
	}
	// Reasoning, item references and hosted tool calls have no chat equivalent.
	return messages
}

func responsesMessageItem(item map[string]any) map[string]any {
	role, _ := item["role"].(string)
	if role == "" {
		role = "user"
	} else if role == "developer" {
		role = "system"
	}
	content := item["content"]
	if parts, ok := content.([]any); ok {
		content = responsesChatContent(parts)
	}
	return map[string]any{"role": role, "content": content}
}

// responsesChatContent flattens text-only parts into one string, which every
// chat upstream accepts. A message with an image keeps its parts, in chat
// form, so the image reaches the model and smart routing can see it.
func responsesChatContent(parts []any) any {
	var chatParts []any
	var texts []string
	hasImage := false
	for _, part := range parts {
		chatPart := responsesChatContentPart(part)
		if chatPart == nil {
			continue
		}
		chatParts = append(chatParts, chatPart)
		if text, ok := chatPart["text"].(string); ok {
			texts = append(texts, text)
		} else {
			hasImage = true
		}
	}
	if hasImage {
		return chatParts
	}
	return strings.Join(texts, "\n")
}

// responsesChatContentPart returns a chat text or image_url part, or nil for
// parts with neither text nor an image URL.
func responsesChatContentPart(part any) map[string]any {
	switch p := part.(type) {
	case string:
		return map[string]any{"type": "text", "text": p}
	case map[string]any:
		if text, ok := p["text"].(string); ok {
			return map[string]any{"type": "text", "text": text}
		}
		imageURL, ok := p["image_url"].(string)
		if p["type"] != "input_image" || !ok || imageURL == "" {
			return nil
		}
		image := map[string]any{"url": imageURL}
		if detail, ok := p["detail"].(string); ok && detail != "" {
			image["detail"] = detail
		}
		return map[string]any{"type": "image_url", "image_url": image}
	}
	return nil
}

// appendResponsesFunctionCall records a prior tool call as an assistant turn.
// Chat completions keeps all calls of one turn, and the text said with them,
// in a single assistant message, so the call joins an assistant message that
// directly precedes it.
func appendResponsesFunctionCall(messages []any, item map[string]any) []any {
	callID, _ := item["call_id"].(string)
	if callID == "" {
		callID, _ = item["id"].(string)
	}
	toolCall := map[string]any{
		"id":   callID,
		"type": "function",
		"function": map[string]any{
			"name":      item["name"],
			"arguments": responsesArgumentsString(item["arguments"]),
		},
	}
	if len(messages) > 0 {
		if last, _ := messages[len(messages)-1].(map[string]any); last["role"] == "assistant" {
			calls, _ := last["tool_calls"].([]any)
			last["tool_calls"] = append(calls, toolCall)
			return messages
		}
	}
	return append(messages, map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{toolCall}})
}

// responsesArgumentsString returns tool call arguments as the JSON string the
// chat API requires, whatever shape the client sent.
func responsesArgumentsString(arguments any) string {
	switch args := arguments.(type) {
	case string:
		return args
	case nil:
		return "{}"
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// --- Responses request fields -> chat request fields --------------------------

// responsesChatPassthroughFields lists the Responses request fields that the
// chat API accepts with the same value, and the chat field that carries them.
var responsesChatPassthroughFields = []struct{ from, to string }{
	{"temperature", "temperature"},
	{"max_output_tokens", "max_tokens"},
	{"top_p", "top_p"},
	{"user", "user"},
	{"seed", "seed"},
	{"presence_penalty", "presence_penalty"},
	{"frequency_penalty", "frequency_penalty"},
	{"stop", "stop"},
}

func copyResponsesPassthroughFields(req, out map[string]any) {
	for _, field := range responsesChatPassthroughFields {
		if value, ok := req[field.from]; ok && value != nil {
			out[field.to] = value
		}
	}
}

// applyResponsesTools forwards function tools. tool_choice and
// parallel_tool_calls go out only with them: chat-completions servers reject
// both when the request has no tools.
func applyResponsesTools(req, out map[string]any) {
	chatTools := responsesChatTools(req["tools"])
	if len(chatTools) == 0 {
		return
	}
	out["tools"] = chatTools
	if choice := responsesChatToolChoice(req["tool_choice"]); choice != nil {
		out["tool_choice"] = choice
	}
	if parallel, ok := req["parallel_tool_calls"].(bool); ok {
		out["parallel_tool_calls"] = parallel
	}
}

// responsesChatTools keeps function tools only; hosted tools (web search,
// file search, ...) have no local equivalent. Like the messages, the list is
// a []any so the shared request helpers recognise it.
func responsesChatTools(raw any) []any {
	tools, _ := raw.([]any)
	var chatTools []any
	for _, tool := range tools {
		tm, ok := tool.(map[string]any)
		if !ok || tm["type"] != "function" {
			continue
		}
		fn, nested := tm["function"].(map[string]any)
		if !nested {
			fn = map[string]any{
				"name":        tm["name"],
				"description": tm["description"],
				"parameters":  tm["parameters"],
			}
		}
		chatTools = append(chatTools, map[string]any{"type": "function", "function": fn})
	}
	return chatTools
}

// responsesChatToolChoice returns nil for choices chat cannot express, such
// as a hosted tool.
func responsesChatToolChoice(raw any) any {
	switch choice := raw.(type) {
	case string:
		if choice != "" {
			return choice
		}
	case map[string]any:
		if choice["type"] != "function" {
			return nil
		}
		if _, nested := choice["function"].(map[string]any); nested {
			return choice
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": choice["name"]}}
	}
	return nil
}

// responsesChatResponseFormat converts Responses text.format into the chat
// response_format, or nil when there is none to forward.
func responsesChatResponseFormat(req map[string]any) map[string]any {
	text, _ := req["text"].(map[string]any)
	format, _ := text["format"].(map[string]any)
	switch format["type"] {
	case "json_object", "text":
		return map[string]any{"type": format["type"]}
	case "json_schema":
		schema := map[string]any{}
		for _, key := range []string{"name", "description", "schema", "strict"} {
			if value, ok := format[key]; ok && value != nil {
				schema[key] = value
			}
		}
		return map[string]any{"type": "json_schema", "json_schema": schema}
	}
	return nil
}
