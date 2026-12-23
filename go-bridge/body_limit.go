package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

// defaultMaxBodyBytes caps request bodies on every route except the streamed
// uploads (isLargeUploadPath). The router's init script lowers it through
// TIINY_MAX_BODY_BYTES, because one inference body is held in memory several
// times over while it is decoded and forwarded.
const defaultMaxBodyBytes int64 = 4 * 1024 * 1024

// marshalProxyRequest re-encodes a decoded inference request. It is a variable
// so that tests can count the re-encodings.
var marshalProxyRequest = json.Marshal

// registerBodyLimitFlag adds --max-body-bytes, whose default comes from
// TIINY_MAX_BODY_BYTES, and --max-json-values, the decode limit derived from it.
func registerBodyLimitFlag(fs *flag.FlagSet, cfg *Config) {
	fs.Int64Var(&cfg.MaxBodyBytes, "max-body-bytes", maxBodyBytesFromEnv(),
		"Request body cap in bytes for every route except streamed uploads (0 = 4 MiB)")
	registerJSONValuesFlag(fs, cfg)
}

// maxBodyBytesFromEnv reads TIINY_MAX_BODY_BYTES; a missing, invalid or
// non-positive value means the built-in default.
func maxBodyBytesFromEnv() int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("TIINY_MAX_BODY_BYTES")), 10, 64)
	if err != nil || value <= 0 {
		return defaultMaxBodyBytes
	}
	return value
}

func (b *Bridge) maxBodyBytes() int64 {
	return effectiveMaxBodyBytes(b.cfg)
}

func effectiveMaxBodyBytes(cfg Config) int64 {
	if cfg.MaxBodyBytes > 0 {
		return cfg.MaxBodyBytes
	}
	return defaultMaxBodyBytes
}

// bodyTooLarge reports whether err comes from a body that went past the cap
// set by http.MaxBytesReader, and returns that cap.
func bodyTooLarge(err error) (int64, bool) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return tooLarge.Limit, true
	}
	return 0, false
}

func bodyTooLargeMessage(limit int64) string {
	return fmt.Sprintf("request body is larger than the bridge accepts (%d bytes)", limit)
}

// cappedRequestBody is a client body behind the body cap. It keeps the
// uncapped body and notes whether anything has read from it yet, so that the
// one Host-based streamed upload (the Vault subdomain, uncapStreamedUpload)
// can lift the cap before the first read.
type cappedRequestBody struct {
	io.ReadCloser // the http.MaxBytesReader; its Close closes orig
	orig          io.ReadCloser
	read          bool
}

func (body *cappedRequestBody) Read(p []byte) (int, error) {
	body.read = true
	return body.ReadCloser.Read(p)
}

// capRequestBody puts r's body behind the cap. The cap stays in force on
// every bridge route; only uncapStreamedUpload lifts it.
func capRequestBody(w http.ResponseWriter, r *http.Request, limit int64) {
	r.Body = &cappedRequestBody{ReadCloser: http.MaxBytesReader(w, r.Body, limit), orig: r.Body}
}

type streamedUploadKey struct{}

// uncapStreamedUpload lifts the body cap for a request that has reached the
// Vault Host dispatch, which streams the body to the device unread like
// /manage/vault/*. A body that something has already read from keeps its cap.
// The returned request is marked so that the proxy pipeline streams it.
func uncapStreamedUpload(r *http.Request) *http.Request {
	if capped, ok := r.Body.(*cappedRequestBody); ok && !capped.read {
		r.Body = capped.orig
	}
	return r.WithContext(context.WithValue(r.Context(), streamedUploadKey{}, true))
}

// streamsUploadByContext reports whether uncapStreamedUpload marked r.
func streamsUploadByContext(r *http.Request) bool {
	marked, _ := r.Context().Value(streamedUploadKey{}).(bool)
	return marked
}

// refuseDeclaredOversizedBody answers 413 at once when the declared body size
// is already over the cap, so the request does not first wait for the body
// budget or the inference slot only to be refused afterwards. A request to
// the Vault Host subdomain is let through: this early check cannot know yet
// whether a bridge route claims it (then the cap still refuses the body as it
// is read) or the Vault dispatch streams it.
func (b *Bridge) refuseDeclaredOversizedBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || isLargeUploadPath(r.URL.Path) || classifyHostProtocol(r.Host) == "vault" {
		return false
	}
	limit := b.requestBodyCap(r)
	if r.ContentLength <= limit {
		return false
	}
	writeBodyTooLarge(w, r, limit)
	return true
}

// requestBodyCap is the body cap for r. A body that route mode "cloud" streams
// to the cloud unread (cloudStreamsRequestBody) is never held in memory, so a
// cap lowered for memory does not apply to it: it keeps the built-in 4 MiB.
func (b *Bridge) requestBodyCap(r *http.Request) int64 {
	limit := b.maxBodyBytes()
	if limit < defaultMaxBodyBytes && b.cloudStreamsRequestBody(r) {
		return defaultMaxBodyBytes
	}
	return limit
}

// writeBodyTooLarge answers 413 request_too_large, in the Anthropic error
// shape on the Anthropic routes and in the OpenAI shape everywhere else.
func writeBodyTooLarge(w http.ResponseWriter, r *http.Request, limit int64) {
	writeRequestTooLarge(w, r, bodyTooLargeMessage(limit))
}

