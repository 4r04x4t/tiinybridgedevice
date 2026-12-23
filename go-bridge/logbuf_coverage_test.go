package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRingLogBufferTrimsAndNotifies(t *testing.T) {
	buffer := &ringLogBuffer{
		max:         2,
		maxBytes:    64,
		subscribers: make(map[chan LogRecord]struct{}),
	}
	ch, unsubscribe := buffer.Subscribe()
	t.Cleanup(unsubscribe)

	_, _ = buffer.Write([]byte("[debug] first\n[auth] client=codex failed\n[watchdog] third-line-is-long\n"))
	lines := buffer.Snapshot()
	records := buffer.SnapshotRecords()
	if len(lines) != 2 || len(records) != 2 || strings.Contains(lines[0], "first") {
		t.Fatalf("trimmed lines=%#v records=%#v", lines, records)
	}
	for i := 0; i < 2; i++ {
		select {
		case rec := <-ch:
			if rec.Line == "" || rec.Level == "" || rec.Event == "" {
				t.Fatalf("record = %#v", rec)
			}
		case <-time.After(time.Second):
			t.Fatal("subscriber did not receive log record")
		}
	}
	_, _ = buffer.Write(nil)
	buffer.Clear()
	if len(buffer.Snapshot()) != 0 || len(buffer.SnapshotRecords()) != 0 {
		t.Fatal("clear did not reset log buffer")
	}
}

