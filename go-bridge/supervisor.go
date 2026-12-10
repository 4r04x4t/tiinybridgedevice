package main

import (
	"context"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

type GoSafeOptions struct {
	Restart bool
	OnPanic func(any)
}

var (
	supervisorPanicMu sync.Mutex
	supervisorPanics  = map[string]int64{}
	supervisorSleep   = time.Sleep
)

func (b *Bridge) goSafe(name string, fn func(), options ...GoSafeOptions) {
	option := GoSafeOptions{}
	if len(options) > 0 {
		option = options[0]
	}
	go func() {
		backoff := time.Second
		for {
			if !runSafeJob(name, fn, option.OnPanic) || !option.Restart {
				return
			}
			supervisorSleep(backoff)
			backoff = nextSupervisorBackoff(backoff)
		}
	}()
}

func (b *Bridge) goSafeLoop(ctx context.Context, name string, fn func()) {
	b.goSafe(name, func() {
		backoff := time.Second
		for ctx.Err() == nil {
			if !runSafeJob(name, fn, nil) {
				return
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return
			case <-timer.C:
			}
			backoff = nextSupervisorBackoff(backoff)
		}
	})
}

func runSafeJob(name string, fn func(), onPanic func(any)) (panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			recordSupervisorPanic(name, recovered, debug.Stack())
			if onPanic != nil {
				func() {
					defer func() { _ = recover() }()
					onPanic(recovered)
				}()
			}
		}
	}()
	fn()
	return false
}

func nextSupervisorBackoff(current time.Duration) time.Duration {
	next := current * 5
	if next > 5*time.Minute {
		return 5 * time.Minute
	}
	return next
}

func recordSupervisorPanic(name string, recovered any, stack []byte) {
	supervisorPanicMu.Lock()
	if len(supervisorPanics) < 200 || supervisorPanics[name] > 0 {
		supervisorPanics[name]++
	}
	supervisorPanicMu.Unlock()
	stackText := strings.TrimSpace(string(stack))
	if len(stackText) > 8*1024 {
		stackText = stackText[:8*1024]
	}
	recordBridgePanic(name, recovered, []byte(stackText))
	log.Printf("[supervisor] panic in %s: %v\n%s", name, recovered, stackText)
}

func supervisorPanicSnapshot() map[string]int64 {
	supervisorPanicMu.Lock()
	defer supervisorPanicMu.Unlock()
	snapshot := make(map[string]int64, len(supervisorPanics))
	for name, count := range supervisorPanics {
		snapshot[name] = count
	}
	return snapshot
}

func (b *Bridge) recoverHTTPPanic(w http.ResponseWriter, r *http.Request) {
	recovered := recover()
	if recovered == nil {
		return
	}
	// http.ErrAbortHandler is how net/http (and httputil.ReverseProxy on a
	// broken client connection) abort a response on purpose. It is not a bug:
	// hand it back to the server instead of logging a crash and appending an
	// error body to a half-sent response.
	if recovered == http.ErrAbortHandler {
		panic(recovered)
	}
	recordSupervisorPanic("http:"+r.URL.Path, recovered, debug.Stack())
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(normalizeErrorBytes(http.StatusInternalServerError, []byte(`{"error":{"message":"internal server error","type":"server_error","code":"panic_recovered"}}`)))
}
