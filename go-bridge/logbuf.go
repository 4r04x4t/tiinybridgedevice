package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LogRecord struct {
	TS        string `json:"ts"`
	Level     string `json:"level"`
	Event     string `json:"event"`
	Client    string `json:"client,omitempty"`
	Route     string `json:"route,omitempty"`
	Status    int    `json:"status,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Model     string `json:"model,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Msg       string `json:"msg"`
	Line      string `json:"line,omitempty"`
}

type ringLogBuffer struct {
	mu          sync.Mutex
	max         int
	maxBytes    int
	curBytes    int
	lines       []string
	records     []LogRecord
	subscribers map[chan LogRecord]struct{}
}

var (
	globalLogBuf  = &ringLogBuffer{max: 250, maxBytes: 128 * 1024, subscribers: map[chan LogRecord]struct{}{}}
	globalLogLvl  atomic.Value
	auditMu       sync.Mutex
	auditRecords  []AuditRecord
	maxAuditItems = 100
	routeStatsMu  sync.Mutex
	routeCounts   = map[string]int64{}
)

func init() {
	globalLogLvl.Store("info")
}

func levelRank(lvl string) int {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return 0
	case "info", "":
		return 1
	case "warn", "warning":
		return 2
	case "error", "err":
		return 3
	default:
		return 1
	}
}

func setGlobalLogLevel(lvl string) string {
	norm := strings.ToLower(strings.TrimSpace(lvl))
	switch norm {
	case "debug", "info", "warn", "error":
	default:
		norm = "info"
	}
	globalLogLvl.Store(norm)
	return norm
}

func getGlobalLogLevel() string {
	if v, ok := globalLogLvl.Load().(string); ok && v != "" {
		return v
	}
	return "info"
}

func configureLogBuffer(maxLines int) {
	if maxLines <= 0 {
		return
	}
	globalLogBuf.mu.Lock()
	globalLogBuf.max = maxLines
	globalLogBuf.trimLocked()
	globalLogBuf.mu.Unlock()
}

func (l *ringLogBuffer) trimLocked() {
	for len(l.lines) > l.max || (l.maxBytes > 0 && l.curBytes > l.maxBytes && len(l.lines) > 1) {
		if len(l.lines) > 0 {
			l.curBytes -= len(l.lines[0])
			l.lines = l.lines[1:]
		}
		if len(l.records) > 0 && len(l.records) > len(l.lines) {
			l.records = l.records[1:]
		}
	}
	if len(l.records) > l.max {
		l.records = l.records[len(l.records)-l.max:]
	}
}

func (l *ringLogBuffer) Write(p []byte) (int, error) {
	text := scrubSecrets(strings.TrimRight(string(p), "\r\n"))
	if text == "" {
		return len(p), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		l.lines = append(l.lines, line)
		l.curBytes += len(line)
		rec := LogRecord{
			TS:    time.Now().UTC().Format(time.RFC3339),
			Level: inferLineLevel(line),
			Event: inferLineEvent(line),
			Msg:   line,
			Line:  line,
		}
		l.records = append(l.records, rec)
		for ch := range l.subscribers {
			select {
			case ch <- rec:
			default:
			}
		}
	}
	l.trimLocked()
	return len(p), nil
}

func inferLineLevel(line string) string {
	low := strings.ToLower(line)
	switch {
	case strings.Contains(low, "[disconnect]") || strings.Contains(low, "error") || strings.Contains(low, "failed"):
		return "error"
	case strings.Contains(low, "warn"):
		return "warn"
	case strings.Contains(low, "[debug]"):
		return "debug"
	default:
		return "info"
	}
}

func inferLineEvent(line string) string {
	switch {
	case strings.Contains(line, "[disconnect]"):
		return "disconnect"
	case strings.Contains(line, "[auth]"):
		return "auth"
	case strings.Contains(line, "[autoload]") || strings.Contains(line, "[watchdog]"):
		return "model"
	default:
		return "system"
	}
}

