package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxProxyStreamLineBytes = 32 * 1024

// proxyReplyReadHook runs when the pipeline starts to read the upstream reply.
// Tests use it to see what the pipeline still holds at that point.
var proxyReplyReadHook = func(*proxyPipeline) {}

// readProxyRequestBody reads a client body into the pipeline. It is a variable
// so that tests can count the reads.
var readProxyRequestBody = readRequestBody

type proxyPipeline struct {
	targetURL        string
	hostHeader       string
	baseTargetURL    string
	baseHostHeader   string
	authKind         string
	localModel       string
	rawRequest       []byte
	inferenceRequest map[string]any
	isModels         bool
	isLargeUpload    bool
	bodyRead         bool
	maxAttempts      int
	authRefreshed    bool
	degradedFallback bool
	clientGone       bool // the client left while the request was prepared
	response         *http.Response
}

func proxyLargeUploadPath(path string) bool {
	return strings.HasPrefix(path, "/v1/files") ||
		strings.HasPrefix(path, "/v1/audio/transcriptions") ||
		strings.HasPrefix(path, "/v1/audio/translations") ||
		strings.HasPrefix(path, "/manage/vault/")
}

// proxyWebSocketUpgrade tunnels a WebSocket handshake to the upstream. Only a
// GET can be a handshake (RFC 6455); any other method carrying the same two
// headers is an ordinary request and must take the normal pipeline with its
// queue, guardrails, accounting and error normalisation.
func (b *Bridge) proxyWebSocketUpgrade(w http.ResponseWriter, r *http.Request, targetURL, hostHeader string) bool {
	if r.Method != http.MethodGet || !isWebSocketUpgrade(r) {
		return false
	}
	upstream, err := url.Parse(targetURL)
	if err != nil || upstream.Host == "" {
		return false
	}
	b.proxyUpgradeToTarget(w, r, upstream, hostHeader)
	return true
}

func (b *Bridge) acquireProxyInferenceSlot(w http.ResponseWriter, r *http.Request, start time.Time) (func(), bool) {
	if r.Method != http.MethodPost || !isInferencePath(r.URL.Path) {
		return func() {}, true
	}
	release, ok := b.acquireInferenceSlot(r.Context())
	if ok {
		// An agent run hands the slot back early: see handleTiinyAgentChat.
		release = shareRequestInferenceSlot(r, release)
		b.ensureAuthFromRequest(r.Context(), r)
		return release, true
	}
	logDisconnect(r, start, "npu_queue", r.Context().Err())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write(normalizeErrorBytes(http.StatusServiceUnavailable,
		[]byte(`{"error":"request_cancelled","message":"Request cancelled while waiting in NPU queue"}`)))
	return nil, false
}

func newProxyPipeline(r *http.Request, targetURL, hostHeader string, isModels bool) *proxyPipeline {
	pipeline := &proxyPipeline{
		targetURL:      targetURL,
		hostHeader:     hostHeader,
		baseTargetURL:  targetURL,
		baseHostHeader: hostHeader,
		authKind:       "tiiny",
		isModels:       isModels,
		isLargeUpload:  proxyLargeUploadPath(r.URL.Path) || streamsUploadByContext(r),
		maxAttempts:    3,
	}
	if pipeline.isLargeUpload {
		// A streamed body is consumed by the first attempt.
		pipeline.maxAttempts = 1
	}
	return pipeline
}

// markServed sets the routing headers. It runs only when a reply from the
// model is about to be written, so error replies never carry them.
func (pipeline *proxyPipeline) markServed(w http.ResponseWriter) {
	if pipeline.localModel == "" {
		return
	}
	w.Header().Set("X-Tiiny-Served-By", "local:"+pipeline.localModel)
	if pipeline.degradedFallback {
		w.Header().Set("X-Tiiny-Degraded", "true")
	}
}

