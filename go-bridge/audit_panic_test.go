package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// serveAuditedPanic runs a handler that panics with the same defer order as
// ServeHTTP: recoverHTTPPanic first, then the audit record of the request.
func serveAuditedPanic(b *Bridge, w http.ResponseWriter, r *http.Request, value any) {
	defer func() { _ = recover() }() // http.ErrAbortHandler is handed back to the server
	defer b.recoverHTTPPanic(w, r)
	_, _, finishAudit := b.beginAdminAudit(w, r)
	defer finishAudit()
	panic(value)
}

func auditedPanicRequest() *http.Request {
	return lanTestRequest(http.MethodPost, "/router/factory-reset", nil)
}

// A state-changing admin request whose handler panics is not recorded as a
// success: the client gets 500, and the record says the change failed.
func TestAuditPanickingAdminChangeIsNotOK(t *testing.T) {
	useEmptyAuditTrail(t)
	logLines := captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	w := httptest.NewRecorder()
	serveAuditedPanic(bridge, w, auditedPanicRequest(), "boom")

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("reply = %d, want 500", w.Code)
	}
	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Result != "error panic" || recs[0].Path != "/router/factory-reset" {
		t.Fatalf("admin records = %+v, want one with result \"error panic\"", recs)
	}
	if lines := logLines(); len(lines) != 1 || !strings.Contains(lines[0], `result="error panic"`) {
		t.Fatalf("syslog copy = %q", lines)
	}
}

// A request aborted on purpose (http.ErrAbortHandler, a broken client
// connection) is recorded as aborted, and the abort still reaches the server.
func TestAuditAbortedAdminChangeIsNotOK(t *testing.T) {
	useEmptyAuditTrail(t)
	captureAuditLog(t)
	bridge := newRouteTestBridge(t, Config{BridgeToken: "test-admin-token"})
	var reached any
	func() {
		defer func() { reached = recover() }()
		w := httptest.NewRecorder()
		r := auditedPanicRequest()
		defer bridge.recoverHTTPPanic(w, r)
		_, _, finishAudit := bridge.beginAdminAudit(w, r)
		defer finishAudit()
		panic(http.ErrAbortHandler)
	}()
	if reached != http.ErrAbortHandler {
		t.Fatalf("panic value reaching the server = %v, want http.ErrAbortHandler", reached)
	}
	recs := adminAuditRecords()
	if len(recs) != 1 || recs[0].Result != "error aborted" {
		t.Fatalf("admin records = %+v, want one with result \"error aborted\"", recs)
	}
}
