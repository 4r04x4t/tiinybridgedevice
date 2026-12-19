package main

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// auditLogf writes the syslog copy of each new admin record. Bridge output
// goes to logd on OpenWrt, so a remote syslog server (log_ip) keeps the trail
// without any flash write. A seam for tests.
var auditLogf = log.Printf

// auditedChangePaths are the admin routes whose POST, PUT, PATCH or DELETE
// changes state. The list is explicit on purpose: several admin POSTs only
// read or test (hf/ollama/chat, modeltest, research, selftest, searches) and
// would fill the trail with noise.
var auditedChangePaths = map[string]bool{
	"/router/settings": true, "/router/wifi": true, "/router/vpn": true, "/router/devices/select": true,
	"/router/autostart": true, "/router/telegram": true, "/router/telegram/command": true, "/router/time": true,
	"/router/factory-reset": true, "/router/upload-sysupgrade": true, "/router/upload-tplink": true,
	"/router/token": true, "/router/tokens/ephemeral": true, "/router/transport": true, "/router/dyndns": true,
	"/router/presets": true, "/router/pipelines": true, "/router/webhooks": true, "/router/route": true,
	"/router/route/aliases": true, "/router/config/import": true, "/router/logs": true, "/router/logs/level": true,
	"/router/hf/import": true, "/router/hf/import/config": true, "/router/hf/ollama/pull": true,
	"/router/hf/ollama/delete": true, "/router/hf/ollama/pull-url": true, "/router/hf/ollama/sharded": true,
	"/router/hf/ollama/upload": true, "/router/openwebui-account": true,
	"/router/memory/stop-webapps": true,
	"/router/hf/ollama/load":      true, "/router/hf/ollama/unload": true,
}

// auditedChangePrefixes are route trees where every changing method is a
// change (approving agent actions, agent definitions and runs, the external
// MCP registry).
var auditedChangePrefixes = []string{"/router/telegram/approvals", "/router/agents", "/router/ext-mcp"}

func isAuditedChange(method, path string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return false
	}
	if auditedChangePaths[path] || isDeviceSystemPath(path) || strings.Contains(path, "/unload_all") {
		return true
	}
	for _, prefix := range auditedChangePrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

type auditRequestKey struct{}

// auditRequestState lets a handler add detail (its own action name and
// reason) to the one record of its request instead of adding a second one.
type auditRequestState struct {
	mu       sync.Mutex
	finished bool
	action   string
	result   string
	reason   string
	// plainReason is the reason of a record that keeps the generic action.
	plainReason string
}

// takeDetail stores the detail of an admin record made while the request
// runs. It reports false once the request has been recorded.
func (s *auditRequestState) takeDetail(action, result, reason string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return false
	}
	s.action, s.result, s.reason = action, result, reason
	return true
}

// auditRequestReason sets the reason of the admin_change record of r, for a
// handler that keeps the generic action. The caller passes only checked,
// short values (a server name), never a token or free text.
func auditRequestReason(r *http.Request, reason string) {
	state, _ := r.Context().Value(auditRequestKey{}).(*auditRequestState)
	if state == nil {
		return
	}
	state.mu.Lock()
	if !state.finished {
		state.plainReason = reason
	}
	state.mu.Unlock()
}

func auditRequestDetail(r *http.Request, action, result, reason string) bool {
	state, _ := r.Context().Value(auditRequestKey{}).(*auditRequestState)
	return state != nil && state.takeDetail(action, result, reason)
}

// beginAdminAudit prepares the record of a state-changing admin request. It
// runs after authentication, so the actor is the credential the bridge
// checked. Other requests pass through unchanged.
func (b *Bridge) beginAdminAudit(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request, func()) {
	if !isAuditedChange(r.Method, r.URL.Path) {
		return w, r, func() {}
	}
	state := &auditRequestState{}
	r = r.WithContext(context.WithValue(r.Context(), auditRequestKey{}, state))
	sw := &auditStatusWriter{ResponseWriter: w}
	actor := b.auditActor(r)
	return sw, r, func() {
		// A panicking handler is recorded as failed, then the panic goes on
		// to recoverHTTPPanic (or, for http.ErrAbortHandler, to the server).
		if value := recover(); value != nil {
			finishAdminAudit(r, state, actor, auditPanicResult(value))
			panic(value)
		}
		finishAdminAudit(r, state, actor, auditStatusResult(sw.status))
	}
}

// finishAdminAudit adds the one record of the request. result comes from the
// reply status, or says the handler panicked; a handler's own detail only
// refines a successful result.
func finishAdminAudit(r *http.Request, state *auditRequestState, actor, result string) {
	state.mu.Lock()
	state.finished = true
	action, detail, reason, plainReason := state.action, state.result, state.reason, state.plainReason
	state.mu.Unlock()
	rec := AuditRecord{
		Actor: actor, Label: detectClientName(r), IP: requestRemoteIP(r.RemoteAddr),
		Action: "admin_change", Method: r.Method, Path: r.URL.Path, Result: result, Reason: plainReason,
	}
	if action != "" {
		rec.Action, rec.Reason = action, reason
		if rec.Result == "ok" && detail != "" {
			rec.Result = detail
		}
	}
	addAuditRecord(rec)
}

// auditPanicResult is the result of a request whose handler panicked.
func auditPanicResult(value any) string {
	if value == http.ErrAbortHandler {
		return "error aborted"
	}
	return "error panic"
}

func auditStatusResult(status int) string {
	if status < http.StatusBadRequest {
		return "ok"
	}
	return "error " + strconv.Itoa(status)
}

// auditActor names the credential of r: "admin", "client:<name>", "kiosk",
// "open" (no credentials configured), "telegram:<user id>" for a bot command
// the bridge serves to itself, or "internal". The self-declared client name
// and User-Agent are only a label: anyone can set them.
func (b *Bridge) auditActor(r *http.Request) string {
	if r.RemoteAddr == internalRemoteAddr {
		if id := tgSenderID(r.Context()); id != 0 {
			return "telegram:" + strconv.FormatInt(id, 10)
		}
		return "internal"
	}
	if !b.bridgeAuthConfigured() {
		return "open"
	}
	if b.isAdminRequest(r) {
		return "admin"
	}
	tok := extractClientBearerOrKey(r)
	if name, ok := matchClientTokenInList(b.cfg.ClientTokens, tok); ok {
		return "client:" + name
	}
	if entry, ok := matchEphemeralToken(tok); ok {
		return "client:" + strings.ToLower(strings.TrimSpace(entry.Name))
	}
	if b.isKioskCredential(r) {
		return "kiosk"
	}
	return "unknown"
}

// auditStatusWriter remembers the reply status. It keeps Flush and Unwrap,
// so streaming replies and http.ResponseController still work.
type auditStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *auditStatusWriter) WriteHeader(code int) {
	if w.status == 0 && code >= http.StatusOK {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *auditStatusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *auditStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *auditStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logAuditRecord writes the syslog copy of a new admin record. Every field
// is already cut and free of control characters.
func logAuditRecord(rec AuditRecord) {
	auditLogf("[audit] action=%s result=%q actor=%s ip=%s method=%s path=%s reason=%q",
		rec.Action, rec.Result, rec.Actor, rec.IP, rec.Method, rec.Path, rec.Reason)
}
