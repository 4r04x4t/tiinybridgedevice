package main

import (
	"net/http"
	"strings"
	"sync"
)

type ringLogBuffer struct {
	mu    sync.Mutex
	max   int
	lines []string
}

var globalLogBuf = &ringLogBuffer{max: 150}

func (l *ringLogBuffer) Write(p []byte) (int, error) {
	text := strings.TrimRight(string(p), "\r\n")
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
	}
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
	return len(p), nil
}

func (l *ringLogBuffer) Snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}

func (l *ringLogBuffer) Clear() {
	l.mu.Lock()
	l.lines = nil
	l.mu.Unlock()
}

func (b *Bridge) handleRouterLogs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		lines := globalLogBuf.Snapshot()
		if f := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter"))); f != "" {
			filtered := make([]string, 0, len(lines))
			for _, ln := range lines {
				if strings.Contains(strings.ToLower(ln), f) {
					filtered = append(filtered, ln)
				}
			}
			lines = filtered
		}
		if r.URL.Query().Get("format") == "text" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(strings.Join(lines, "\n")))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"count": len(lines),
			"lines": lines,
		})
	case http.MethodDelete:
		globalLogBuf.Clear()
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