// writeRequestTooLarge answers 413 request_too_large with message, in the
// error shape of the route.
func writeRequestTooLarge(w http.ResponseWriter, r *http.Request, message string) {
	if strings.HasPrefix(r.URL.Path, "/anthropic/") || strings.HasPrefix(strings.ToLower(r.Host), "anthropic.") {
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "request_too_large", message, 0)
		return
	}
	writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", message)
}

// writeBodyReadError answers a failed body read: 413 when the body went past
// the cap, otherwise 400 as before, both in the OpenAI error shape.
func writeBodyReadError(w http.ResponseWriter, err error) {
	if limit, ok := bodyTooLarge(err); ok {
		writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large",
			bodyTooLargeMessage(limit))
		return
	}
	writeProxyNormalizedError(w, http.StatusBadRequest, err.Error())
}

// releaseRequest drops the request copies once no further attempt can be made,
// so they are not kept alive while a reply of up to 4 MiB is read. The decoded
// request stays only when a tool call or structured-output repair may need it.
func (pipeline *proxyPipeline) releaseRequest() {
	pipeline.rawRequest = nil
	if hasToolRequest(pipeline.inferenceRequest) {
		return
	}
	if _, structured := structuredResponseSchema(pipeline.inferenceRequest); structured {
		return
	}
	pipeline.inferenceRequest = nil
}

var errRequestBodyReleased = errors.New("request body was already sent and released")

// releasingBuffer holds a buffered upstream request body for as long as
// http.Client.Do may still send it: a 307 or 308 redirect and a retry on a
// reused connection read it again through GetBody. The transport keeps the
// *http.Request (and so its Body and GetBody) reachable until the reply has
// been read, so the caller releases the buffer once Do has returned; a copy
// the transport is still writing keeps it until that copy ends.
type releasingBuffer struct {
	mu       sync.Mutex
	data     []byte
	open     int
	released bool
}

// releasingBody is one copy of a releasingBuffer being sent.
type releasingBody struct {
	shared *releasingBuffer
	off    int
	eof    bool
	closed bool
}

// openLocked starts a new copy, or returns nil when the buffer is gone.
func (q *releasingBuffer) openLocked() *releasingBody {
	if q.data == nil {
		return nil
	}
	q.open++
	return &releasingBody{shared: q}
}

func (q *releasingBuffer) dropIfIdleLocked() {
	if q.released && q.open == 0 {
		q.data = nil
	}
}

// release drops the buffer as soon as no copy is being sent any more.
func (q *releasingBuffer) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.released = true
	q.dropIfIdleLocked()
}

// finishLocked ends this copy once, at its last byte or at Close.
func (body *releasingBody) finishLocked() {
	if body.eof || body.closed {
		return
	}
	body.shared.open--
	body.shared.dropIfIdleLocked()
}

func (body *releasingBody) Read(p []byte) (int, error) {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	if body.eof {
		return 0, io.EOF
	}
	if body.closed {
		return 0, errRequestBodyReleased
	}
	data := body.shared.data
	n := copy(p, data[body.off:])
	body.off += n
	if body.off < len(data) {
		return n, nil
	}
	body.finishLocked()
	body.eof = true
	return n, io.EOF
}

func (body *releasingBody) Close() error {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	body.finishLocked()
	body.closed = true
	return nil
}

// getBody serves http.Request.GetBody: a fresh copy of the same buffer, for a
// redirect or a transport retry. After release it fails rather than send a
// short body.
func (body *releasingBody) getBody() (io.ReadCloser, error) {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	if next := body.shared.openLocked(); next != nil {
		return next, nil
	}
	return nil, errRequestBodyReleased
}

func (body *releasingBody) buffered() bool {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	return body.shared.data != nil
}

// newBufferedUpstreamRequest builds an upstream request with a buffered body.
// The caller runs the returned release once http.Client.Do has returned.
func newBufferedUpstreamRequest(r *http.Request, method, target string, data []byte) (*http.Request, func(), error) {
	if len(data) == 0 {
		var body io.Reader
		if data != nil {
			body = http.NoBody
		}
		request, err := http.NewRequestWithContext(r.Context(), method, target, body)
		return request, func() {}, err
	}
	shared := &releasingBuffer{data: data}
	body := shared.openLocked()
	request, err := http.NewRequestWithContext(r.Context(), method, target, body)
	if err != nil {
		return nil, nil, err
	}
	request.ContentLength = int64(len(data))
	request.GetBody = body.getBody
	return request, shared.release, nil
}

// readRequestBody reads a request body like io.ReadAll, but into one buffer of
// the declared size (Content-Length, or a value below 1 when unknown). Growing
// a buffer step by step allocates almost five times the body, which the router
// pays for with evicted code pages. A declared size over the largest body cap
// is not believed.
func readRequestBody(body io.Reader, declared int64) ([]byte, error) {
	if declared < 1 || declared > defaultMaxBodyBytes {
		return io.ReadAll(body)
	}
	// ReadFrom wants MinRead free bytes for the read that finds the end.
	buffer := bytes.NewBuffer(make([]byte, 0, int(declared)+bytes.MinRead))
	_, err := buffer.ReadFrom(body)
	return buffer.Bytes(), err
}