func logEvent(level, event, msg string, fields map[string]any) {
	if levelRank(level) < levelRank(getGlobalLogLevel()) {
		return
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("[%s] [%s] %s", level, event, msg))
	for k, v := range fields {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	log.Print(strings.Join(parts, " "))
}

type AuditRecord struct {
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	IP     string `json:"ip"`
	Action string `json:"action"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

func recordAudit(r *http.Request, action, result, reason string) {
	actor := "anonymous"
	ip := ""
	if r != nil {
		actor = detectClientName(r)
		ip = r.RemoteAddr
	}
	rec := AuditRecord{
		TS:     time.Now().UTC().Format(time.RFC3339),
		Actor:  actor,
		IP:     ip,
		Action: action,
		Result: result,
		Reason: reason,
	}
	auditMu.Lock()
	auditRecords = append(auditRecords, rec)
	if len(auditRecords) > maxAuditItems {
		auditRecords = auditRecords[len(auditRecords)-maxAuditItems:]
	}
	auditMu.Unlock()
}

func auditSnapshot() []AuditRecord {
	auditMu.Lock()
	defer auditMu.Unlock()
	out := make([]AuditRecord, len(auditRecords))
	copy(out, auditRecords)
	return out
}

func recordRouteHit(route string, status int) {
	key := fmt.Sprintf("%s|%d", route, status)
	routeStatsMu.Lock()
	if len(routeCounts) < 200 || routeCounts[key] > 0 {
		routeCounts[key]++
	}
	routeStatsMu.Unlock()
}

func (l *ringLogBuffer) Subscribe() (chan LogRecord, func()) {
	ch := make(chan LogRecord, 32)
	l.mu.Lock()
	if l.subscribers == nil {
		l.subscribers = map[chan LogRecord]struct{}{}
	}
	l.subscribers[ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		delete(l.subscribers, ch)
		close(ch)
		l.mu.Unlock()
	}
}

func (l *ringLogBuffer) Snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}

func (l *ringLogBuffer) SnapshotRecords() []LogRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LogRecord, len(l.records))
	copy(out, l.records)
	return out
}

func (l *ringLogBuffer) Clear() {
	l.mu.Lock()
	l.lines = nil
	l.records = nil
	l.curBytes = 0
	l.mu.Unlock()
}

func (b *Bridge) handleRouterLogs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		filterText := strings.ToLower(strings.TrimSpace(q.Get("filter")))
		if filterText == "" {
			filterText = strings.ToLower(strings.TrimSpace(q.Get("contains")))
		}
		levelFilter := strings.ToLower(strings.TrimSpace(q.Get("level")))
		eventFilter := strings.ToLower(strings.TrimSpace(q.Get("event")))
		clientFilter := strings.ToLower(strings.TrimSpace(q.Get("client")))
		limit, _ := strconv.Atoi(q.Get("limit"))

		recs := globalLogBuf.SnapshotRecords()
		matched := make([]LogRecord, 0, len(recs))
		lines := make([]string, 0, len(recs))
		for _, rec := range recs {
			if levelFilter != "" && strings.ToLower(rec.Level) != levelFilter {
				continue
			}
			if eventFilter != "" && strings.ToLower(rec.Event) != eventFilter {
				continue
			}
			if clientFilter != "" && !strings.Contains(strings.ToLower(rec.Line), clientFilter) {
				continue
			}
			if filterText != "" && !strings.Contains(strings.ToLower(rec.Line), filterText) {
				continue
			}
			matched = append(matched, rec)
			lines = append(lines, rec.Line)
		}
		if limit > 0 && len(matched) > limit {
			matched = matched[len(matched)-limit:]
			lines = lines[len(lines)-limit:]
		}
		if q.Get("format") == "text" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(strings.Join(lines, "\n")))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"level":   getGlobalLogLevel(),
			"count":   len(lines),
			"lines":   lines,
			"records": matched,
		})
	case http.MethodDelete:
		globalLogBuf.Clear()
		recordAudit(r, "logs_clear", "ok", "")
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
	default:
		writeMethodNotAllowed(w, "GET, DELETE")
	}
}

func (b *Bridge) handleRouterLogsLevel(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"level": getGlobalLogLevel()})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "GET, POST")
		return
	}
	var body struct {
		Level string `json:"level"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON body")
		return
	}
	lvl := setGlobalLogLevel(body.Level)
	recordAudit(r, "log_level_set", "ok", lvl)
	writeJSON(w, http.StatusOK, map[string]any{"level": lvl})
}

func (b *Bridge) handleRouterLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "streaming_unsupported", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := globalLogBuf.Subscribe()
	defer unsub()

	levelFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("level")))
	eventFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("event")))
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = w.Write([]byte(": keepalive\n\n"))
			flusher.Flush()
		case rec, open := <-ch:
			if !open {
				return
			}
			if levelFilter != "" && strings.ToLower(rec.Level) != levelFilter {
				continue
			}
			if eventFilter != "" && strings.ToLower(rec.Event) != eventFilter {
				continue
			}
			raw, _ := json.Marshal(rec)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		}
	}
}

func (b *Bridge) handleRouterAudit(w http.ResponseWriter, r *http.Request) {
	recs := auditSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{"count": len(recs), "records": recs})
}