func (b *Bridge) prepareProxyPipeline(w http.ResponseWriter, r *http.Request, pipeline *proxyPipeline) bool {
	if r.Body != nil && pipeline.isLargeUpload && r.Method == http.MethodPost &&
		strings.Contains(r.URL.Path, "audio/") {
		if model := peekMultipartModel(r); model != "" {
			b.ensureModelRunning(r.Context(), model)
		}
	}
	if r.Body == nil || pipeline.isLargeUpload {
		return true
	}
	if !pipeline.readBody(w, r) {
		return false
	}
	raw := pipeline.rawRequest
	if b.routeHFCompletion(r, pipeline) {
		return true
	}
	if r.Method != http.MethodPost || !isInferencePath(r.URL.Path) {
		return true
	}
	// A body with more JSON values than the limit is refused, not forwarded
	// undecoded: decoding it could take many times its size in memory.
	if b.refuseTooManyJSONValues(w, r, raw) {
		return false
	}
	var request map[string]any
	if json.Unmarshal(raw, &request) != nil {
		return true
	}
	pipeline.inferenceRequest = request
	if model, _ := request["model"].(string); model != "" {
		if agent, isAgent := parseTiinyAgentModel(model); isAgent {
			b.handleTiinyAgentChat(w, r, raw, agent)
			return false
		}
		if b.handoffHFResponses(w, r, raw, model) {
			return false
		}
	}
	return b.applyProxyInferenceTransforms(w, r, pipeline)
}

func (b *Bridge) applyProxyInferenceTransforms(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
) bool {
	request := pipeline.inferenceRequest
	// The tool instruction is part of the prompt: it goes in before the
	// context guardrail so that the guardrail counts it.
	changed := prepareToolCallingProtocol(request)
	// Ollama models are not in the Tiiny model lists: a request for the Ollama
	// upstream is neither refused nor autoloaded by those lists.
	autoload := !b.isOllamaUpstreamHost(pipeline.baseHostHeader)
	mapChanged, ok := b.prepareInferenceMapWithWriter(w, r, request, autoload)
	if !ok {
		return false
	}
	if mapChanged {
		changed = true
	}
	if r.Context().Err() != nil {
		// The client has gone away (the context trim stopped early for it):
		// nothing is re-encoded or sent for it.
		pipeline.clientGone = true
		return false
	}
	// Smart routing sets the served-by header while resolving the model; it is
	// set again by markServed, once a model reply is actually being written.
	w.Header().Del("X-Tiiny-Served-By")
	if prepareStructuredOutput(request, r.URL.Path) {
		changed = true
	}
	if changed {
		// Encode once, and only when something changed: an untouched request is
		// forwarded as the client sent it. The old buffer is dropped first so it
		// can be collected while the new one is built.
		pipeline.rawRequest = nil
		pipeline.rawRequest, _ = marshalProxyRequest(request)
	}
	if model, _ := request["model"].(string); model != "" {
		pipeline.localModel = model
		if target, host, auth := b.resolveInferenceTarget(model, r.URL.Path); target != "" {
			pipeline.targetURL, pipeline.hostHeader, pipeline.authKind = target, host, auth
		}
	}
	return true
}

func (b *Bridge) runProxyAttempts(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	start time.Time,
) bool {
	for attempt := 1; attempt <= pipeline.maxAttempts; attempt++ {
		if !b.ensureProxyCircuit(w, r, pipeline) {
			return false
		}
		request, releaseBody, err := b.newProxyPipelineRequest(r, pipeline)
		if err != nil {
			b.circuits.Release(pipeline.targetURL)
			if !b.writeHFSendFailure(w, err) {
				writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
			}
			return false
		}
		pipeline.response, err = b.upstreamClient(pipeline.authKind).Do(request)
		// Redirects and transport retries resend the body inside Do only.
		releaseBody()
		if err != nil {
			b.circuits.RecordError(r.Context(), pipeline.targetURL, err)
			logDisconnect(r, start, "upstream_do", err)
			if !b.writeHFSendFailure(w, openWebUITransportError(pipeline.authKind, err)) {
				writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
			}
			return false
		}
		b.circuits.Record(pipeline.targetURL, circuitResponseHealthy(pipeline.response.StatusCode))
		retry, stop := b.refreshProxyAuthentication(r, w, pipeline)
		if stop {
			return false
		}
		if retry {
			attempt--
			continue
		}
		if pipeline.response.StatusCode != 529 || attempt >= pipeline.maxAttempts {
			return true
		}
		if !b.waitOutProxyOverload(w, r, pipeline, attempt, start) {
			return false
		}
	}
	return pipeline.response != nil
}

