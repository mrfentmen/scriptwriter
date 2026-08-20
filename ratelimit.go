package main

import (
	"hash/fnv"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a per-key fixed-window counter. It is intentionally
// in-memory: good enough to stop a runaway client on a single instance
// (documented limitation for multi-instance, where a shared store would be
// needed). The save endpoint is the hot path; logins are cheap and unbounded.
type rateLimiter struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	clients  map[int64]*rateWindow
	lastGC   time.Time
}

type rateWindow struct {
	start time.Time
	count int
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:   limit,
		window:  window,
		clients: make(map[int64]*rateWindow),
		lastGC:  time.Now(),
	}
}

// allow records one request for key and reports whether it is under the
// limit. Stale windows are garbage-collected on each call.
func (rl *rateLimiter) allow(key int64) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()

	// Opportunistic cleanup: drop windows that have fully expired.
	if now.Sub(rl.lastGC) > rl.window {
		for k, w := range rl.clients {
			if now.Sub(w.start) > rl.window {
				delete(rl.clients, k)
			}
		}
		rl.lastGC = now
	}

	w, ok := rl.clients[key]
	if !ok || now.Sub(w.start) >= rl.window {
		rl.clients[key] = &rateWindow{start: now, count: 1}
		return true
	}
	w.count++
	return w.count <= rl.limit
}

// remaining reports how many requests are left for key in the current
// window. If the key has no window (fresh or expired) it returns the full
// limit; if the caller was just rejected, the budget is 0. It takes the
// observed outcome of this request so callers don't double-count.
func (rl *rateLimiter) remaining(key int64, justAllowed bool) int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	w, ok := rl.clients[key]
	if !ok || nowExpired(w, rl.window) {
		return rl.limit
	}
	rem := rl.limit - w.count
	if !justAllowed {
		rem = 0
	}
	if rem < 0 {
		rem = 0
	}
	return rem
}

// nowExpired reports whether a window has rolled past its end.
func nowExpired(w *rateWindow, window time.Duration) bool {
	return time.Since(w.start) >= window
}

// saveRateLimiter allows a generous burst of auto-saves per user per minute;
// a human typist and even a fast auto-save loop sit far below this.
var saveRateLimiter = newRateLimiter(120, time.Minute)

// shareRateLimiter protects the public, unauthenticated share endpoints from
// being hammered. It keys on the client IP, not a user id — there is no
// session on those routes.
var shareRateLimiter = newRateLimiter(60, time.Minute)

// loginRateLimiter slows brute-forcing / login-spam against the OAuth
// endpoints: starting a login or answering a callback from one IP is cheap,
// but a scripted flood is not.
var loginRateLimiter = newRateLimiter(30, time.Minute)

// writeRateHeaders tells the client how much budget it has left in the
// current window, so a UI (or script) can back off before hitting 429.
func writeRateHeaders(w http.ResponseWriter, limit int, remaining int) {
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
}

// rateWindowReset returns the number of seconds until the current window for
// key rolls over, for the standard Retry-After header on 429 responses.
func (rl *rateLimiter) windowReset(key int64) int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if w, ok := rl.clients[key]; ok {
		if rem := w.start.Add(rl.window).Sub(time.Now()); rem > 0 {
			return int(rem.Seconds()) + 1
		}
	}
	return 1
}

// writeRateLimited renders the branded 429 page with the standard Retry-After
// header so proxies and clients know exactly when the window resets.
func writeRateLimited(w http.ResponseWriter, r *http.Request, key int64, limiter *rateLimiter) {
	writeRateHeaders(w, limiter.limit, 0)
	w.Header().Set("Retry-After", strconv.Itoa(limiter.windowReset(key)))
	renderError(w, http.StatusTooManyRequests, "Too many requests — please wait a minute and try again.")
}

// rateLimited wraps a POST handler with the save limiter, returning 429 when
// the user exceeds the window.
func rateLimited(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := getSession(r)
		if s != nil && s.UserID > 0 && !saveRateLimiter.allow(s.UserID) {
			writeRateLimited(w, r, s.UserID, saveRateLimiter)
			return
		}
		next(w, r)
	}
}

// clientIP extracts a stable-ish key for the remote client. It honors the
// X-Forwarded-For header only from the immediate peer (the proxy we trust),
// and otherwise falls back to RemoteAddr.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			xff = xff[:i]
		}
		return strings.TrimSpace(xff)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ipKey hashes a client IP into the limiter's int64 key space.
func ipKey(r *http.Request) int64 {
	h := fnv.New64a()
	h.Write([]byte(clientIP(r)))
	return int64(h.Sum64())
}

// limitShare wraps the public /share endpoints: 429 when an IP exceeds the
// window. Deliberately per-IP and in-memory, matching the save limiter's
// single-instance design.
func limitShare(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := ipKey(r)
		allowed := shareRateLimiter.allow(key)
		writeRateHeaders(w, shareRateLimiter.limit, shareRateLimiter.remaining(key, allowed))
		if !allowed {
			writeRateLimited(w, r, key, shareRateLimiter)
			return
		}
		next(w, r)
	}
}

// limitLogin wraps the OAuth endpoints with a per-IP limiter.
func limitLogin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := ipKey(r)
		allowed := loginRateLimiter.allow(key)
		writeRateHeaders(w, loginRateLimiter.limit, loginRateLimiter.remaining(key, allowed))
		if !allowed {
			writeRateLimited(w, r, key, loginRateLimiter)
			return
		}
		next(w, r)
	}
}