func (b *Bridge) handleMetrics(w http.ResponseWriter, r *http.Request) {
	snap := b.tokens.SnapshotWithClients()
	b.state.mu.RLock()
	active := b.state.activeTransport
	npuBusy := b.state.npuBusy
	wd := b.state.watchdog
	b.state.mu.RUnlock()

	var sb strings.Builder
	sb.WriteString("# TYPE tiiny_requests_total counter\n")
	sb.WriteString(fmt.Sprintf("tiiny_requests_total %v\n", snap["requests_total"]))
	sb.WriteString("# TYPE tiiny_tokens_total counter\n")
	sb.WriteString(fmt.Sprintf("tiiny_tokens_total{kind=\"prompt\"} %v\n", snap["prompt_tokens"]))
	sb.WriteString(fmt.Sprintf("tiiny_tokens_total{kind=\"completion\"} %v\n", snap["completion_tokens"]))
	sb.WriteString(fmt.Sprintf("tiiny_tokens_total{kind=\"total\"} %v\n", snap["total_tokens"]))
	sb.WriteString("# TYPE tiiny_npu_busy gauge\n")
	busyVal := 0
	if npuBusy {
		busyVal = 1
	}
	sb.WriteString(fmt.Sprintf("tiiny_npu_busy %d\n", busyVal))
	sb.WriteString(fmt.Sprintf("tiiny_watchdog_recoveries_total %d\n", wd.Recoveries))
	if b.agents != nil {
		ar, ac, af, as := b.agents.MetricsSnapshot()
		sb.WriteString(fmt.Sprintf("tiiny_agent_runs_total %d\ntiiny_agent_runs_completed %d\ntiiny_agent_runs_failed %d\ntiiny_agent_steps_total %d\n", ar, ac, af, as))
	}
	sb.WriteString(fmt.Sprintf("# active_transport=%s\n", active))
	if disc := disconnectStatsSnapshot(); len(disc) > 0 {
		sb.WriteString("# TYPE tiiny_disconnects_total counter\n")
		for k, v := range disc {
			sb.WriteString(fmt.Sprintf("tiiny_disconnects_total{reason=%q} %d\n", k, v))
		}
	}
	routeStatsMu.Lock()
	if len(routeCounts) > 0 {
		sb.WriteString("# TYPE tiiny_http_route_requests_total counter\n")
		for k, v := range routeCounts {
			parts := strings.SplitN(k, "|", 2)
			if len(parts) == 2 {
				sb.WriteString(fmt.Sprintf("tiiny_http_route_requests_total{route=%q,status=%q} %d\n", parts[0], parts[1], v))
			}
		}
	}
	routeStatsMu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(sb.String()))
}

func (b *Bridge) handleRouterLogsReport(w http.ResponseWriter, r *http.Request) {
	report := map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"version":      bridgeVersion,
		"repo_url":     projectRepoURL,
		"log_level":    getGlobalLogLevel(),
		"stats":        b.tokens.SnapshotWithClients(),
		"logs":         globalLogBuf.Snapshot(),
		"audit":        auditSnapshot(),
	}
	w.Header().Set("Content-Disposition", `attachment; filename="tiiny-bridge-report.json"`)
	writeJSON(w, http.StatusOK, report)
}

var (
	disconnectMu     sync.Mutex
	disconnectCounts = map[string]int64{}
)

func recordDisconnectCount(category string) {
	disconnectMu.Lock()
	disconnectCounts[category]++
	disconnectMu.Unlock()
}

func disconnectStatsSnapshot() map[string]int64 {
	disconnectMu.Lock()
	defer disconnectMu.Unlock()
	if len(disconnectCounts) == 0 {
		return nil
	}
	out := make(map[string]int64, len(disconnectCounts))
	for k, v := range disconnectCounts {
		out[k] = v
	}
	return out
}

func classifyDisconnectReason(ctxErr, opErr error) (string, string) {
	if ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return "client_deadline", ctxErr.Error()
		}
		return "client_canceled", ctxErr.Error()
	}
	if opErr == nil {
		return "unknown", ""
	}
	if errors.Is(opErr, context.DeadlineExceeded) {
		return "upstream_timeout", opErr.Error()
	}
	if errors.Is(opErr, io.ErrUnexpectedEOF) || errors.Is(opErr, io.EOF) {
		return "unexpected_eof", opErr.Error()
	}
	var netErr net.Error
	if errors.As(opErr, &netErr) && netErr.Timeout() {
		return "upstream_timeout", opErr.Error()
	}
	var opNetErr *net.OpError
	if errors.As(opErr, &opNetErr) {
		msg := strings.ToLower(opNetErr.Error())
		if strings.Contains(msg, "connection refused") {
			return "upstream_refused", opErr.Error()
		}
		if strings.Contains(msg, "connection reset") {
			return "connection_reset", opErr.Error()
		}
	}
	msg := strings.ToLower(opErr.Error())
	switch {
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "upstream_timeout", opErr.Error()
	case strings.Contains(msg, "connection reset"):
		return "connection_reset", opErr.Error()
	case strings.Contains(msg, "eof"):
		return "unexpected_eof", opErr.Error()
	case strings.Contains(msg, "connection refused"):
		return "upstream_refused", opErr.Error()
	default:
		return "io_error", opErr.Error()
	}
}

func logDisconnect(r *http.Request, start time.Time, stage string, opErr error) {
	cat, detail := classifyDisconnectReason(r.Context().Err(), opErr)
	recordDisconnectCount(cat)
	log.Printf("[disconnect] client=%s %s %s stage=%s elapsed=%s reason=%s: %s",
		detectClientName(r), r.Method, r.URL.Path, stage, time.Since(start).Round(time.Millisecond), cat, detail)
}