// waitOutProxyOverload closes a 529 reply and waits for its Retry-After
// before the next attempt. It returns false when the client went away while
// waiting; a normalized 503 has then been written and the disconnect logged,
// so the recorded status is never an empty 200.
func (b *Bridge) waitOutProxyOverload(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	attempt int,
	start time.Time,
) bool {
	wait := parseRetryAfter(pipeline.response.Header.Get("Retry-After"))
	_ = pipeline.response.Body.Close()
	if b.cfg.Debug {
		log.Printf("%s %s -> 529 (model loading), retrying in %s (attempt %d/%d)",
			r.Method, r.URL.Path, wait, attempt, pipeline.maxAttempts)
	}
	if waitForProxyRetry(r, wait) {
		return true
	}
	logDisconnect(r, start, "retry_backoff", r.Context().Err())
	writeProxyNormalizedError(w, http.StatusServiceUnavailable,
		`{"error":"request_cancelled","message":"Request cancelled while waiting to retry an overloaded upstream"}`)
	return false
}

func (b *Bridge) ensureProxyCircuit(w http.ResponseWriter, r *http.Request, pipeline *proxyPipeline) bool {
	allowed, circuitName := b.circuits.Allow(pipeline.targetURL)
	if !allowed && !pipeline.degradedFallback && pipeline.inferenceRequest != nil {
		pipeline.targetURL, pipeline.hostHeader, pipeline.authKind, pipeline.localModel,
			pipeline.rawRequest, pipeline.degradedFallback = b.switchToDegradedModel(
			r.Context(), r, pipeline.inferenceRequest, pipeline.baseTargetURL, pipeline.baseHostHeader)
		if pipeline.degradedFallback {
			allowed, circuitName = b.circuits.Allow(pipeline.targetURL)
		}
	}
	if allowed {
		return true
	}
	if b.writeLockedDiskError(w) {
		return false
	}
	writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "circuit_open",
		"upstream circuit is open: "+circuitName)
	return false
}

func (b *Bridge) newProxyPipelineRequest(r *http.Request, pipeline *proxyPipeline) (*http.Request, func(), error) {
	var request *http.Request
	release := func() {}
	var err error
	if pipeline.isLargeUpload {
		request, err = http.NewRequestWithContext(r.Context(), r.Method, pipeline.targetURL, r.Body)
	} else {
		request, release, err = newBufferedUpstreamRequest(r, r.Method, pipeline.targetURL, pipeline.rawRequest)
	}
	if err != nil {
		return nil, nil, err
	}
	request.Host = pipeline.hostHeader
	if pipeline.isLargeUpload && r.ContentLength > 0 {
		request.ContentLength = r.ContentLength
	}
	applyProxyRequestHeaders(request, r)
	if err := b.applyTargetAuth(request, r, pipeline.authKind); err != nil {
		release()
		return nil, nil, err
	}
	return request, release, nil
}

func applyProxyRequestHeaders(target, source *http.Request) {
	for _, name := range []string{"Content-Type", "Accept", "X-Tiiny-Model-Instance", "X-EGRESS"} {
		if value := source.Header.Get(name); value != "" {
			target.Header.Set(name, value)
		}
	}
}

func (b *Bridge) refreshProxyAuthentication(
	r *http.Request,
	w http.ResponseWriter,
	pipeline *proxyPipeline,
) (bool, bool) {
	if pipeline.authKind == "openwebui" && !pipeline.authRefreshed && b.renewOpenWebUISession(r.Context(), pipeline.response) {
		_ = pipeline.response.Body.Close()
		pipeline.authRefreshed = true
		return true, false
	}
	if pipeline.response.StatusCode != http.StatusUnauthorized ||
		pipeline.authKind != "tiiny" || pipeline.authRefreshed {
		return false, false
	}
	stale := b.auth.Get()
	refreshed, err := b.refreshTiinyAuth(r.Context(), stale)
	if err != nil {
		_ = pipeline.response.Body.Close()
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return false, true
	}
	if !refreshed {
		return false, false
	}
	_ = pipeline.response.Body.Close()
	pipeline.authRefreshed = true
	if pipeline.streamsRequestBody(r) {
		writeProxyUploadRetryRequired(w)
		return false, true
	}
	return true, false
}

