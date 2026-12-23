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
	"strings"
	"time"
)

// Helpers behind handleResponsesViaChat: the OpenAI Responses API served by
// translating to and from the local chat-completions upstream.

const responsesChatMaxAttempts = 3

// responsesChatCall is the translated chat-completions request plus the
// upstream it is currently aimed at; a model fallback re-aims it.
type responsesChatCall struct {
	chatReq        map[string]any
	chatBytes      []byte
	targetURL      string
	hostHeader     string
	baseTargetURL  string
	baseHostHeader string
	authKind       string
	authRefreshed  bool
	degraded       bool // fell back because the circuit of its first target was open
}

// model is the model the call currently targets; a model fallback changes it.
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
	rawReq, err := readRequestBody(r.Body, r.ContentLength)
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
	if _, ok := b.prepareInferenceMapWithWriter(w, r, chatReq, true); !ok {
		return nil, false
	}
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
			return b.fallbackResponsesChatReply(w, r, call, resp, start)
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

// fallbackResponsesChatReply asks the next model of the fallback chain, once,
// when the final reply says that the model is overloaded, unloading or out of
// memory, as applyProxyModelFallback does for chat. Any other reply is
// returned unchanged, as is one from a model already reached by a fallback.
func (b *Bridge) fallbackResponsesChatReply(w http.ResponseWriter, r *http.Request, call *responsesChatCall, resp *http.Response, start time.Time) (*http.Response, bool) {
	if _, hasNext := nextFallbackModel(b.cfg.FallbackChain, call.model()); !hasNext || call.degraded {
		return resp, true
	}
	// isFallbackResponse closes the body and leaves a buffered copy in resp.
	if fallback, err := isFallbackResponse(resp); err != nil || !fallback || !b.switchResponsesChatModel(r, call) {
		return resp, true
	}
	return b.doResponsesChatAttempt(w, r, call, start)
}

// allowResponsesChatTarget checks the circuit breaker and, once per request,
// moves to the next fallback model when the target's circuit is open.
func (b *Bridge) allowResponsesChatTarget(w http.ResponseWriter, r *http.Request, call *responsesChatCall) bool {
	allowed, circuitName := b.circuits.Allow(call.targetURL)
	if !allowed && !call.degraded && b.switchResponsesChatModel(r, call) {
		call.degraded = true
		allowed, circuitName = b.circuits.Allow(call.targetURL)
	}
	if !allowed {
		if !b.writeLockedDiskError(w) {
			writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "circuit_open", "upstream circuit is open: "+circuitName)
		}
		return false
	}
	return true
}

