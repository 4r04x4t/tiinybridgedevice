package main

import (
	"context"
	"net/http"
	"sync"
)

// bodyBudget bounds the request bytes that handlers have read but not yet
// finished with. /anthropic/v1/messages reads and decodes its body before it
// knows whether the request goes to the local model (and waits for the single
// inference slot), to the cloud or to an agent, so it cannot wait for the slot
// first as the proxy does. Instead it reserves its body size here before
// reading and holds the reservation until it has answered: several large
// requests queued behind a running one then wait unread. Waiters are served
// first in, first out, so a large body is not starved by small ones.
type bodyBudget struct {
	mu      sync.Mutex
	size    int64
	used    int64
	waiters []*bodyBudgetWaiter
}

type bodyBudgetWaiter struct {
	n     int64
	ready chan struct{}
}

func newBodyBudget(size int64) *bodyBudget {
	return &bodyBudget{size: size}
}

// acquire reserves n bytes (at most the whole budget) and returns the release.
// It returns false when ctx ends first.
func (q *bodyBudget) acquire(ctx context.Context, n int64) (func(), bool) {
	if q == nil {
		return func() {}, true
	}
	if ctx.Err() != nil {
		return nil, false
	}
	n = min(max(n, 0), q.size)
	q.mu.Lock()
	if len(q.waiters) == 0 && q.used+n <= q.size {
		q.used += n
		q.mu.Unlock()
		return q.releaser(n), true
	}
	waiter := &bodyBudgetWaiter{n: n, ready: make(chan struct{})}
	q.waiters = append(q.waiters, waiter)
	q.mu.Unlock()
	select {
	case <-waiter.ready:
		return q.releaser(n), true
	case <-ctx.Done():
		q.abandon(waiter)
		return nil, false
	}
}

// abandon removes a waiter whose caller gave up. A grant that raced with the
// cancellation is handed back.
func (q *bodyBudget) abandon(waiter *bodyBudgetWaiter) {
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case <-waiter.ready:
		q.used -= waiter.n
	default:
		for i, queued := range q.waiters {
			if queued == waiter {
				q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
				break
			}
		}
	}
	q.grantLocked()
}

func (q *bodyBudget) releaser(n int64) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			q.mu.Lock()
			q.used -= n
			q.grantLocked()
			q.mu.Unlock()
		})
	}
}

// grantLocked wakes the waiters at the head of the queue that now fit.
func (q *bodyBudget) grantLocked() {
	for len(q.waiters) > 0 && q.used+q.waiters[0].n <= q.size {
		waiter := q.waiters[0]
		q.waiters[0] = nil
		q.waiters = q.waiters[1:]
		q.used += waiter.n
		close(waiter.ready)
	}
}

func (q *bodyBudget) waiting() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.waiters)
}

func (q *bodyBudget) inUse() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.used
}

// acquireBodyBudget reserves the declared body size of r, or the whole budget
// when the size is unknown or above the cap.
func (b *Bridge) acquireBodyBudget(r *http.Request) (func(), bool) {
	limit := b.maxBodyBytes()
	n := r.ContentLength
	if n < 0 || n > limit {
		n = limit
	}
	return b.bodyBudget.acquire(r.Context(), n)
}