// streamsRequestBody reports whether the client's body went straight to the
// upstream. Such a body is consumed by the first attempt and cannot be sent
// a second time (uploads are never buffered in RAM).
func (pipeline *proxyPipeline) streamsRequestBody(r *http.Request) bool {
	return pipeline.isLargeUpload && r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
}

// writeProxyUploadRetryRequired tells the client to repeat a streamed upload
// whose first attempt was rejected with a stale device token. The token has
// been refreshed, so the repeated upload will be accepted.
func writeProxyUploadRetryRequired(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "upload_retry_required",
		"The device session was renewed while this upload was in flight; the upload was not stored. Send the upload again.")
}

func waitForProxyRetry(r *http.Request, wait time.Duration) bool {
	select {
	case <-r.Context().Done():
		return false
	case <-time.After(wait):
		return true
	}
}

func (b *Bridge) applyProxyModelFallback(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	start time.Time,
) bool {
	if pipeline.inferenceRequest == nil || pipeline.degradedFallback {
		return true
	}
	fallback, readErr := isFallbackResponse(pipeline.response)
	nextModel, hasNext := nextFallbackModel(b.cfg.FallbackChain, pipeline.localModel)
	if readErr != nil || !fallback || !hasNext {
		return true
	}
	_ = pipeline.response.Body.Close()
	pipeline.inferenceRequest["model"] = nextModel
	pipeline.rawRequest, _ = json.Marshal(pipeline.inferenceRequest)
	pipeline.targetURL = pipeline.baseTargetURL
	pipeline.hostHeader = pipeline.baseHostHeader
	pipeline.authKind = "tiiny"
	if target, host, auth := b.resolveInferenceTarget(nextModel, r.URL.Path); target != "" {
		pipeline.targetURL, pipeline.hostHeader, pipeline.authKind = target, host, auth
	}
	if pipeline.authKind == "tiiny" {
		// An hf.co/ model lives in OpenWebUI's Ollama, not the native runtime.
		b.ensureModelRunning(r.Context(), nextModel)
	}
	request, err := b.newProxyAttemptRequest(r, pipeline.targetURL, pipeline.hostHeader,
		pipeline.authKind, pipeline.rawRequest)
	if err == nil {
		pipeline.response, err = b.upstreamClient(pipeline.authKind).Do(request)
	}
	if err != nil {
		logDisconnect(r, start, "fallback_upstream_do", err)
		if !b.writeHFSendFailure(w, openWebUITransportError(pipeline.authKind, err)) {
			writeOpenAIError(w, http.StatusBadGateway, "server_error", "fallback_upstream_error", err.Error())
		}
		return false
	}
	pipeline.localModel = nextModel
	return true
}

func (b *Bridge) writeProxyPipelineResponse(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	start time.Time,
) {
	response := pipeline.response
	pipeline.releaseRequest()
	if freed := response.Header.Get(hfFreedHeader); freed != "" {
		w.Header().Set(hfFreedHeader, freed)
	}
	proxyReplyReadHook(pipeline)
	if b.writeHFProxyError(w, pipeline) {
		return
	}
	if b.writeProxyErrorResponse(w, r, response, start) {
		return
	}
	contentType := response.Header.Get("Content-Type")
	if isStreamingContentType(contentType) {
		pipeline.markServed(w)
		b.writeProxyStreamResponse(w, r, response, contentType, start)
		return
	}
	if !proxyReplyIsInspected(contentType) {
		pipeline.markServed(w)
		streamProxyBody(w, r, response, nil, start)
		return
	}
	raw, contentType, ok := b.readAndRepairProxyResponse(w, r, pipeline, contentType, start)
	if !ok {
		return
	}
	if pipeline.isModels {
		if normalized, err := normalizeModelsBytes(raw); err == nil {
			raw, contentType = normalized, "application/json"
		}
	} else if strings.Contains(contentType, "application/json") {
		b.recordProxyJSONResponse(r, raw)
	}
	if pipeline.response.StatusCode < http.StatusBadRequest {
		pipeline.markServed(w)
	}
	writeProxyFinalResponse(w, r, pipeline.response, pipeline.hostHeader, raw, contentType, start, b.cfg.Debug)
}

