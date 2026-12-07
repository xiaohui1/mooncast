package server

import (
	"sync"
	"time"
)

const (
	loginWindow      = 60 * time.Second
	loginMaxFailures = 10
	loginLockout     = 3 * time.Minute
	loginMaxTracked  = 2000
)

type loginAttemptState struct {
	failures    []time.Time
	lockedUntil time.Time
}

type loginRateLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginAttemptState
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		entries: make(map[string]*loginAttemptState),
	}
}

func (l *loginRateLimiter) IsLocked(ip string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.entries[ip]
	if !ok {
		return false, 0
	}
	if !st.lockedUntil.IsZero() && now.Before(st.lockedUntil) {
		return true, st.lockedUntil.Sub(now)
	}
	return false, 0
}

func (l *loginRateLimiter) RecordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= loginMaxTracked {
		l.evictLocked(now)
	}
	st, ok := l.entries[ip]
	if !ok {
		st = &loginAttemptState{}
		l.entries[ip] = st
	}
	cutoff := now.Add(-loginWindow)
	kept := st.failures[:0]
	for _, t := range st.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	st.failures = kept
	if len(st.failures) >= loginMaxFailures {
		st.lockedUntil = now.Add(loginLockout)
		st.failures = nil
	}
}

func (l *loginRateLimiter) RecordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, ip)
}

func (l *loginRateLimiter) evictLocked(now time.Time) {
	cutoff := now.Add(-loginWindow)
	for k, st := range l.entries {
		if !st.lockedUntil.IsZero() && now.Before(st.lockedUntil) {
			continue
		}
		active := false
		for _, t := range st.failures {
			if t.After(cutoff) {
				active = true
				break
			}
		}
		if !active {
			delete(l.entries, k)
		}
	}
}
