package auth

import (
	"sync"
	"time"
)

// RateLimiter is a fixed-window counter limiter keyed by an arbitrary
// string (e.g. "acct:"+ip+":"+account). Thread-safe, in-memory — for a
// single-node v1 deployment; a shared store (Redis) is the scale-out path.
type RateLimiter struct {
	mu      sync.Mutex
	windows map[string]*window
	limit   int
	period  time.Duration
}

type window struct {
	count   int
	started time.Time
}

// NewRateLimiter creates a limiter allowing limit attempts per period.
func NewRateLimiter(limit int, period time.Duration) *RateLimiter {
	return &RateLimiter{
		windows: make(map[string]*window),
		limit:   limit,
		period:  period,
	}
}

// Allow records an attempt for the key and reports whether it is still
// allowed. The attempt is always counted; the caller rejects when the
// window is exhausted.
func (l *RateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.windows[key]
	if !ok || time.Since(w.started) >= l.period {
		l.windows[key] = &window{count: 1, started: time.Now()}
		return true
	}
	w.count++
	return w.count <= l.limit
}

// Period returns the rate-limit window (Retry-After hint for handlers).
func (l *RateLimiter) Period() time.Duration { return l.period }

// Remaining returns how many attempts are left in the current window.
func (l *RateLimiter) Remaining(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.windows[key]
	if !ok || time.Since(w.started) >= l.period {
		return l.limit
	}
	return l.limit - w.count
}