func (b *Bridge) writeProxyErrorResponse(
	w http.ResponseWriter,
	r *http.Request,
	response *http.Response,
	start time.Time,
) bool {
	if response.StatusCode < http.StatusBadRequest {
		return false
	}
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxProxyErrorResponseBytes))
	b.tokens.RecordUpstreamError()
	if response.StatusCode == http.StatusBadGateway && b.writeLockedDiskError(w) {
		return true
	}
	if b.cfg.Debug {
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, response.StatusCode,
			time.Since(start).Round(time.Millisecond))
	}
	if retryAfter := response.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(normalizeErrorBytes(response.StatusCode, raw))
	return true
}

func (b *Bridge) writeProxyStreamResponse(
	w http.ResponseWriter,
	r *http.Request,
	response *http.Response,
	contentType string,
	start time.Time,
) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(response.StatusCode)
	flusher, _ := w.(http.Flusher)
	reader := bufio.NewReaderSize(response.Body, maxProxyStreamLineBytes)
	clientName := detectClientName(r)
	discardLongLine := false
	for {
		line, err := reader.ReadSlice('\n')
		if len(line) > 0 {
			if !discardLongLine && err != bufio.ErrBufferFull {
				b.tokens.RecordStreamLineUsage(clientName, line)
			}
			if err == bufio.ErrBufferFull {
				discardLongLine = true
			}
			_, _ = w.Write(line)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		discardLongLine = false
		if err != nil {
			if err != io.EOF {
				logDisconnect(r, start, "sse_stream", err)
				abortCutReply(w)
			}
			break
		}
	}
	if b.cfg.Debug {
		log.Printf("%s %s SSE -> %d (%s)", r.Method, r.URL.Path, response.StatusCode,
			time.Since(start).Round(time.Millisecond))
	}
}

func (b *Bridge) readAndRepairProxyResponse(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	contentType string,
	start time.Time,
) ([]byte, string, bool) {
	raw, err := io.ReadAll(io.LimitReader(pipeline.response.Body, maxProxyJSONResponseBytes+1))
	if err != nil {
		logDisconnect(r, start, "upstream_read", err)
		writeProxyNormalizedError(w, http.StatusBadGateway, err.Error())
		return nil, contentType, false
	}
	if len(raw) > maxProxyJSONResponseBytes {
		// Too large to inspect: pass it through as it is.
		pipeline.markServed(w)
		streamProxyBody(w, r, pipeline.response, raw, start)
		return nil, contentType, false
	}
	reply := &decodedProxyReply{}
	if hasToolRequest(pipeline.inferenceRequest) {
		b.repairProxyToolResponse(r, pipeline, reply, &raw, &contentType)
		if normalized, changed := normalizeToolReply(reply, raw); changed {
			raw, contentType = normalized, "application/json"
		}
	}
	if !b.repairProxyStructuredResponse(w, r, pipeline, reply, &raw, &contentType) {
		return nil, contentType, false
	}
	return raw, contentType, true
}

// repairProxyToolResponse asks the model once more when its reply is a
// broken fallback tool call. The repair is best effort: when the second call
// fails, cannot be read or returns an error status, the original reply stays.
func (b *Bridge) repairProxyToolResponse(
	r *http.Request,
	pipeline *proxyPipeline,
	reply *decodedProxyReply,
	raw *[]byte,
	contentType *string,
) {
	if payload, err := reply.get(*raw); err != nil || !toolPayloadNeedsRepair(payload) {
		return
	}
	reply.reset() // the repair replaces the reply; do not hold the old one meanwhile
	repair, err := b.retryToolCall(r, pipeline.inferenceRequest, pipeline.targetURL,
		pipeline.hostHeader, pipeline.authKind)
	if err != nil {
		log.Printf("[tools] repair call failed, keeping the original reply: %v", err)
		return
	}
	updated, err := io.ReadAll(io.LimitReader(repair.Body, maxProxyJSONResponseBytes))
	_ = repair.Body.Close()
	if err != nil || repair.StatusCode >= http.StatusBadRequest {
		log.Printf("[tools] repair call unusable (status %d, read error %v), keeping the original reply",
			repair.StatusCode, err)
		return
	}
	pipeline.response = repair
	*raw = updated
	*contentType = repair.Header.Get("Content-Type")
}

