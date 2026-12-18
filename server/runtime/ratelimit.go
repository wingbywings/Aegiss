package runtimeapi

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultRateLimitMaxEntries = 4096

type rateLimitEntry struct {
	reqWindowStart  time.Time
	reqCount        int
	failWindowStart time.Time
	failCount       int
	lockedUntil     time.Time
	lastSeen        time.Time
}

type authRateLimiter struct {
	mu         sync.Mutex
	maxReqs    int
	reqWindow  time.Duration
	maxFails   int
	failWindow time.Duration
	maxEntries int
	now        func() time.Time
	entries    map[string]*rateLimitEntry
}

func newAuthRateLimiter(maxReqs int, reqWindow time.Duration, maxFails int, failWindow time.Duration) *authRateLimiter {
	return &authRateLimiter{
		maxReqs:    maxReqs,
		reqWindow:  reqWindow,
		maxFails:   maxFails,
		failWindow: failWindow,
		maxEntries: defaultRateLimitMaxEntries,
		now:        time.Now,
		entries:    make(map[string]*rateLimitEntry),
	}
}

func (l *authRateLimiter) Allow(ip string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	entry := l.getOrCreateLocked(ip, now)
	entry.lastSeen = now
	if now.Before(entry.lockedUntil) {
		return false, entry.lockedUntil.Sub(now)
	}
	if l.maxReqs > 0 && l.reqWindow > 0 {
		if entry.reqWindowStart.IsZero() || !now.Before(entry.reqWindowStart.Add(l.reqWindow)) {
			entry.reqWindowStart = now
			entry.reqCount = 0
		}
		if entry.reqCount >= l.maxReqs {
			return false, entry.reqWindowStart.Add(l.reqWindow).Sub(now)
		}
		entry.reqCount++
	}
	return true, 0
}

func (l *authRateLimiter) IsBlocked(ip string) (bool, time.Duration) {
	if l == nil {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	entry, ok := l.entries[ip]
	if !ok {
		return false, 0
	}
	if now.Before(entry.lockedUntil) {
		entry.lastSeen = now
		return true, entry.lockedUntil.Sub(now)
	}
	return false, 0
}

func (l *authRateLimiter) RecordFailure(ip string) {
	if l == nil || l.maxFails <= 0 || l.failWindow <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	entry := l.getOrCreateLocked(ip, now)
	entry.lastSeen = now
	if entry.failWindowStart.IsZero() || !now.Before(entry.failWindowStart.Add(l.failWindow)) {
		entry.failWindowStart = now
		entry.failCount = 0
	}
	entry.failCount++
	if entry.failCount >= l.maxFails {
		entry.lockedUntil = entry.failWindowStart.Add(l.failWindow)
	}
}

func (l *authRateLimiter) ResetFailures(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[ip]
	if !ok {
		return
	}
	entry.failCount = 0
	entry.failWindowStart = time.Time{}
	entry.lockedUntil = time.Time{}
}

func (l *authRateLimiter) getOrCreateLocked(ip string, now time.Time) *rateLimitEntry {
	if entry, ok := l.entries[ip]; ok {
		return entry
	}
	if len(l.entries) >= l.maxEntries {
		l.evictLocked(now)
	}
	entry := &rateLimitEntry{lastSeen: now}
	l.entries[ip] = entry
	return entry
}

func (l *authRateLimiter) evictLocked(now time.Time) {
	staleThreshold := max(l.reqWindow, l.failWindow)
	if staleThreshold <= 0 {
		staleThreshold = time.Minute
	}
	for k, e := range l.entries {
		if now.Sub(e.lastSeen) >= staleThreshold && !now.Before(e.lockedUntil) {
			delete(l.entries, k)
		}
	}
	if len(l.entries) < l.maxEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, e := range l.entries {
		if oldestKey == "" || e.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = e.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.entries, oldestKey)
	}
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if addr, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
				return addr.Unmap().String()
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, err := netip.ParseAddr(xri); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap().String()
		}
		return host
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(r.RemoteAddr)); err == nil {
		return addr.Unmap().String()
	}
	if trimmed := strings.TrimSpace(r.RemoteAddr); trimmed != "" {
		return trimmed
	}
	return "unknown"
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int((retryAfter + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	aegissError(w, http.StatusTooManyRequests, "rate_limited")
}