func TestLogAndAuditHandlersUseBoundedState(t *testing.T) {
	oldLevel := getGlobalLogLevel()
	globalLogBuf.mu.Lock()
	oldMaxLines := globalLogBuf.max
	globalLogBuf.mu.Unlock()
	auditMu.Lock()
	oldAudit := append([]AuditRecord(nil), auditRecords...)
	auditMu.Unlock()
	globalLogBuf.Clear()
	t.Cleanup(func() {
		setGlobalLogLevel(oldLevel)
		globalLogBuf.Clear()
		configureLogBuffer(oldMaxLines)
		auditMu.Lock()
		auditRecords = oldAudit
		auditMu.Unlock()
	})
	_, _ = globalLogBuf.Write([]byte("[auth] client=codex failed\n[watchdog] model ready\nerror timeout client=codex\n"))

	bridge := newRouteTestBridge(t, Config{})
	assertHandlerStatus(t, http.MethodGet, "/router/logs?level=error&client=codex&format=text&limit=1", "", http.StatusOK, bridge.handleRouterLogs)
	rec := httptest.NewRecorder()
	bridge.handleRouterLogs(rec, lanTestRequest(http.MethodGet, "/router/logs?event=model", nil))
	var payload struct {
		Count   int         `json:"count"`
		Records []LogRecord `json:"records"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 1 || len(payload.Records) != 1 || payload.Records[0].Event != "model" {
		t.Fatalf("filtered logs = %#v", payload)
	}
	assertHandlerStatus(t, http.MethodPost, "/router/logs", "", http.StatusMethodNotAllowed, bridge.handleRouterLogs)
	assertHandlerStatus(t, http.MethodGet, "/router/logs/level", "", http.StatusOK, bridge.handleRouterLogsLevel)
	assertHandlerStatus(t, http.MethodPost, "/router/logs/level", `{`, http.StatusBadRequest, bridge.handleRouterLogsLevel)
	assertHandlerStatus(t, http.MethodPost, "/router/logs/level", `{"level":"debug"}`, http.StatusOK, bridge.handleRouterLogsLevel)

	auditMu.Lock()
	auditRecords = nil
	auditMu.Unlock()
	for i := 0; i < maxAuditItems+5; i++ {
		recordAudit(nil, "test", "ok", fmt.Sprint(i))
	}
	if got := len(auditSnapshotClass(auditClassAdmin)); got != maxAuditItems {
		t.Fatalf("audit records = %d", got)
	}
	assertHandlerStatus(t, http.MethodGet, "/router/audit", "", http.StatusOK, bridge.handleRouterAudit)
	assertHandlerStatus(t, http.MethodDelete, "/router/logs", "", http.StatusOK, bridge.handleRouterLogs)

	configureLogBuffer(3)
	globalLogBuf.mu.Lock()
	configuredMax := globalLogBuf.max
	globalLogBuf.mu.Unlock()
	if configuredMax != 3 {
		t.Fatalf("configured buffer max = %d", configuredMax)
	}
}

// writeSignalRecorder tells on wrote that the handler wrote something.
type writeSignalRecorder struct {
	*httptest.ResponseRecorder
	wrote chan struct{}
}

func (r *writeSignalRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(p)
	select {
	case r.wrote <- struct{}{}:
	default:
	}
	return n, err
}

func TestLogStreamEmitsRecordAndStopsOnCancellation(t *testing.T) {
	globalLogBuf.Clear()
	ctx, cancel := context.WithCancel(context.Background())
	req := lanTestRequest(http.MethodGet, "/router/logs/stream?level=warn", nil).WithContext(ctx)
	rec := &writeSignalRecorder{ResponseRecorder: httptest.NewRecorder(), wrote: make(chan struct{}, 1)}
	bridge := newRouteTestBridge(t, Config{})
	done := make(chan struct{})
	go func() {
		bridge.handleRouterLogsStream(rec, req)
		close(done)
	}()

	deadline := time.Now().Add(time.Second)
	for {
		globalLogBuf.mu.Lock()
		subscribers := len(globalLogBuf.subscribers)
		globalLogBuf.mu.Unlock()
		if subscribers > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("log stream did not subscribe")
		}
		time.Sleep(time.Millisecond)
	}
	_, _ = globalLogBuf.Write([]byte("warn client=codex stream failure\n"))
	// Cancelling at once would race with the record: a stream that sees both
	// may stop first.
	select {
	case <-rec.wrote:
	case <-time.After(3 * time.Second):
		t.Fatal("log stream did not write the record")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("log stream did not stop")
	}
	if !strings.Contains(rec.Body.String(), `"level":"warn"`) {
		t.Fatalf("stream output = %s", rec.Body.String())
	}
}

func TestLogMetricsAndDisconnectStateRemainBounded(t *testing.T) {
	bridge := newRouteTestBridge(t, Config{})
	recordDisconnectCount("upstream_timeout")
	rec := httptest.NewRecorder()
	bridge.handleMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "tiiny_disconnects_total") {
		t.Fatalf("metrics = %s", rec.Body.String())
	}
	report := httptest.NewRecorder()
	bridge.handleRouterLogsReport(report, lanTestRequest(http.MethodGet, "/router/logs/report", nil))
	if report.Code != http.StatusOK || !strings.Contains(report.Header().Get("Content-Disposition"), "tiiny-bridge-report") {
		t.Fatalf("report = %d %q", report.Code, report.Header().Get("Content-Disposition"))
	}

	timeoutNetErr := &net.OpError{Op: "read", Net: "tcp", Err: timeoutError{}}
	for _, test := range []struct {
		ctxErr error
		opErr  error
		want   string
	}{
		{context.DeadlineExceeded, nil, "client_deadline"},
		{context.Canceled, nil, "client_canceled"},
		{nil, nil, "unknown"},
		{nil, timeoutNetErr, "upstream_timeout"},
		{nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, "upstream_refused"},
		{nil, errors.New("connection reset by peer"), "connection_reset"},
		{nil, errors.New("unexpected EOF"), "unexpected_eof"},
		{nil, errors.New("some other failure"), "io_error"},
	} {
		if got, _ := classifyDisconnectReason(test.ctxErr, test.opErr); got != test.want {
			t.Fatalf("classify (%v,%v) = %s, want %s", test.ctxErr, test.opErr, got, test.want)
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