// repairProxyStructuredResponse asks the model once more when its reply does
// not match the requested JSON schema. Like the tool repair it is best
// effort: when the second call fails, cannot be read, is too large or returns
// an error status, the original reply stays. Only a repair reply that is
// itself invalid is refused; false is then returned with a 422 written.
func (b *Bridge) repairProxyStructuredResponse(
	w http.ResponseWriter,
	r *http.Request,
	pipeline *proxyPipeline,
	reply *decodedProxyReply,
	raw *[]byte,
	contentType *string,
) bool {
	schema, structured := structuredResponseSchema(pipeline.inferenceRequest)
	if !structured || pipeline.response.StatusCode >= http.StatusBadRequest {
		return true
	}
	validationErr := validateStructuredReply(r.Context(), reply, *raw, schema)
	if validationErr == nil {
		return true
	}
	reply.reset()
	repair, updated, ok := b.fetchStructuredRepair(r, pipeline, validationErr)
	if !ok {
		return true
	}
	pipeline.response = repair
	*raw = updated
	*contentType = repair.Header.Get("Content-Type")
	validationErr = validateStructuredReply(r.Context(), reply, *raw, schema)
	if validationErr != nil {
		writeOpenAIError(w, http.StatusUnprocessableEntity, "invalid_request_error",
			"structured_output_invalid", validationErr.Error())
		return false
	}
	return true
}

// fetchStructuredRepair makes the repair call and reads its reply. It returns
// false when the reply cannot replace the original one.
func (b *Bridge) fetchStructuredRepair(
	r *http.Request,
	pipeline *proxyPipeline,
	validationErr error,
) (*http.Response, []byte, bool) {
	repair, err := b.retryStructuredResponse(r, pipeline.inferenceRequest, validationErr,
		pipeline.targetURL, pipeline.hostHeader, pipeline.authKind)
	if err != nil {
		log.Printf("[structured] repair call failed, keeping the original reply: %v", err)
		return nil, nil, false
	}
	updated, err := io.ReadAll(io.LimitReader(repair.Body, maxProxyJSONResponseBytes+1))
	_ = repair.Body.Close()
	if err != nil || repair.StatusCode >= http.StatusBadRequest || len(updated) > maxProxyJSONResponseBytes {
		log.Printf("[structured] repair call unusable (status %d, %d bytes, read error %v), keeping the original reply",
			repair.StatusCode, len(updated), err)
		return nil, nil, false
	}
	return repair, updated, true
}

func (b *Bridge) recordProxyJSONResponse(r *http.Request, raw []byte) {
	recordReplyUsage(b.tokens, detectClientName(r), raw)
	if strings.HasPrefix(r.URL.Path, "/manage/auth/") {
		if token := extractTokenFromJSON(raw); token != "" {
			b.auth.Set(token)
		}
	}
}

func writeProxyFinalResponse(
	w http.ResponseWriter,
	r *http.Request,
	response *http.Response,
	hostHeader string,
	raw []byte,
	contentType string,
	start time.Time,
	debug bool,
) {
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(raw)
	logProxyFinalResponse(r, response, hostHeader, raw, start, debug)
}

func writeProxyNormalizedError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(normalizeErrorBytes(status, []byte(message)))
}