// switchResponsesChatModel re-aims the call at the next model of the fallback
// chain. It returns false when there is none.
func (b *Bridge) switchResponsesChatModel(r *http.Request, call *responsesChatCall) bool {
	targetURL, hostHeader, authKind, _, chatBytes, ok :=
		b.switchToDegradedModel(r.Context(), r, call.chatReq, call.baseTargetURL, call.baseHostHeader)
	if !ok {
		return false
	}
	call.targetURL, call.hostHeader, call.authKind, call.chatBytes = targetURL, hostHeader, authKind, chatBytes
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
	if err := b.applyTargetAuth(upReq, r, call.authKind); err != nil {
		if !b.writeHFSendFailure(w, err) {
			writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		}
		return nil, false
	}

	resp, err := b.upstreamClient(call.authKind).Do(upReq)
	if err != nil {
		// A client that left says nothing about the upstream's health.
		b.circuits.RecordError(r.Context(), call.targetURL, err)
		logDisconnect(r, start, "upstream_do", err)
		if !b.writeHFSendFailure(w, openWebUITransportError(call.authKind, err)) {
			writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		}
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
// refused, as is one that carries an error instead of an answer. It returns
// false when an error reply has been written.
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
	if message := chatReplyErrorMessage(chatResp); message != "" {
		writeOpenAIError(w, http.StatusBadGateway, "server_error", "upstream_error", "upstream error: "+message)
		return nil, nil, false
	}
	return chatResp, rawResp, true
}

// chatReplyErrorMessage returns the error message of a complete reply that
// has an error and no choices, else "".
func chatReplyErrorMessage(chatResp map[string]any) string {
	if choices, _ := chatResp["choices"].([]any); len(choices) > 0 || chatResp["error"] == nil {
		return ""
	}
	raw, _ := json.Marshal(chatResp["error"])
	return openAIStreamErrorMessage(raw)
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
	stream.truncated = chatReplyTruncated(chatResp)
	stream.usage = responsesStreamUsage(mapFromAny(chatResp["usage"]))
	stream.sendClosing()
	if b.cfg.Debug {
		log.Printf("POST /v1/responses(->chat) JSON as SSE -> 200 (%s)", time.Since(start).Round(time.Millisecond))
	}
}

// pumpResponsesStream feeds upstream SSE lines to the stream until [DONE] or
// the end of the body. When the upstream failed or was cut short it returns
// the message for the client and the cause for the disconnect log.
func (b *Bridge) pumpResponsesStream(r *http.Request, stream *responsesStream, body io.Reader) (failure string, cause error) {
	clientName := detectClientName(r)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes()) // valid until the next Scan
		b.tokens.RecordStreamLineUsage(clientName, line)
		if !stream.handleLine(line) {
			if stream.failure != "" {
				return stream.failure, errors.New(stream.failure)
			}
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

// chatReplyTruncated reports whether a complete chat reply was cut at the
// token limit.
func chatReplyTruncated(chatResp map[string]any) bool {
	choices, _ := chatResp["choices"].([]any)
	choice, _ := firstMap(choices)
	return choice["finish_reason"] == "length"
}

// markResponseIncomplete gives a response cut at the token limit the status
// and the reason that the Responses API defines for it. The limit cut the last
// output item, so that item is incomplete too.
func markResponseIncomplete(response map[string]any) {
	response["status"] = "incomplete"
	response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	output, _ := response["output"].([]any)
	if len(output) == 0 {
		return
	}
	if item, ok := output[len(output)-1].(map[string]any); ok {
		item["status"] = "incomplete"
	}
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

// responsesStreamUsage converts chat usage for the closing event. It returns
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
// closing events and returns the finished item for the response's output.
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
	finished  bool   // the upstream sent a finish reason or [DONE]
	truncated bool   // the finish reason was "length": cut at the token limit
	failure   string // the error the upstream reported inside the stream
	out       []byte // reused event buffer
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
	s.writeEvent(event, payload)
}

// responsesTextDelta and responsesArgumentsDelta are the per-token events.
// Their fields are in the sorted key order json.Marshal gives a map, so they
// encode to the same bytes as send did, without a map per token.
type responsesTextDelta struct {
	ContentIndex   int    `json:"content_index"`
	Delta          string `json:"delta"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	SequenceNumber int    `json:"sequence_number"`
	Type           string `json:"type"`
}

type responsesArgumentsDelta struct {
	Delta          string `json:"delta"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	SequenceNumber int    `json:"sequence_number"`
	Type           string `json:"type"`
}

// nextSequence returns the sequence_number of the next event.
func (s *responsesStream) nextSequence() int {
	s.sequence++
	return s.sequence - 1
}

// writeEvent writes "event: X\ndata: payload\n\n" in one Write and flushes.
func (s *responsesStream) writeEvent(event string, payload []byte) {
	s.out = append(s.out[:0], "event: "...)
	s.out = append(s.out, event...)
	s.out = append(s.out, "\ndata: "...)
	s.out = append(s.out, payload...)
	s.out = append(s.out, "\n\n"...)
	_, _ = s.w.Write(s.out)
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

// chatStreamChunk is the part of a chat-completions stream chunk the adapter
// reads. The loosely typed fields stay raw and are used only when they hold
// the expected JSON type, so an odd upstream shape is ignored field by field
// as with a generic map, without decoding the whole chunk into one.
type chatStreamChunk struct {
	Error   json.RawMessage    `json:"error"`
	Usage   json.RawMessage    `json:"usage"`
	Choices []chatStreamChoice `json:"choices"`
}

type chatStreamChoice struct {
	FinishReason json.RawMessage `json:"finish_reason"`
	Delta        chatStreamDelta `json:"delta"`
}

type chatStreamDelta struct {
	Content   json.RawMessage   `json:"content"`
	ToolCalls []json.RawMessage `json:"tool_calls"` // decoded one by one: rare
}

type chatStreamToolCall struct {
	Index    json.RawMessage `json:"index"`
	ID       json.RawMessage `json:"id"`
	Function struct {
		Name      json.RawMessage `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

// rawJSONString returns raw as a string when it is a JSON string, else "".
func rawJSONString(raw json.RawMessage) string {
	if len(raw) == 0 || raw[0] != '"' {
		return ""
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// decodeChatStreamChunk decodes one data payload. A field of an unexpected
// type is left empty and the rest is still used; only a payload that is not
// JSON at all is skipped.
func decodeChatStreamChunk(data []byte) (chatStreamChunk, bool) {
	var chunk chatStreamChunk
	if err := json.Unmarshal(data, &chunk); err != nil {
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			return chunk, false
		}
	}
	return chunk, true
}

// handleLine consumes one upstream SSE line. It returns false at [DONE] and at
// an error chunk, whose message it keeps in failure; lines that are not a
// usable data chunk are skipped. A finish reason or [DONE] marks the reply as
// complete.
func (s *responsesStream) handleLine(line []byte) bool {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return true
	}
	data := bytes.TrimSpace(line[len("data:"):])
	if string(data) == "[DONE]" {
		s.finished = true
		return false
	}
	chunk, ok := decodeChatStreamChunk(data)
	if !ok {
		return true
	}
	if message := openAIStreamErrorMessage(chunk.Error); message != "" {
		s.failure = "upstream error: " + message
		return false
	}
	if len(chunk.Usage) > 0 && chunk.Usage[0] == '{' {
		var usage map[string]any // once per stream
		_ = json.Unmarshal(chunk.Usage, &usage)
		if converted := responsesStreamUsage(usage); converted != nil {
			s.usage = converted
		}
	}
	if len(chunk.Choices) == 0 {
		return true
	}
	if reason := rawJSONString(chunk.Choices[0].FinishReason); reason != "" {
		s.finished = true
		s.truncated = reason == "length"
	}
	s.handleDelta(chunk.Choices[0].Delta)
	return true
}

func mapFromAny(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func (s *responsesStream) handleDelta(delta chatStreamDelta) {
	if textDelta := rawJSONString(delta.Content); textDelta != "" {
		s.handleTextDelta(textDelta)
	}
	for _, raw := range delta.ToolCalls {
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var toolCall chatStreamToolCall
		_ = json.Unmarshal(raw, &toolCall)
		s.handleToolCallDelta(toolCall)
	}
}

func (s *responsesStream) handleTextDelta(textDelta string) {
	if s.message == nil {
		s.openMessage()
	}
	s.message.text.WriteString(textDelta)
	const event = "response.output_text.delta"
	payload, _ := json.Marshal(responsesTextDelta{Delta: textDelta, ItemID: s.message.itemID,
		OutputIndex: s.message.outIdx, SequenceNumber: s.nextSequence(), Type: event})
	s.writeEvent(event, payload)
}

// closingStatus is the status an item ends with. The token limit cuts the last
// item: a client may run a tool call as soon as its item is done, so half of
// its arguments must not look like a complete call.
func (s *responsesStream) closingStatus(outIdx int) string {
	if s.truncated && outIdx == len(s.items)-1 {
		return "incomplete"
	}
	return "completed"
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
	item := responsesOutputMessage(msg.itemID, s.closingStatus(msg.outIdx), []any{responsesOutputText(text)})
	s.send("response.output_item.done", map[string]any{"output_index": msg.outIdx, "item": item})
	return item
}

func (s *responsesStream) handleToolCallDelta(toolCall chatStreamToolCall) {
	var index any // decoded as a generic value to keep intFromAnyClamped's rules
	if len(toolCall.Index) > 0 {
		_ = json.Unmarshal(toolCall.Index, &index)
	}
	idx := intFromAnyClamped(index)
	st, exists := s.toolCalls[idx]
	if !exists {
		st = s.openToolCall(idx, toolCall)
	}
	argDelta := rawJSONString(toolCall.Function.Arguments)
	if argDelta == "" {
		return
	}
	st.args.WriteString(argDelta)
	const event = "response.function_call_arguments.delta"
	payload, _ := json.Marshal(responsesArgumentsDelta{Delta: argDelta, ItemID: st.itemID,
		OutputIndex: st.outIdx, SequenceNumber: s.nextSequence(), Type: event})
	s.writeEvent(event, payload)
}

func (s *responsesStream) openToolCall(idx int, toolCall chatStreamToolCall) *responsesStreamToolCall {
	callID := rawJSONString(toolCall.ID)
	if callID == "" {
		callID = randID("call")
	}
	fnName := rawJSONString(toolCall.Function.Name)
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
	item := responsesOutputFunctionCall(st.itemID, st.callID, st.name, arguments, s.closingStatus(st.outIdx))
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
	// Once per reply: re-encode the delta so it takes the streamed path.
	raw, _ := json.Marshal(map[string]any{"content": msg["content"], "tool_calls": deltas})
	var delta chatStreamDelta
	_ = json.Unmarshal(raw, &delta)
	s.handleDelta(delta)
}

// sendFailed ends a stream whose upstream failed or was cut short. Open items
// are not closed: the client must not take the partial output for a complete
// reply.
func (s *responsesStream) sendFailed(message string) {
	response := s.response("failed", []any{})
	response["error"] = map[string]any{"code": "upstream_stream_error", "message": message}
	s.send("response.failed", map[string]any{"response": response})
}

// sendClosing closes every open item in output order and ends the response with
// the full output list and, when reported, the usage. A reply cut at the token
// limit ends as incomplete, so the client does not take it for a full answer.
func (s *responsesStream) sendClosing() {
	output := []any{}
	for _, item := range s.items {
		output = append(output, item.close(s))
	}
	response := s.response("completed", output)
	if s.usage != nil {
		response["usage"] = s.usage
	}
	event := "response.completed"
	if s.truncated {
		event = "response.incomplete"
		markResponseIncomplete(response)
	}
	s.send(event, map[string]any{"response": response})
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
			"content":      responsesToolOutput(item["output"]),
		})
	case itemType == "function_call":
		return appendResponsesFunctionCall(messages, item)
	case itemType == "" || itemType == "message" || hasRole:
		return append(messages, responsesMessageItem(item))
	}
	// Reasoning, item references and hosted tool calls have no chat equivalent.
	return messages
}

// responsesToolOutput returns a tool output as the plain text a chat "tool"
// message carries. In a list of parts an image or a file becomes a short note,
// as in the Anthropic adapter; any other output, normally a string, is kept.
func responsesToolOutput(output any) any {
	parts, ok := output.([]any)
	if !ok {
		return output
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		text, isText := responsesChatContentPart(part)["text"].(string)
		if !isText {
			text = anthropicOmittedBlockNote(mapFromAny(part))
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n")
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
