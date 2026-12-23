package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
)

// tgMaxLocalReplyBytes is how much of a bridge reply a bot command keeps; a
// longer reply (a log, a model list) is cut there.
const tgMaxLocalReplyBytes = 8 << 10

// tgLocalRecorder is the response writer for in-process calls. It keeps the
// first tgMaxLocalReplyBytes of the body and drops the rest, so a large reply
// is never held in memory.
type tgLocalRecorder struct {
	header http.Header
	status int
	body   tgHeadBuffer
}

func (r *tgLocalRecorder) Header() http.Header { return r.header }

func (r *tgLocalRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *tgLocalRecorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(p)
}

// tgServeLocalOverride, when set, takes the in-process requests instead of the
// bridge's own handler. Tests of the command tables set it, so that they do not
// run the router's real admin handlers, which change system settings.
var tgServeLocalOverride func(b *Bridge, w http.ResponseWriter, r *http.Request)

// tgLocalJSON runs a request against the bridge's own API and returns the
// start of the reply. The request goes straight to the handler, in process:
// no socket is opened, so it works whatever address and port the bridge
// listens on. It carries the admin token when one is configured and counts as
// a loopback caller. For a sender who is not an admin its context says that
// no admin privilege may be derived from it, as on the chat path
// (tgChatCompletion): a user-level command such as /research must not run an
// agent as an admin.
func (b *Bridge) tgLocalJSON(ctx context.Context, method, path string, payload any) string {
	return b.tgLocalJSONAs(ctx, "", method, path, payload)
}

// tgLocalJSONAs is tgLocalJSON for a request named as client (X-Tiiny-Client),
// so that it follows that client's route mode, not the one of the outer
// caller; it keeps an X-EGRESS: local the outer HTTP request sent. ""
// leaves it the admin client.
func (b *Bridge) tgLocalJSONAs(ctx context.Context, client, method, path string, payload any) string {
	if tgSenderIsNonAdmin(ctx) {
		ctx = withoutAgentAdmin(ctx)
	}
	explicitLocal := false
	if client != "" {
		ctx, explicitLocal = tgNamedClientContext(ctx)
	}
	var body io.Reader = http.NoBody
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, body)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	// Without a Host the handlers fall back to the bridge's real address,
	// for example in the client configuration they generate.
	req.Host = ""
	req.RemoteAddr = "127.0.0.1:0"
	req.RequestURI = req.URL.RequestURI()
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if client != "" {
		req.Header.Set("X-Tiiny-Client", client)
	}
	if explicitLocal {
		req.Header.Set("X-EGRESS", "local")
	}
	recorder := &tgLocalRecorder{header: make(http.Header), body: tgHeadBuffer{max: tgMaxLocalReplyBytes}}
	if tgServeLocalOverride != nil {
		tgServeLocalOverride(b, recorder, req)
	} else {
		b.ServeHTTP(recorder, req)
	}
	return strings.TrimSpace(string(recorder.body.kept))
}

// tgChatCompletion runs a chat completion against the bridge's own API, in
// process. The request carries the admin token, like every in-process call
// of the bot. For a sender who is not an admin its context therefore says
// that no admin privilege may be derived from it: a "tiiny-agent:" model must
// not run with more rights than the admin-only /agent command would give.
func (b *Bridge) tgChatCompletion(ctx context.Context, payload map[string]any) *httptest.ResponseRecorder {
	if tgSenderIsNonAdmin(ctx) {
		ctx = withoutAgentAdmin(ctx)
	}
	raw, _ := json.Marshal(payload)
	req := newInternalRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(raw)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tiiny-Client", "telegram")
	// Only the header pins the chat: the outer caller's own local route mode
	// does not, the chat follows the telegram client's.
	if explicit, _ := ctx.Value(tgCallerEgressKey{}).(bool); explicit {
		req.Header.Set("X-EGRESS", "local")
	}
	if b.cfg.BridgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.BridgeToken)
	}
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	return rec
}

// tgCallerEgressKey marks a command context whose HTTP request (POST
// /router/telegram/command) itself sent X-EGRESS: local.
type tgCallerEgressKey struct{}

// tgWithCallerEgress records an explicit X-EGRESS: local of the HTTP request
// behind a command, so that a request named as a client keeps it.
func tgWithCallerEgress(ctx context.Context, r *http.Request) context.Context {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-EGRESS")), "local") {
		return context.WithValue(ctx, tgCallerEgressKey{}, true)
	}
	return ctx
}

// tgNamedClientContext is the context of an in-process request named as a
// client. It drops the local-route mark the outer caller's own route mode put
// on ctx, so the request follows the named client's route mode alone; it
// keeps the language and the non-admin mark. It reports whether the outer
// request sent X-EGRESS: local, which the request must carry on.
func tgNamedClientContext(ctx context.Context) (context.Context, bool) {
	explicit, _ := ctx.Value(tgCallerEgressKey{}).(bool)
	return context.WithValue(ctx, agentEgressKey{}, false), explicit
}