func logProxyFinalResponse(
	r *http.Request,
	response *http.Response,
	hostHeader string,
	raw []byte,
	start time.Time,
	debug bool,
) {
	if !debug && response.StatusCode < http.StatusBadRequest {
		return
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	if response.StatusCode < http.StatusBadRequest {
		log.Printf("[%s] %s %s -> %d (%s)", detectClientName(r), r.Method, r.URL.Path,
			response.StatusCode, elapsed)
		return
	}
	preview := strings.TrimSpace(string(raw))
	if len(preview) > 180 {
		preview = preview[:180] + "..."
	}
	log.Printf("[%s] %s %s (host=%s) -> %d (%s): %s", detectClientName(r),
		r.Method, r.URL.Path, hostHeader, response.StatusCode, elapsed, preview)
}

const (
	// maxProxyJSONResponseBytes is how much of an upstream reply is held in
	// memory for normalisation and usage accounting. Larger replies and
	// replies that are not text are streamed through untouched.
	maxProxyJSONResponseBytes  = 4 * 1024 * 1024
	maxProxyErrorResponseBytes = 256 * 1024
)

// proxyReplyIsInspected reports whether a reply of this type is read into
// memory so the bridge can normalise it. Audio, images and file downloads are
// not: on the router they would not fit in RAM.
func proxyReplyIsInspected(contentType string) bool {
	lower := strings.ToLower(contentType)
	return lower == "" || strings.Contains(lower, "json") || strings.HasPrefix(lower, "text/")
}

// streamProxyBody sends an upstream reply to the client without buffering.
// prefix holds bytes that were already read from the body.
func streamProxyBody(w http.ResponseWriter, r *http.Request, response *http.Response, prefix []byte, start time.Time) {
	for _, header := range []string{"Content-Type", "Content-Disposition"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	if response.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(response.ContentLength, 10))
	}
	w.WriteHeader(response.StatusCode)
	if _, err := copyAndFlush(w, io.MultiReader(bytes.NewReader(prefix), response.Body)); err != nil {
		logDisconnect(r, start, "upstream_body", err)
	}
}

// readBody reads the client body into the pipeline, unless the caller has
// already handed it over (proxyReadBody).
func (pipeline *proxyPipeline) readBody(w http.ResponseWriter, r *http.Request) bool {
	if pipeline.bodyRead {
		return true
	}
	raw, err := readProxyRequestBody(r.Body, r.ContentLength)
	if err != nil {
		writeBodyReadError(w, err)
		return false
	}
	pipeline.rawRequest = raw
	pipeline.bodyRead = true
	return true
}

// runProxyPipeline sends the request upstream and writes the reply. The
// caller holds the inference slot when the request needs one.
func (b *Bridge) runProxyPipeline(w http.ResponseWriter, r *http.Request, pipeline *proxyPipeline, start time.Time) {
	if !b.prepareProxyPipeline(w, r, pipeline) {
		if pipeline.clientGone {
			logDisconnect(r, start, "prepare", r.Context().Err())
		}
		return
	}
	if !b.runProxyAttempts(w, r, pipeline, start) {
		return
	}
	if !b.applyProxyModelFallback(w, r, pipeline, start) {
		return
	}
	defer pipeline.response.Body.Close()
	b.writeProxyPipelineResponse(w, r, pipeline, start)
}

// proxyReadBody proxies a request whose body the caller has already read and
// hands over, so the pipeline does not read a second copy of it. The caller
// holds the inference slot.
func (b *Bridge) proxyReadBody(w http.ResponseWriter, r *http.Request, targetURL, hostHeader string, body []byte, start time.Time) {
	pipeline := newProxyPipeline(r, targetURL, hostHeader, false)
	pipeline.rawRequest = body
	pipeline.bodyRead = true
	b.runProxyPipeline(w, r, pipeline, start)
}

// proxyWithHostBody is proxyWithHost for a body the caller has already read.
// It waits for the inference slot first, as doProxy does.
func (b *Bridge) proxyWithHostBody(w http.ResponseWriter, r *http.Request, base *url.URL, hostHeader, path string, body []byte, start time.Time) {
	targetURL, effHost := b.effectiveTarget(base, path, r.URL.RawQuery)
	if hostHeader != "" {
		effHost = hostHeader
	}
	release, ok := b.acquireProxyInferenceSlot(w, r, start)
	if !ok {
		return
	}
	defer release()
	b.proxyReadBody(w, r, targetURL, effHost, body, start)
}
