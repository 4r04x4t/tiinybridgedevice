package main

import (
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
// TIINY_MAX_BODY_BYTES.
func registerBodyLimitFlag(fs *flag.FlagSet, cfg *Config) {
	fs.Int64Var(&cfg.MaxBodyBytes, "max-body-bytes", maxBodyBytesFromEnv(),
		"Request body cap in bytes for every route except streamed uploads (0 = 4 MiB)")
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

// releasingBuffer holds a buffered upstream request body until one copy of it
// has been read to the end. The transport keeps the *http.Request (and so its
// Body and GetBody) reachable until the reply has been read; without this the
// whole request would stay in memory for that long.
type releasingBuffer struct {
	mu   sync.Mutex
	data []byte
}

// releasingBody is one read of a releasingBuffer.
type releasingBody struct {
	shared *releasingBuffer
	off    int
	done   bool
}

func newReleasingBody(data []byte) *releasingBody {
	return &releasingBody{shared: &releasingBuffer{data: data}}
}

func (body *releasingBody) Read(p []byte) (int, error) {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	if body.done {
		return 0, io.EOF
	}
	data := body.shared.data
	if data == nil {
		return 0, errRequestBodyReleased
	}
	n := copy(p, data[body.off:])
	body.off += n
	if body.off < len(data) {
		return n, nil
	}
	body.done = true
	body.shared.data = nil
	return n, io.EOF
}

func (body *releasingBody) Close() error { return nil }

// getBody serves http.Request.GetBody: a fresh read of the same buffer, for a
// transport retry before anything was sent. After release it fails rather
// than send a short body.
func (body *releasingBody) getBody() (io.ReadCloser, error) {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	if body.shared.data == nil {
		return nil, errRequestBodyReleased
	}
	return &releasingBody{shared: body.shared}, nil
}

func (body *releasingBody) buffered() bool {
	body.shared.mu.Lock()
	defer body.shared.mu.Unlock()
	return body.shared.data != nil
}

// newBufferedUpstreamRequest builds an upstream request whose buffered body is
// released once it has been sent.
func newBufferedUpstreamRequest(r *http.Request, method, target string, data []byte) (*http.Request, error) {
	if len(data) == 0 {
		var body io.Reader
		if data != nil {
			body = http.NoBody
		}
		return http.NewRequestWithContext(r.Context(), method, target, body)
	}
	body := newReleasingBody(data)
	request, err := http.NewRequestWithContext(r.Context(), method, target, body)
	if err != nil {
		return nil, err
	}
	request.ContentLength = int64(len(data))
	request.GetBody = body.getBody
	return request, nil
}
